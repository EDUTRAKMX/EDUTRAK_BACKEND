package app_test

import (
	"bytes"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/edutrak/backend/internal/platform/config"
)

// MFA, session management and password recovery through the full HTTP stack on a real PostgreSQL. Accounts
// come from newWorld (fictitious). Delivery uses the development console sender, which writes the code to
// the log: the tests read it from there. No external provider is contacted.

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

type secWorld struct {
	*world
	logs *lockedBuf
}

func newSecWorld(t *testing.T, mutate ...func(*config.Config)) *secWorld {
	t.Helper()
	buf := &lockedBuf{}
	log := slog.New(slog.NewJSONHandler(buf, nil))
	w := newWorldLogged(t, func(c *config.Config) {
		c.DataEncryptionKey = []byte("0123456789abcdef0123456789abcdef")
		c.RecoveryDevConsole = true
		c.RecoveryMaxPerAccount, c.RecoveryMaxPerIP, c.RecoveryRateWindow = 5, 100, time.Hour
		c.MFAChallengeTTL = 5 * time.Minute
		for _, m := range mutate {
			m(c)
		}
	}, log)
	return &secWorld{w, buf}
}

// codeFor returns the most recent delivery code printed for a destination. Recovery codes are delivered in
// the background (so the response time does not reveal whether the account exists), hence the short wait.
func (w *secWorld) codeFor(to string) string {
	w.t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		w.logs.mu.Lock()
		dump := w.logs.b.String()
		w.logs.mu.Unlock()
		code := ""
		for _, line := range strings.Split(dump, "\n") {
			var rec map[string]any
			if json.Unmarshal([]byte(line), &rec) != nil || rec["to"] != to {
				continue
			}
			code, _ = rec["code"].(string)
		}
		if code != "" {
			return code
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("no code delivered to %s; log:\n%s", to, dump)
		}
	}
}

// deliveryCount is how many codes have been delivered to `to` so far.
func (w *secWorld) deliveryCount(to string) int {
	w.logs.mu.Lock()
	dump := w.logs.b.String()
	w.logs.mu.Unlock()
	n := 0
	for _, line := range strings.Split(dump, "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["to"] == to {
			if c, _ := rec["code"].(string); c != "" {
				n++
			}
		}
	}
	return n
}

// codeAfter waits for a delivery newer than the first `seen` ones (delivery is asynchronous) and returns its code.
func (w *secWorld) codeAfter(to string, seen int) string {
	w.t.Helper()
	for deadline := time.Now().Add(3 * time.Second); w.deliveryCount(to) <= seen; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			w.t.Fatalf("no new code delivered to %s", to)
		}
	}
	return w.codeFor(to)
}

func (w *secWorld) logContains(s string) bool {
	w.logs.mu.Lock()
	defer w.logs.mu.Unlock()
	return strings.Contains(w.logs.b.String(), s)
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

func (w *secWorld) loginTokens(number string) (access, refresh string) {
	w.t.Helper()
	r := w.login(number)
	if r.status != 200 {
		w.t.Fatalf("login %s: %d %s", number, r.status, r.body)
	}
	access, _ = r.json(w.t)["access_token"].(string)
	return access, r.refreshCookie()
}

func totpAt(t *testing.T, secretB32 string, offsetSteps int64) string {
	t.Helper()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secretB32)
	if err != nil {
		t.Fatal(err)
	}
	return domain.TOTPCode(secret, domain.TOTPStep(time.Now())+offsetSteps)
}

// enableMFA enrols the account behind access and returns the Base32 secret and the backup codes.
func (w *secWorld) enableMFA(access string) (string, []string) {
	w.t.Helper()
	r := w.c.do("POST", "/api/auth/mfa/enroll", access, `{"password":"`+acadPass+`"}`)
	if r.status != 200 {
		w.t.Fatalf("enroll: %d %s", r.status, r.body)
	}
	secret, _ := r.json(w.t)["secret"].(string)
	c := w.c.do("POST", "/api/auth/mfa/confirm", access, `{"code":"`+totpAt(w.t, secret, 0)+`"}`)
	if c.status != 200 {
		w.t.Fatalf("confirm: %d %s", c.status, c.body)
	}
	var out struct {
		Codes []string `json:"backup_codes"`
	}
	_ = json.Unmarshal([]byte(c.body), &out)
	return secret, out.Codes
}

