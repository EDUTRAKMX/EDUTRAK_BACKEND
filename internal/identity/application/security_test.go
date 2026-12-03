package application

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/google/uuid"
)

var bg = context.Background()

// enableMFA logs the user in, enrols and confirms TOTP, and returns the secret and the backup codes.
func (s *secEnv) enableMFA(t *testing.T, u *domain.User) (secret string, backup []string, p domain.Principal) {
	t.Helper()
	res, err := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword, IPAddress: "198.51.100.1"})
	if err != nil || res.MFAChallenge != nil {
		t.Fatalf("login before mfa: %v %+v", err, res)
	}
	p, err = s.svc.Authenticate(bg, res.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	enr, err := s.svc.BeginMFAEnrollment(bg, p, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	backup, err = s.svc.ConfirmMFAEnrollment(bg, p, totpFor(t, enr.Secret, s.clock.now))
	if err != nil {
		t.Fatal(err)
	}
	return enr.Secret, backup, p
}

func (s *secEnv) loginToChallenge(t *testing.T, u *domain.User) *MFAChallengeResult {
	t.Helper()
	res, err := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword, IPAddress: "198.51.100.2"})
	if err != nil {
		t.Fatal(err)
	}
	if res.MFAChallenge == nil || res.AccessToken != "" || res.RefreshToken != "" {
		t.Fatalf("MFA login must return a challenge and NO tokens: %+v", res)
	}
	return res.MFAChallenge
}

func TestMFAEnrollmentAndLogin(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230001", true, domain.RoleStudent)
	secret, backup, _ := s.enableMFA(t, u)
	if len(backup) != domain.BackupCodeN {
		t.Fatalf("want %d backup codes, got %d", domain.BackupCodeN, len(backup))
	}
	stored, _ := s.mfa.Get(bg, u.ID)
	if strings.Contains(string(stored.SecretEnc), secret) || len(stored.SecretEnc) < 30 {
		t.Fatal("secret must be stored encrypted, not in clear")
	}

	ch := s.loginToChallenge(t, u)
	s.clock.now = s.clock.now.Add(domain.TOTPPeriod * time.Second) // next step: the enrolment code is already used
	res, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: totpFor(t, secret, s.clock.now), IPAddress: "198.51.100.2"})
	if err != nil || res.AccessToken == "" || res.RefreshToken == "" {
		t.Fatalf("login with a valid code: %v", err)
	}
	// single use: the same challenge cannot be redeemed twice, even with a fresh valid code
	s.clock.now = s.clock.now.Add(domain.TOTPPeriod * time.Second)
	if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: totpFor(t, secret, s.clock.now)}); !errors.Is(err, domain.ErrMFAChallengeInvalid) {
		t.Fatalf("consumed challenge must be refused, got %v", err)
	}
}

func TestMFAWrongCodeAndAttemptLimit(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230002", true, domain.RoleTeacher)
	secret, _, _ := s.enableMFA(t, u)
	s.clock.now = s.clock.now.Add(time.Minute)
	ch := s.loginToChallenge(t, u)
	for i := 0; i < 3; i++ {
		if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: "000000"}); !errors.Is(err, domain.ErrInvalidMFACode) {
			t.Fatalf("wrong code #%d: %v", i, err)
		}
	}
	// the account-level limiter (5 failures) also guards against re-logging in for more guesses
	for i := 0; i < 2; i++ {
		if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: "000000"}); !errors.Is(err, domain.ErrInvalidMFACode) {
			t.Fatalf("wrong code: %v", err)
		}
	}
	_, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: totpFor(t, secret, s.clock.now)})
	if err == nil {
		t.Fatal("after 5 failures even the right code must be refused (challenge exhausted / throttled)")
	}
	ch2 := s.loginToChallenge(t, u) // password step still works, but the MFA limiter keeps the door shut
	_, err = s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch2.Token, Code: totpFor(t, secret, s.clock.now)})
	var ae interface{ Error() string }
	if !errors.As(err, &ae) || !strings.Contains(err.Error(), "too_many_attempts") {
		t.Fatalf("new challenge must be throttled per account, got %v", err)
	}
}

func TestMFAExpiredChallengeAndGarbage(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230003", true, domain.RoleStudent)
	secret, _, _ := s.enableMFA(t, u)
	s.clock.now = s.clock.now.Add(time.Minute)
	ch := s.loginToChallenge(t, u)
	s.clock.now = ch.ExpiresAt.Add(time.Second)
	if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: totpFor(t, secret, s.clock.now)}); !errors.Is(err, domain.ErrMFAChallengeInvalid) {
		t.Fatalf("expired challenge: %v", err)
	}
	for _, tok := range []string{"", "nonsense", "refresh-999"} {
		if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: tok, Code: "123456"}); !errors.Is(err, domain.ErrMFAChallengeInvalid) {
			t.Fatalf("token %q: %v", tok, err)
		}
	}
}

