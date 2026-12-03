package http

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/edutrak/backend/internal/identity/application"
	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/google/uuid"
)

// secStub implements SecurityService with just enough behaviour to observe the HTTP layer.
type secStub struct {
	calls    []string
	sessions []domain.SessionInfo
	mfaRes   *application.AuthResult
	mfaErr   error
}

func (s *secStub) rec(n string) { s.calls = append(s.calls, n) }
func (s *secStub) CompleteMFALogin(context.Context, application.MFALoginInput) (*application.AuthResult, error) {
	s.rec("mfa_verify")
	return s.mfaRes, s.mfaErr
}
func (s *secStub) BeginMFAEnrollment(context.Context, domain.Principal, string) (*application.MFAEnrollment, error) {
	s.rec("mfa_enroll")
	return &application.MFAEnrollment{Secret: "SECRET", OTPAuthURI: "otpauth://totp/x"}, nil
}
func (s *secStub) ConfirmMFAEnrollment(context.Context, domain.Principal, string) ([]string, error) {
	s.rec("mfa_confirm")
	return []string{"aaaa-bbbb-cccc-dddd"}, nil
}
func (s *secStub) DisableMFA(context.Context, domain.Principal, string, string) error {
	s.rec("mfa_disable")
	return nil
}
func (s *secStub) RegenerateBackupCodes(context.Context, domain.Principal, string, string) ([]string, error) {
	s.rec("backup")
	return nil, nil
}
func (s *secStub) ResetUserMFA(context.Context, domain.Principal, uuid.UUID) error {
	s.rec("admin_reset_mfa")
	return nil
}
func (s *secStub) ListSessions(context.Context, domain.Principal) ([]domain.SessionInfo, error) {
	s.rec("sessions")
	return s.sessions, nil
}
func (s *secStub) RevokeSession(context.Context, domain.Principal, uuid.UUID) error {
	s.rec("revoke_session")
	return nil
}
func (s *secStub) RevokeOtherSessions(context.Context, domain.Principal) error {
	s.rec("revoke_others")
	return nil
}
func (s *secStub) SecuritySummary(context.Context, domain.Principal) (*application.SecuritySummary, error) {
	s.rec("summary")
	return &application.SecuritySummary{AvailableQuestions: domain.SecretQuestions}, nil
}
func (s *secStub) RecoveryMethods() []domain.RecoveryMethod { return nil }
func (s *secStub) RequestRecovery(context.Context, string, domain.RecoveryMethod, string) (*application.RecoveryTicket, error) {
	s.rec("recovery_request")
	return &application.RecoveryTicket{ID: uuid.New(), ExpiresAt: time.Now().Add(time.Minute)}, nil
}
func (s *secStub) VerifyRecoveryCode(context.Context, uuid.UUID, string, string) (*application.RecoveryVerified, error) {
	s.rec("recovery_verify")
	return &application.RecoveryVerified{ResetToken: "t", ExpiresAt: time.Now()}, nil
}
func (s *secStub) ResetPasswordWithRecovery(context.Context, string, string, string, string) error {
	s.rec("recovery_reset")
	return nil
}
func (s *secStub) StartPhoneVerification(context.Context, domain.Principal, string, string) error {
	s.rec("phone_start")
	return nil
}
func (s *secStub) ConfirmPhone(context.Context, domain.Principal, string) error {
	s.rec("phone_confirm")
	return nil
}
func (s *secStub) RemovePhone(context.Context, domain.Principal, string) error {
	s.rec("phone_remove")
	return nil
}
func (s *secStub) SetSecretQuestion(context.Context, domain.Principal, string, string, string) error {
	s.rec("question_set")
	return nil
}
func (s *secStub) RemoveSecretQuestion(context.Context, domain.Principal, string) error {
	s.rec("question_remove")
	return nil
}

func secServer(sec *secStub, principals map[string]domain.Principal) http.Handler {
	return webServer(&stubService{SecurityService: sec, principals: principals}, WebConfig{})
}

func TestLoginWithMFAReturnsChallengeAndNoCookieOrToken(t *testing.T) {
	svc := &stubService{loginRes: &application.AuthResult{
		User:         &domain.User{ID: uuid.New()},
		MFAChallenge: &application.MFAChallengeResult{Token: "challenge-token", ExpiresAt: fixedNow.Add(5 * time.Minute)},
	}}
	rec := serve(webServer(svc, WebConfig{}), rawRequest("POST", "/api/auth/login", loginBody, webHeaders(nil)))
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["mfa_required"] != true || body["challenge_token"] != "challenge-token" {
		t.Fatalf("body: %v", body)
	}
	for _, k := range []string{"access_token", "refresh_token", "user"} {
		if _, ok := body[k]; ok {
			t.Fatalf("%s must not be present before the second factor", k)
		}
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("no cookie before the second factor")
	}
}