func (w *secWorld) challenge(number string) string {
	w.t.Helper()
	r := w.login(number)
	m := r.json(w.t)
	if r.status != 200 || m["mfa_required"] != true || r.refreshCookie() != "" || m["access_token"] != nil {
		w.t.Fatalf("expected an MFA challenge with no cookie or token: %d %s", r.status, r.body)
	}
	tok, _ := m["challenge_token"].(string)
	return tok
}

func (w *secWorld) mfaVerify(challenge, code string) resp {
	return w.c.do("POST", "/api/auth/mfa/verify", "", `{"challenge_token":`+jsonString(challenge)+`,"code":`+jsonString(code)+`}`)
}

func TestSecurityMFAFlowOnPostgres(t *testing.T) {
	w := newSecWorld(t)
	access, _ := w.loginTokens("40000001")
	_, otherRefresh := w.loginTokens("40000001") // a second device, opened without the second factor

	if r := w.c.do("POST", "/api/auth/mfa/enroll", access, `{"password":"wrong-password-xx"}`); r.status != 422 || r.errCode(t) != "wrong_current_password" {
		t.Fatalf("enrol needs the password: %d %s", r.status, r.body)
	}
	if r := w.c.do("POST", "/api/auth/mfa/confirm", access, `{"code":"123456"}`); r.status != 409 {
		t.Fatalf("confirm before enrol: %d", r.status)
	}
	secret, backup := w.enableMFA(access)
	if len(backup) != 10 {
		t.Fatalf("backup codes: %d", len(backup))
	}
	// at rest: the secret is encrypted and backup codes are hashed
	if n := w.sqlInt(`SELECT count(*) FROM user_mfa WHERE position(convert_to($1,'UTF8') in secret_enc) > 0`, secret); n != 0 {
		t.Fatal("TOTP secret stored in clear")
	}
	if n := w.sqlInt(`SELECT count(*) FROM mfa_backup_codes WHERE code_hash = $1 OR code_hash = $2`, backup[0], strings.ReplaceAll(backup[0], "-", "")); n != 0 {
		t.Fatal("backup code stored in clear")
	}
	// enabling MFA closed the session that predates it
	if r := w.c.refresh(otherRefresh); r.status != 401 {
		t.Fatalf("pre-MFA session must be revoked, got %d", r.status)
	}
	if r := w.c.do("POST", "/api/auth/mfa/enroll", access, `{"password":"`+acadPass+`"}`); r.status != 409 {
		t.Fatalf("an active authenticator must not be replaced: %d", r.status)
	}

	// login now stops at the challenge
	ch := w.challenge("40000001")
	if r := w.mfaVerify(ch, "000000"); r.status != 401 || r.errCode(t) != "invalid_mfa_code" || r.refreshCookie() != "" {
		t.Fatalf("wrong code: %d %s", r.status, r.body)
	}
	good := totpAt(t, secret, 1) // the next step is inside the window and newer than the enrolment code
	ok := w.mfaVerify(ch, good)
	if ok.status != 200 || ok.refreshCookie() == "" || ok.json(t)["access_token"] == nil {
		t.Fatalf("valid code: %d %s", ok.status, ok.body)
	}
	if r := w.mfaVerify(ch, good); r.status != 401 || r.errCode(t) != "mfa_challenge_invalid" {
		t.Fatalf("challenge reuse: %d %s", r.status, r.body)
	}
	// replay of the same code on a fresh challenge
	ch2 := w.challenge("40000001")
	if r := w.mfaVerify(ch2, good); r.status != 401 || r.errCode(t) != "invalid_mfa_code" {
		t.Fatalf("TOTP replay: %d %s", r.status, r.body)
	}
	// garbage challenge
	if r := w.mfaVerify("not-a-challenge", good); r.status != 401 || r.errCode(t) != "mfa_challenge_invalid" {
		t.Fatalf("garbage challenge: %d", r.status)
	}
	// backup code: works once
	if r := w.mfaVerify(ch2, strings.ToUpper(backup[0])); r.status != 200 {
		t.Fatalf("backup code: %d %s", r.status, r.body)
	}
	ch3 := w.challenge("40000001")
	if r := w.mfaVerify(ch3, backup[0]); r.status != 401 {
		t.Fatalf("used backup code accepted: %d", r.status)
	}
	// the new session is usable, and MFA never appears in the audit with secrets
	token, _ := ok.json(t)["access_token"].(string)
	if r := w.c.do("GET", "/api/auth/security", token, ""); r.status != 200 || !strings.Contains(r.body, `"enabled":true`) || !strings.Contains(r.body, `"backup_codes_remaining":9`) {
		t.Fatalf("security summary: %d %s", r.status, r.body)
	}
	if n := w.sqlInt(`SELECT count(*) FROM audit_logs WHERE action IN ('identity.mfa_enabled','identity.mfa_backup_code_used','identity.mfa_enrollment_started')`); n != 3 {
		t.Fatalf("mfa audit events = %d, want 3", n)
	}
	if n := w.sqlInt(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%' || $1 || '%' OR metadata::text LIKE '%' || $2 || '%'`, secret, backup[1]); n != 0 {
		t.Fatal("audit leaks MFA secrets")
	}

	// disable: password + code, then login is single factor again
	if r := w.c.do("POST", "/api/auth/mfa/disable", token, `{"password":"`+acadPass+`","code":"000000"}`); r.status != 401 {
		t.Fatalf("disable with a wrong code: %d", r.status)
	}
	if r := w.c.do("POST", "/api/auth/mfa/disable", token, `{"password":"`+acadPass+`","code":`+jsonString(backup[2])+`}`); r.status != 204 {
		t.Fatalf("disable: %d %s", r.status, w.c.do("GET", "/api/auth/security", token, "").body)
	}
	if r := w.login("40000001"); r.status != 200 || r.json(t)["mfa_required"] != nil {
		t.Fatalf("single factor after disable: %d %s", r.status, r.body)
	}
}