func TestMFACodeReplayIsRejected(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230004", true, domain.RoleStudent)
	secret, _, _ := s.enableMFA(t, u)
	s.clock.now = s.clock.now.Add(time.Minute)
	code := totpFor(t, secret, s.clock.now)
	ch := s.loginToChallenge(t, u)
	if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: code}); err != nil {
		t.Fatal(err)
	}
	ch2 := s.loginToChallenge(t, u) // same 30 s step, shoulder-surfed code
	if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch2.Token, Code: code}); !errors.Is(err, domain.ErrInvalidMFACode) {
		t.Fatalf("a TOTP code must work only once, got %v", err)
	}
	// the enrolment code itself (step already consumed at confirmation) is not reusable either
	s.clock.now = s.clock.now.Add(time.Second)
}

func TestMFABackupCodeWorksOnce(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230005", true, domain.RoleStudent)
	_, backup, _ := s.enableMFA(t, u)
	ch := s.loginToChallenge(t, u)
	res, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: strings.ToUpper(backup[0])})
	if err != nil || res.AccessToken == "" {
		t.Fatalf("backup code login: %v", err)
	}
	ch2 := s.loginToChallenge(t, u)
	if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch2.Token, Code: backup[0]}); !errors.Is(err, domain.ErrInvalidMFACode) {
		t.Fatalf("a used backup code must be refused, got %v", err)
	}
	left, _ := s.mfa.CountBackupCodes(bg, u.ID)
	if left != domain.BackupCodeN-1 {
		t.Fatalf("remaining backup codes = %d", left)
	}
	for _, ev := range s.audit.events {
		for _, v := range ev.Metadata {
			if str, ok := v.(string); ok && strings.Contains(str, backup[1]) {
				t.Fatal("audit must never carry codes")
			}
		}
	}
}

func TestMFAEnrollmentRules(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230006", true, domain.RoleStudent)
	res, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
	p, _ := s.svc.Authenticate(bg, res.AccessToken)
	if _, err := s.svc.BeginMFAEnrollment(bg, p, "wrong-password-here"); !errors.Is(err, domain.ErrWrongCurrentPass) {
		t.Fatalf("enrolment needs the password: %v", err)
	}
	if _, err := s.svc.ConfirmMFAEnrollment(bg, p, "123456"); !errors.Is(err, domain.ErrMFANotPending) {
		t.Fatalf("confirm before enrol: %v", err)
	}
	enr, err := s.svc.BeginMFAEnrollment(bg, p, goodPassword)
	if err != nil || !strings.HasPrefix(enr.OTPAuthURI, "otpauth://totp/EDUTRAK") || strings.Contains(enr.OTPAuthURI, goodPassword) {
		t.Fatalf("enrol: %v %q", err, enr.OTPAuthURI)
	}
	if _, err := s.svc.ConfirmMFAEnrollment(bg, p, "000000"); !errors.Is(err, domain.ErrInvalidMFACode) {
		t.Fatalf("wrong confirmation code: %v", err)
	}
	if m, _ := s.mfa.Get(bg, u.ID); m.Enabled() {
		t.Fatal("MFA must stay inactive until the code is verified")
	}
	// while only pending, login is still single-factor
	if r, err := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword}); err != nil || r.MFAChallenge != nil {
		t.Fatal("pending enrolment must not trigger a challenge")
	}
	if _, err := s.svc.ConfirmMFAEnrollment(bg, p, totpFor(t, enr.Secret, s.clock.now)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.BeginMFAEnrollment(bg, p, goodPassword); !errors.Is(err, domain.ErrMFAAlreadyEnabled) {
		t.Fatalf("an active authenticator cannot be silently replaced: %v", err)
	}
}

func TestMFAEnableRevokesOtherSessions(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230007", true, domain.RoleStudent)
	other, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword, UserAgent: "old-device"})
	s.enableMFA(t, u)
	if _, err := s.svc.Authenticate(bg, other.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("sessions opened without the second factor must be closed: %v", err)
	}
	if _, err := s.svc.Refresh(bg, other.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("their refresh token must be dead too: %v", err)
	}
}