func TestMFAVerifyIssuesCookieOnlyOnSuccess(t *testing.T) {
	ok := authResult(fakeRefreshToken, fixedNow)
	sec := &secStub{mfaRes: ok}
	h := secServer(sec, nil)
	body := `{"challenge_token":"c","code":"123456"}`
	if rec := serve(h, rawRequest("POST", "/api/auth/mfa/verify", body, nil)); rec.Code != http.StatusForbidden || len(sec.calls) != 0 {
		t.Fatalf("CSRF check must run first: %d %v", rec.Code, sec.calls)
	}
	rec := serve(h, rawRequest("POST", "/api/auth/mfa/verify", body, webHeaders(nil)))
	if rec.Code != 200 || findCookie(rec, SecureCookieName) == nil || !findCookie(rec, SecureCookieName).HttpOnly {
		t.Fatalf("success: %d cookie=%v", rec.Code, rec.Result().Cookies())
	}
	if strings.Contains(rec.Body.String(), fakeRefreshToken) {
		t.Fatal("refresh token must never be in the body")
	}
	sec.mfaRes, sec.mfaErr = nil, domain.ErrInvalidMFACode
	rec = serve(h, rawRequest("POST", "/api/auth/mfa/verify", body, webHeaders(nil)))
	if rec.Code != 401 || len(rec.Result().Cookies()) != 0 || !strings.Contains(rec.Body.String(), "invalid_mfa_code") {
		t.Fatalf("failure: %d %s", rec.Code, rec.Body.String())
	}
}