func TestSecurityMFAAttemptLimitAndExpiry(t *testing.T) {
	w := newSecWorld(t)
	access, _ := w.loginTokens("40000002")
	secret, _ := w.enableMFA(access)
	ch := w.challenge("40000002")
	for i := 0; i < 5; i++ {
		if r := w.mfaVerify(ch, "000000"); r.status != 401 {
			t.Fatalf("attempt %d: %d", i, r.status)
		}
	}
	if r := w.mfaVerify(ch, totpAt(t, secret, 1)); r.status == 200 {
		t.Fatal("a right code after 5 failures must not log in")
	}
	// the per-account limiter blocks a fresh challenge too (the password step still works)
	ch2 := w.challenge("40000002")
	if r := w.mfaVerify(ch2, totpAt(t, secret, 1)); r.status != 429 || r.header.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d %s", r.status, r.body)
	}
	// expiry
	w2 := newSecWorld(t)
	acc, _ := w2.loginTokens("40000003")
	sec, _ := w2.enableMFA(acc)
	c := w2.challenge("40000003")
	mustExecSQL(t, w2.db, `UPDATE mfa_challenges SET expires_at = now() - interval '1 second', created_at = now() - interval '10 minutes'`)
	if r := w2.mfaVerify(c, totpAt(t, sec, 1)); r.status != 401 || r.errCode(t) != "mfa_challenge_invalid" {
		t.Fatalf("expired challenge: %d %s", r.status, r.body)
	}
}