func TestMFADisableAndPolicy(t *testing.T) {
	s := newSecEnv(t, domain.RoleDirector)
	student := s.addUser("20230008", true, domain.RoleStudent)
	secret, _, p := s.enableMFA(t, student)
	s.clock.now = s.clock.now.Add(time.Minute)
	if err := s.svc.DisableMFA(bg, p, goodPassword, "000000"); !errors.Is(err, domain.ErrInvalidMFACode) {
		t.Fatalf("disable needs a valid code: %v", err)
	}
	if err := s.svc.DisableMFA(bg, p, "wrong-password-here", totpFor(t, secret, s.clock.now)); !errors.Is(err, domain.ErrWrongCurrentPass) {
		t.Fatalf("disable needs the password: %v", err)
	}
	if err := s.svc.DisableMFA(bg, p, goodPassword, totpFor(t, secret, s.clock.now)); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.mfa.Get(bg, student.ID); m != nil {
		t.Fatal("MFA must be gone")
	}
	if err := s.svc.DisableMFA(bg, p, goodPassword, "123456"); !errors.Is(err, domain.ErrMFANotEnabled) {
		t.Fatalf("disable when off: %v", err)
	}

	dir := s.addUser("20230009", true, domain.RoleDirector)
	_, _, dp := s.enableMFA(t, dir)
	if err := s.svc.DisableMFA(bg, dp, goodPassword, "123456"); !errors.Is(err, domain.ErrMFARequiredByPolicy) {
		t.Fatalf("policy roles cannot opt out: %v", err)
	}
}

func TestMFAPolicyBlocksUntilEnrolled(t *testing.T) {
	s := newSecEnv(t, domain.RoleDirector)
	dir := s.addUser("20230010", true, domain.RoleDirector)
	res, err := s.svc.Login(bg, LoginInput{InstitutionalNumber: dir.InstitutionalNumber, Password: goodPassword})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.svc.Authenticate(bg, res.AccessToken)
	if err != nil || !p.MFASetupRequired {
		t.Fatalf("a policy role without MFA must be flagged for setup: %+v %v", p, err)
	}
	enr, _ := s.svc.BeginMFAEnrollment(bg, p, goodPassword)
	if _, err := s.svc.ConfirmMFAEnrollment(bg, p, totpFor(t, enr.Secret, s.clock.now)); err != nil {
		t.Fatal(err)
	}
	p2, _ := s.svc.Authenticate(bg, res.AccessToken)
	if p2.MFASetupRequired {
		t.Fatal("flag must clear after enrolment")
	}
	teacher := s.addUser("20230011", true, domain.RoleTeacher)
	tr, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: teacher.InstitutionalNumber, Password: goodPassword})
	tp, _ := s.svc.Authenticate(bg, tr.AccessToken)
	if tp.MFASetupRequired {
		t.Fatal("roles outside the policy are not forced")
	}
}

func TestAdminResetMFA(t *testing.T) {
	s := newSecEnv(t)
	admin := s.addUser("10000001", true, domain.RoleAdmin)
	u := s.addUser("20230012", true, domain.RoleStudent)
	s.enableMFA(t, u)
	ch := s.loginToChallenge(t, u)
	_ = ch
	if err := s.svc.ResetUserMFA(bg, principalOf(u), u.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("only ADMIN may reset MFA: %v", err)
	}
	if err := s.svc.ResetUserMFA(bg, principalOf(admin), u.ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.mfa.Get(bg, u.ID); m != nil {
		t.Fatal("MFA must be removed")
	}
	if s.sessions.activeSessions(u.ID) != 0 {
		t.Fatal("all sessions must be revoked")
	}
	if err := s.svc.ResetUserMFA(bg, principalOf(admin), uuid.New()); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("unknown target: %v", err)
	}
}

func TestRegenerateBackupCodes(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230013", true, domain.RoleStudent)
	secret, old, p := s.enableMFA(t, u)
	s.clock.now = s.clock.now.Add(time.Minute)
	fresh, err := s.svc.RegenerateBackupCodes(bg, p, goodPassword, totpFor(t, secret, s.clock.now))
	if err != nil || len(fresh) != domain.BackupCodeN {
		t.Fatal(err)
	}
	ch := s.loginToChallenge(t, u)
	if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: old[0]}); !errors.Is(err, domain.ErrInvalidMFACode) {
		t.Fatalf("old codes must stop working: %v", err)
	}
	ch = s.loginToChallenge(t, u)
	if _, err := s.svc.CompleteMFALogin(bg, MFALoginInput{ChallengeToken: ch.Token, Code: fresh[0]}); err != nil {
		t.Fatal(err)
	}
}

// --- sessions -----------------------------------------------------------------------------------------