func TestRecoveryEndpointsAreOriginCheckedAndAnonymous(t *testing.T) {
	sec := &secStub{}
	h := secServer(sec, nil)
	rid := uuid.New().String()
	for _, c := range []struct{ path, body string }{
		{"/api/auth/recovery/request", `{"identifier":"20230001","method":"email"}`},
		{"/api/auth/recovery/verify", `{"recovery_id":"` + rid + `","code":"12345678"}`},
		{"/api/auth/recovery/reset", `{"reset_token":"t","new_password":"a-long-enough-pass"}`},
	} {
		if rec := serve(h, rawRequest("POST", c.path, c.body, nil)); rec.Code != http.StatusForbidden {
			t.Fatalf("%s without Origin: %d", c.path, rec.Code)
		}
	}
	if len(sec.calls) != 0 {
		t.Fatalf("rejected requests must not reach the use cases: %v", sec.calls)
	}
	rec := serve(h, rawRequest("POST", "/api/auth/recovery/request", `{"identifier":"20230001","method":"email"}`, webHeaders(nil)))
	if rec.Code != 202 || !strings.Contains(rec.Body.String(), "recovery_id") {
		t.Fatalf("request: %d %s", rec.Code, rec.Body.String())
	}
	if rec := serve(h, rawRequest("GET", "/api/auth/recovery/methods", "", nil)); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"methods":[]`) {
		t.Fatalf("methods: %d %s", rec.Code, rec.Body.String())
	}
	rec = serve(h, rawRequest("POST", "/api/auth/recovery/verify", `{"recovery_id":"not-a-uuid","code":"1"}`, webHeaders(nil)))
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), "invalid_recovery_code") {
		t.Fatalf("malformed id must look like any other bad code: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSecurityRoutesRequireAuthentication(t *testing.T) {
	sec := &secStub{}
	h := secServer(sec, map[string]domain.Principal{})
	id := uuid.New().String()
	routes := [][3]string{
		{"GET", "/api/auth/security", ""}, {"POST", "/api/auth/mfa/enroll", `{"password":"x"}`}, {"POST", "/api/auth/mfa/confirm", `{"code":"1"}`},
		{"POST", "/api/auth/mfa/disable", `{}`}, {"POST", "/api/auth/mfa/backup-codes", `{}`},
		{"GET", "/api/auth/sessions", ""}, {"DELETE", "/api/auth/sessions/" + id, ""}, {"DELETE", "/api/auth/sessions", ""},
		{"PUT", "/api/auth/phone", `{}`}, {"POST", "/api/auth/phone/verify", `{}`}, {"POST", "/api/auth/phone/remove", `{}`},
		{"PUT", "/api/auth/secret-question", `{}`}, {"POST", "/api/auth/secret-question/remove", `{}`},
		{"DELETE", "/api/admin/users/" + id + "/mfa", ""},
	}
	for _, r := range routes {
		for _, tok := range []string{"", "bogus"} {
			if rec := do(h, r[0], r[1], tok, r[2]); rec.Code != 401 {
				t.Errorf("%s %s (token %q): %d, want 401", r[0], r[1], tok, rec.Code)
			}
		}
	}
	if len(sec.calls) != 0 {
		t.Fatalf("use cases ran without authentication: %v", sec.calls)
	}
}

func TestMFASetupRequiredBlocksEverythingExceptEnrolment(t *testing.T) {
	sec := &secStub{}
	pending := domain.Principal{UserID: uuid.New(), Roles: []domain.Role{domain.RoleDirector}, MFASetupRequired: true}
	h := secServer(sec, map[string]domain.Principal{"pending": pending})
	for _, p := range [][2]string{{"GET", "/api/auth/sessions"}, {"GET", "/api/users"}} {
		rec := do(h, p[0], p[1], "pending", "")
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), "mfa_setup_required") {
			t.Fatalf("%s: %d %s", p[1], rec.Code, rec.Body.String())
		}
	}
	for _, p := range [][3]string{{"GET", "/api/auth/security", ""}, {"POST", "/api/auth/mfa/enroll", `{"password":"x"}`}, {"POST", "/api/auth/mfa/confirm", `{"code":"123456"}`}, {"GET", "/api/auth/me", ""}} {
		if rec := do(h, p[0], p[1], "pending", p[2]); rec.Code >= 400 {
			t.Fatalf("%s must stay reachable to finish enrolment: %d %s", p[1], rec.Code, rec.Body.String())
		}
	}
}

func TestSessionListHidesSecretsAndMasksIP(t *testing.T) {
	uid := uuid.New()
	sec := &secStub{sessions: []domain.SessionInfo{{
		ID: uuid.New(), Current: true, StartedAt: fixedNow, LastActive: fixedNow, ExpiresAt: fixedNow.Add(time.Hour),
		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36",
		IPAddress: "203.0.113.77",
	}}}
	h := secServer(sec, map[string]domain.Principal{"t": {UserID: uid, Roles: []domain.Role{domain.RoleStudent}}})
	rec := do(h, "GET", "/api/auth/sessions", "t", "")
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	b := rec.Body.String()
	for _, banned := range []string{"refresh", "token", "hash", "203.0.113.77", "Mozilla"} {
		if strings.Contains(strings.ToLower(b), strings.ToLower(banned)) {
			t.Fatalf("listing leaks %q: %s", banned, b)
		}
	}
	for _, want := range []string{`"browser":"Chrome"`, `"os":"Windows"`, `"kind":"desktop"`, `203.0.113.0/24`, `"current":true`} {
		if !strings.Contains(b, want) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
	if rec := do(h, "DELETE", "/api/auth/sessions/not-a-uuid", "t", ""); rec.Code != 404 {
		t.Fatalf("bad id: %d", rec.Code)
	}
}

func TestAdminResetMFAIsAdminOnly(t *testing.T) {
	sec := &secStub{}
	h := secServer(sec, map[string]domain.Principal{
		"admin":   {UserID: uuid.New(), Roles: []domain.Role{domain.RoleAdmin}},
		"teacher": {UserID: uuid.New(), Roles: []domain.Role{domain.RoleTeacher}},
	})
	path := "/api/admin/users/" + uuid.New().String() + "/mfa"
	if rec := do(h, "DELETE", path, "teacher", ""); rec.Code != 403 || len(sec.calls) != 0 {
		t.Fatalf("teacher: %d %v", rec.Code, sec.calls)
	}
	if rec := do(h, "DELETE", path, "admin", ""); rec.Code != 204 || len(sec.calls) != 1 {
		t.Fatalf("admin: %d %v", rec.Code, sec.calls)
	}
}

func TestDeviceAndIPHelpers(t *testing.T) {
	cases := []struct{ ua, browser, os, kind string }{
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605 Version/17.0 Mobile Safari/604", "Safari", "iOS", "mobile"},
		{"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537 Chrome/126 Mobile Safari/537", "Chrome", "Android", "mobile"},
		{"Mozilla/5.0 (Windows NT 10.0) Chrome/126 Safari/537 Edg/126", "Microsoft Edge", "Windows", "desktop"},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:127.0) Gecko/20100101 Firefox/127.0", "Firefox", "Linux", "desktop"},
		{"", "Navegador desconocido", "Sistema desconocido", "unknown"},
	}
	for _, c := range cases {
		if d := describeDevice(c.ua); d.Browser != c.browser || d.OS != c.os || d.Kind != c.kind {
			t.Errorf("%q -> %+v", c.ua, d)
		}
	}
	if maskIP("203.0.113.77") != "203.0.113.0/24" || maskIP("2001:db8:abcd:12::1") != "2001:db8:abcd::/48" || maskIP("junk") != "" || maskIP("") != "" {
		t.Fatalf("maskIP: %q %q", maskIP("203.0.113.77"), maskIP("2001:db8:abcd:12::1"))
	}
}