func TestSecurityConcurrentTOTPReplayYieldsOneSession(t *testing.T) {
	w := newSecWorld(t)
	access, _ := w.loginTokens("40000004")
	secret, _ := w.enableMFA(access)
	code := totpAt(t, secret, 1)
	const n = 6
	challenges := make([]string, n)
	for i := range challenges {
		// each login consumes the previous challenge, so open them one by one and verify concurrently only once all exist
		challenges[i] = w.challenge("40000004")
	}
	// only the most recent challenge is live (a new login consumes the earlier ones); race the same challenge and code instead
	var wg sync.WaitGroup
	results := make(chan int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- w.mfaVerify(challenges[n-1], code).status
		}()
	}
	wg.Wait()
	close(results)
	wins := 0
	for s := range results {
		if s == 200 {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("%d concurrent redemptions succeeded, want exactly 1", wins)
	}
	// the session that enrolled MFA plus exactly ONE session from the 6 racing redemptions
	if got := w.activeSessions("40000004"); got != 2 {
		t.Fatalf("active sessions = %d, want 2 (enrolling session + one redemption)", got)
	}
}

func TestSecurityMFAPolicyForcesEnrolment(t *testing.T) {
	w := newSecWorld(t, func(c *config.Config) { c.MFARequiredRoles = []string{"DIRECTOR"} })
	access, _ := w.loginTokens("20000001")
	if r := w.c.do("GET", "/api/users", access, ""); r.status != 403 || r.errCode(t) != "mfa_setup_required" {
		t.Fatalf("director without MFA must be limited to setup: %d %s", r.status, r.body)
	}
	if r := w.c.do("GET", "/api/auth/me", access, ""); r.status != 200 {
		t.Fatalf("me stays reachable: %d", r.status)
	}
	w.enableMFA(access)
	if r := w.c.do("GET", "/api/users", access, ""); r.status != 200 {
		t.Fatalf("after enrolment the API opens: %d %s", r.status, r.body)
	}
	if r := w.c.do("POST", "/api/auth/mfa/disable", access, `{"password":"`+acadPass+`","code":"123456"}`); r.status != 403 || r.errCode(t) != "mfa_required_by_policy" {
		t.Fatalf("policy roles cannot disable: %d %s", r.status, r.body)
	}
	// a teacher is not forced
	tAccess, _ := w.loginTokens("30000001")
	if r := w.c.do("GET", "/api/auth/sessions", tAccess, ""); r.status != 200 {
		t.Fatalf("teacher: %d", r.status)
	}
}

func TestSecurityAdminResetsMFA(t *testing.T) {
	w := newSecWorld(t)
	access, _ := w.loginTokens("40000001")
	w.enableMFA(access)
	id := w.ids["s1"]
	if r := w.do("tutor", "DELETE", "/api/admin/users/"+id+"/mfa", ""); r.status != 403 {
		t.Fatalf("non-admin: %d", r.status)
	}
	if r := w.c.do("DELETE", "/api/admin/users/"+id+"/mfa", ""+w.token["admin"], ""); r.status != 204 {
		t.Fatalf("admin: %d %s", r.status, r.body)
	}
	if n := w.sqlInt(`SELECT count(*) FROM user_mfa`); n != 0 {
		t.Fatal("MFA row must be gone")
	}
	if w.activeSessions("40000001") != 0 {
		t.Fatal("sessions must be revoked")
	}
	if r := w.login("40000001"); r.status != 200 || r.json(t)["mfa_required"] != nil {
		t.Fatalf("user can sign in with the password and re-enrol: %d", r.status)
	}
}