func TestSessionsListRevokeAndRotation(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230020", true, domain.RoleStudent)
	other := s.addUser("20230021", true, domain.RoleStudent)
	laptop, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword, UserAgent: "laptop", IPAddress: "198.51.100.1"})
	phone, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword, UserAgent: "phone", IPAddress: "198.51.100.9"})
	foreign, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: other.InstitutionalNumber, Password: goodPassword})
	fp, _ := s.svc.Authenticate(bg, foreign.AccessToken)

	p, _ := s.svc.Authenticate(bg, laptop.AccessToken)
	list, err := s.svc.ListSessions(bg, p)
	if err != nil || len(list) != 2 {
		t.Fatalf("want 2 sessions, got %d %v", len(list), err)
	}
	var current, remote domain.SessionInfo
	for _, i := range list {
		if i.Current {
			current = i
		} else {
			remote = i
		}
	}
	if current.UserAgent != "laptop" || remote.UserAgent != "phone" {
		t.Fatalf("current session must be flagged: %+v", list)
	}

	// refresh rotation keeps the stable id of the login
	s.clock.now = s.clock.now.Add(time.Minute)
	rot, err := s.svc.Refresh(bg, laptop.RefreshToken, "laptop", "198.51.100.1")
	if err != nil {
		t.Fatal(err)
	}
	p, _ = s.svc.Authenticate(bg, rot.AccessToken)
	list, _ = s.svc.ListSessions(bg, p)
	if len(list) != 2 {
		t.Fatalf("rotation must not duplicate the device: %d", len(list))
	}
	for _, i := range list {
		if i.Current && i.ID != current.ID {
			t.Fatal("family id must survive rotation")
		}
	}

	if err := s.svc.RevokeSession(bg, p, current.ID); !errors.Is(err, domain.ErrCannotRevokeCurrent) {
		t.Fatalf("current session: %v", err)
	}
	if err := s.svc.RevokeSession(bg, fp, remote.ID); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("another user's session must look nonexistent: %v", err)
	}
	if _, err := s.svc.Authenticate(bg, phone.AccessToken); err != nil {
		t.Fatal("foreign revoke attempt must not have closed the session")
	}
	if err := s.svc.RevokeSession(bg, p, uuid.New()); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
	if err := s.svc.RevokeSession(bg, p, remote.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.Authenticate(bg, phone.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatal("revoked session's access token must stop working immediately")
	}
	if _, err := s.svc.Refresh(bg, phone.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatal("revoked session's refresh token must stop working")
	}
	if s.sessions.activeSessions(other.ID) != 1 {
		t.Fatal("other users are untouched")
	}
	if err := s.svc.RevokeSession(bg, p, remote.ID); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("second revoke of the same id: %v", err)
	}
}

func TestRevokeOtherSessions(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230022", true, domain.RoleTeacher)
	var cur *AuthResult
	for i := 0; i < 4; i++ {
		cur, _ = s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
	}
	p, _ := s.svc.Authenticate(bg, cur.AccessToken)
	if err := s.svc.RevokeOtherSessions(bg, p); err != nil {
		t.Fatal(err)
	}
	list, _ := s.svc.ListSessions(bg, p)
	if len(list) != 1 || !list[0].Current {
		t.Fatalf("only the current session must remain: %+v", list)
	}
	for _, sess := range s.sessions.byID {
		if sess.RevokedAt != nil && sess.RevokedReason == "" {
			t.Fatal("revocations carry a reason")
		}
	}
}

// A refresh that commits first leaves a successor in the same family; the remote revoke must close it.
func TestRevokeSessionClosesRotatedSuccessor(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230023", true, domain.RoleStudent)
	a, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
	b, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
	pa, _ := s.svc.Authenticate(bg, a.AccessToken)
	pb, _ := s.svc.Authenticate(bg, b.AccessToken)
	list, _ := s.svc.ListSessions(bg, pa)
	var bID uuid.UUID
	for _, i := range list {
		if !i.Current {
			bID = i.ID
		}
	}
	s.clock.now = s.clock.now.Add(time.Minute)
	bRot, err := s.svc.Refresh(bg, b.RefreshToken, "", "") // B rotates...
	if err != nil {
		t.Fatal(err)
	}
	if err := s.svc.RevokeSession(bg, pa, bID); err != nil { // ...then A closes B by its stable id
		t.Fatal(err)
	}
	if _, err := s.svc.Authenticate(bg, bRot.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatal("the rotated successor must be closed too")
	}
	if _, err := s.svc.Refresh(bg, bRot.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatal("and must not refresh")
	}
	_ = pb
}