func TestSecuritySessionManagementOnPostgres(t *testing.T) {
	w := newSecWorld(t)
	laptop := w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"40000001","password":"`+acadPass+`"}`, "User-Agent", "Mozilla/5.0 (Windows NT 10.0) Chrome/126 Safari/537")
	phone := w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"40000001","password":"`+acadPass+`"}`, "User-Agent", "Mozilla/5.0 (Linux; Android 14) Chrome/126 Mobile Safari/537 <script>alert(1)</script>")
	lapAccess, _ := laptop.json(t)["access_token"].(string)
	foreignAccess, _ := w.loginTokens("40000002")

	list := w.c.do("GET", "/api/auth/sessions", lapAccess, "")
	if list.status != 200 {
		t.Fatalf("list: %d %s", list.status, list.body)
	}
	for _, banned := range []string{"refresh", "token_hash", "<script>", "192.0.2.10"} {
		if strings.Contains(list.body, banned) {
			t.Fatalf("listing leaks %q: %s", banned, list.body)
		}
	}
	var data struct {
		Data []struct {
			ID      string `json:"id"`
			Current bool   `json:"current"`
			Device  struct{ Browser, OS, Kind string }
			IPHint  string `json:"ip_hint"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(list.body), &data)
	var currentID, phoneID string
	count := 0
	for _, s := range data.Data {
		count++
		if s.Current {
			currentID = s.ID
		} else {
			phoneID = s.ID
		}
		if s.IPHint != "192.0.2.0/24" {
			t.Errorf("ip hint %q", s.IPHint)
		}
	}
	if count < 2 || currentID == "" || phoneID == "" {
		t.Fatalf("expected the current and another session: %s", list.body)
	}

	// rotation keeps the stable id and does not duplicate the device
	rot := w.c.refresh(laptop.refreshCookie())
	if rot.status != 200 {
		t.Fatalf("refresh: %d", rot.status)
	}
	newAccess, _ := rot.json(t)["access_token"].(string)
	after := w.c.do("GET", "/api/auth/sessions", newAccess, "")
	if !strings.Contains(after.body, currentID) || strings.Count(after.body, `"id"`) != count {
		t.Fatalf("rotation changed the device identity: before %s after %s", list.body, after.body)
	}

	if r := w.c.do("DELETE", "/api/auth/sessions/"+currentID, newAccess, ""); r.status != 422 || r.errCode(t) != "cannot_revoke_current" {
		t.Fatalf("current: %d %s", r.status, r.body)
	}
	if r := w.c.do("DELETE", "/api/auth/sessions/"+phoneID, foreignAccess, ""); r.status != 404 {
		t.Fatalf("another user's session id must be 404, got %d", r.status)
	}
	if r := w.c.do("DELETE", "/api/auth/sessions/not-a-uuid", newAccess, ""); r.status != 404 {
		t.Fatalf("bad id: %d", r.status)
	}
	if w.c.refresh(phone.refreshCookie()).status != 200 { // still alive after the foreign attempt
		t.Fatal("the foreign attempt closed the session")
	}
	if r := w.c.do("DELETE", "/api/auth/sessions/"+phoneID, newAccess, ""); r.status != 204 {
		t.Fatalf("revoke: %d %s", r.status, r.body)
	}
	if r := w.c.refresh(phone.refreshCookie()); r.status != 401 {
		t.Fatalf("refresh of a revoked device: %d", r.status)
	}
	if n := w.sqlInt(`SELECT count(*) FROM auth_sessions WHERE revoked_reason = 'REMOTE_LOGOUT'`); n < 1 {
		t.Fatal("remote revocations must carry their reason")
	}
	if r := w.c.do("GET", "/api/auth/sessions", "", ""); r.status != 401 {
		t.Fatalf("unauthenticated: %d", r.status)
	}

	// close all the others
	foreignBefore := w.activeSessions("40000002")
	extra := w.login("40000001")
	_ = extra
	if r := w.c.do("DELETE", "/api/auth/sessions", newAccess, ""); r.status != 204 {
		t.Fatalf("revoke others: %d", r.status)
	}
	if got := w.activeSessions("40000001"); got != 1 {
		t.Fatalf("active sessions = %d, want only the current one", got)
	}
	if w.activeSessions("40000002") != foreignBefore {
		t.Fatal("other users must be untouched")
	}
}

// A remote revoke racing with refresh rotations of the target device must always end with the device closed,
// whichever of them commits first.
func TestSecurityRevokeRacingRefreshAlwaysCloses(t *testing.T) {
	w := newSecWorld(t, func(c *config.Config) { c.LoginMaxFailuresPerIP = 10000; c.LoginMaxFailuresPerAccount = 10000 })
	const rounds = 15
	for i := 0; i < rounds; i++ {
		admin := w.login("40000003")
		victim := w.login("40000003")
		adminAccess, _ := admin.json(t)["access_token"].(string)
		list := w.c.do("GET", "/api/auth/sessions", adminAccess, "")
		var d struct {
			Data []struct {
				ID      string
				Current bool
			}
		}
		_ = json.Unmarshal([]byte(list.body), &d)
		var target string
		for _, s := range d.Data {
			if !s.Current {
				target = s.ID
			}
		}
		if target == "" {
			t.Fatalf("round %d: no target in %s", i, list.body)
		}
		var wg sync.WaitGroup
		var revokeStatus int
		cookie := victim.refreshCookie()
		wg.Add(3)
		go func() {
			defer wg.Done()
			revokeStatus = w.c.do("DELETE", "/api/auth/sessions/"+target, adminAccess, "").status
		}()
		go func() { defer wg.Done(); w.c.refresh(cookie) }()
		go func() { defer wg.Done(); w.c.refresh(cookie) }()
		wg.Wait()
		if revokeStatus != 204 {
			t.Fatalf("round %d: revoke status %d", i, revokeStatus)
		}
		live := w.sqlInt(`SELECT count(*) FROM auth_sessions WHERE family_id = $1 AND revoked_at IS NULL`, target)
		if live != 0 {
			t.Fatalf("round %d: %d session(s) of the revoked device survived the race", i, live)
		}
		w.c.logout(admin.refreshCookie())
	}
}

func TestSecurityPasswordRecoveryEmailOnPostgres(t *testing.T) {
	w := newSecWorld(t)
	access, _ := w.loginTokens("40000001")
	secret, _ := w.enableMFA(access)
	oldAccess, _ := w.loginAfterMFA("40000001", secret)
	to := "40000001@uttcampus.edu.mx"

	r := w.c.do("POST", "/api/auth/recovery/request", "", `{"identifier":"40000001","method":"EMAIL"}`)
	if r.status != 202 {
		t.Fatalf("request: %d %s", r.status, r.body)
	}
	id, _ := r.json(t)["recovery_id"].(string)
	code := w.codeFor(to)
	if n := w.sqlInt(`SELECT count(*) FROM password_recovery_requests WHERE code_hash = $1`, code); n != 0 {
		t.Fatal("recovery code stored in clear")
	}
	if r := w.c.do("POST", "/api/auth/recovery/verify", "", `{"recovery_id":"`+id+`","code":"00000000"}`); r.status != 401 || r.errCode(t) != "invalid_recovery_code" {
		t.Fatalf("wrong code: %d %s", r.status, r.body)
	}
	v := w.c.do("POST", "/api/auth/recovery/verify", "", `{"recovery_id":"`+id+`","code":"`+code+`"}`)
	if v.status != 200 {
		t.Fatalf("verify: %d %s", v.status, v.body)
	}
	token, _ := v.json(t)["reset_token"].(string)
	if r := w.c.do("POST", "/api/auth/recovery/verify", "", `{"recovery_id":"`+id+`","code":"`+code+`"}`); r.status != 401 {
		t.Fatalf("code replay: %d", r.status)
	}
	if r := w.c.do("POST", "/api/auth/recovery/reset", "", `{"reset_token":"`+token+`","new_password":"short"}`); r.status != 422 {
		t.Fatalf("weak password: %d %s", r.status, r.body)
	}
	if r := w.c.do("POST", "/api/auth/recovery/reset", "", `{"reset_token":"`+token+`","new_password":"`+newPass+`"}`); r.status != 204 {
		t.Fatalf("reset: %d %s", r.status, r.body)
	}
	if r := w.c.do("POST", "/api/auth/recovery/reset", "", `{"reset_token":"`+token+`","new_password":"another-fresh-passphrase"}`); r.status != 401 {
		t.Fatalf("reset token replay: %d", r.status)
	}
	if r := w.c.do("GET", "/api/auth/me", oldAccess, ""); r.status != 401 {
		t.Fatalf("existing sessions must be revoked: %d", r.status)
	}
	if n := w.sqlInt(`SELECT count(*) FROM auth_sessions WHERE revoked_reason = 'PASSWORD_RECOVERED'`); n < 1 {
		t.Fatal("revocation reason missing")
	}
	// MFA survives: the new password still hits the challenge
	lr := w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"40000001","password":"`+newPass+`"}`)
	if lr.status != 200 || lr.json(t)["mfa_required"] != true || lr.refreshCookie() != "" {
		t.Fatalf("login after recovery must still need MFA: %d %s", lr.status, lr.body)
	}
	if n := w.sqlInt(`SELECT count(*) FROM audit_logs WHERE action = 'identity.password_recovered'`); n != 1 {
		t.Fatalf("audit rows = %d", n)
	}
	if w.logContains(newPass) || w.logContains(token) {
		t.Fatal("secrets reached the logs")
	}
}

func (w *secWorld) loginAfterMFA(number, secret string) (access, refresh string) {
	w.t.Helper()
	ch := w.challenge(number)
	r := w.mfaVerify(ch, totpAt(w.t, secret, 1))
	if r.status != 200 {
		w.t.Fatalf("mfa login: %d %s", r.status, r.body)
	}
	access, _ = r.json(w.t)["access_token"].(string)
	return access, r.refreshCookie()
}

func TestSecurityRecoveryDoesNotEnumerateAndIsRateLimited(t *testing.T) {
	w := newSecWorld(t)
	shape := func(r resp) string {
		m := r.json(t)
		keys := []string{}
		for k := range m {
			keys = append(keys, k)
		}
		return fmt.Sprintf("%d %d", r.status, len(keys))
	}
	known := w.c.do("POST", "/api/auth/recovery/request", "", `{"identifier":"40000001","method":"EMAIL"}`)
	ghost := w.c.do("POST", "/api/auth/recovery/request", "", `{"identifier":"99999999","method":"EMAIL"}`)
	inject := w.c.do("POST", "/api/auth/recovery/request", "", `{"identifier":"' OR 1=1; DROP TABLE users;--","method":"EMAIL"}`)
	if shape(known) != shape(ghost) || shape(known) != shape(inject) || known.status != 202 {
		t.Fatalf("answers differ: %s / %s / %s", shape(known), shape(ghost), shape(inject))
	}
	// a ticket for a nonexistent account verifies to the same error as a wrong code
	gid, _ := ghost.json(t)["recovery_id"].(string)
	kid, _ := known.json(t)["recovery_id"].(string)
	g := w.c.do("POST", "/api/auth/recovery/verify", "", `{"recovery_id":"`+gid+`","code":"12345678"}`)
	k := w.c.do("POST", "/api/auth/recovery/verify", "", `{"recovery_id":"`+kid+`","code":"12345678"}`)
	if g.status != 401 || k.status != 401 || g.errCode(t) != k.errCode(t) {
		t.Fatalf("verify answers differ: %d %s / %d %s", g.status, g.body, k.status, k.body)
	}
	if w.sqlInt(`SELECT count(*) FROM users`) != 10 {
		t.Fatal("injection attempt altered the users table")
	}
	if w.logContains("99999999@") {
		t.Fatal("no code may be delivered to a nonexistent account")
	}
	// per-account throttle applies whether or not the account exists
	for _, id := range []string{"40000002", "88888888"} {
		last := 0
		for i := 0; i < 7; i++ {
			last = w.c.do("POST", "/api/auth/recovery/request", "", `{"identifier":"`+id+`","method":"EMAIL"}`).status
		}
		if last != 429 {
			t.Fatalf("%s: 7th request answered %d, want 429", id, last)
		}
	}
	// unconfigured/unknown methods
	if r := w.c.do("POST", "/api/auth/recovery/request", "", `{"identifier":"40000003","method":"PIGEON"}`); r.status != 503 {
		t.Fatalf("unknown method: %d %s", r.status, r.body)
	}
	if r := w.c.do("GET", "/api/auth/recovery/methods", "", ""); r.status != 200 || !strings.Contains(r.body, "EMAIL") {
		t.Fatalf("methods: %d %s", r.status, r.body)
	}
}

func TestSecurityPhoneSMSCallAndSecretQuestionOnPostgres(t *testing.T) {
	w := newSecWorld(t)
	access, _ := w.loginTokens("40000003")
	phone := "+525512345678"

	if r := w.c.do("PUT", "/api/auth/phone", access, `{"password":"`+acadPass+`","phone":"12345"}`); r.status != 422 || r.errCode(t) != "invalid_phone" {
		t.Fatalf("E.164: %d %s", r.status, r.body)
	}
	if r := w.c.do("PUT", "/api/auth/phone", access, `{"password":"wrong-password-xx","phone":"`+phone+`"}`); r.status != 422 {
		t.Fatalf("password: %d", r.status)
	}
	// before verification the number is not a destination
	w.c.do("POST", "/api/auth/recovery/request", "", `{"identifier":"40000003","method":"SMS"}`)
	if w.logContains(`"method":"SMS","purpose":"password_recovery"`) {
		t.Fatal("SMS recovery sent without a verified phone")
	}
	if r := w.c.do("PUT", "/api/auth/phone", access, `{"password":"`+acadPass+`","phone":"`+phone+`"}`); r.status != 202 {
		t.Fatalf("start: %d %s", r.status, r.body)
	}
	if n := w.sqlInt(`SELECT count(*) FROM user_phones WHERE position(convert_to('5512345678','UTF8') in pending_phone_enc) > 0`); n != 0 {
		t.Fatal("phone stored in clear")
	}
	if r := w.c.do("POST", "/api/auth/phone/verify", access, `{"code":"00000000"}`); r.status != 422 {
		t.Fatalf("wrong phone code: %d", r.status)
	}
	if r := w.c.do("POST", "/api/auth/phone/verify", access, `{"code":"`+w.codeFor(phone)+`"}`); r.status != 204 {
		t.Fatalf("verify: %d %s", r.status, r.body)
	}
	sum := w.c.do("GET", "/api/auth/security", access, "")
	if !strings.Contains(sum.body, `"configured":true`) || strings.Contains(sum.body, "5512345678") {
		t.Fatalf("summary must show only a hint: %s", sum.body)
	}

	// secret question: a complement of the delivered code
	if r := w.c.do("PUT", "/api/auth/secret-question", access, `{"password":"`+acadPass+`","question_code":"FIRST_BOOK","answer":"El Principito"}`); r.status != 204 {
		t.Fatalf("set question: %d %s", r.status, r.body)
	}
	if n := w.sqlInt(`SELECT count(*) FROM user_secret_questions WHERE answer_hash LIKE '$argon2id$%'`); n != 1 {
		t.Fatal("answer must be an Argon2id hash")
	}

	for _, method := range []string{"SMS", "CALL"} {
		seen := w.deliveryCount(phone)
		rq := w.c.do("POST", "/api/auth/recovery/request", "", `{"identifier":"40000003","method":"`+method+`"}`)
		if rq.status != 202 {
			t.Fatalf("%s request: %d %s", method, rq.status, rq.body)
		}
		id, _ := rq.json(t)["recovery_id"].(string)
		v := w.c.do("POST", "/api/auth/recovery/verify", "", `{"recovery_id":"`+id+`","code":"`+w.codeAfter(phone, seen)+`"}`)
		if v.status != 200 {
			t.Fatalf("%s verify: %d %s", method, v.status, v.body)
		}
		q, _ := v.json(t)["secret_question"].(map[string]any)
		if q == nil || q["code"] != "FIRST_BOOK" {
			t.Fatalf("question must appear only after the code: %s", v.body)
		}
		token, _ := v.json(t)["reset_token"].(string)
		if r := w.c.do("POST", "/api/auth/recovery/reset", "", `{"reset_token":"`+token+`","new_password":"`+newPass+`"}`); r.status != 401 || r.errCode(t) != "invalid_secret_answer" {
			t.Fatalf("missing answer: %d %s", r.status, r.body)
		}
		if method == "SMS" {
			if r := w.c.do("POST", "/api/auth/recovery/reset", "", `{"reset_token":"`+token+`","new_password":"`+newPass+`","secret_answer":"  el   PRINCIPITO "}`); r.status != 204 {
				t.Fatalf("reset with answer: %d %s", r.status, r.body)
			}
		}
	}
	if w.logContains("El Principito") || w.logContains("el principito") {
		t.Fatal("secret answers must never be logged")
	}
}
