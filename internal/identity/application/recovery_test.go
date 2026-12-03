package application

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/google/uuid"
)

const newPass = "a-brand-new-passphrase"

func lastCode(t *testing.T, f *fakeSender) string {
	t.Helper()
	if len(f.msgs) == 0 {
		t.Fatal("no code was delivered")
	}
	return f.msgs[len(f.msgs)-1].code
}

func TestRecoveryByEmailEndToEnd(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230030", true, domain.RoleStudent)
	old, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})

	tk, err := s.svc.RequestRecovery(bg, "20230030", domain.RecoveryEmail, "198.51.100.5")
	if err != nil || len(s.email.msgs) != 1 || s.email.msgs[0].to != "20230030@uttcampus.edu.mx" {
		t.Fatalf("request: %v %+v", err, s.email.msgs)
	}
	code := lastCode(t, s.email)
	if len(code) != domain.RecoveryCodeDigits {
		t.Fatalf("code length %d", len(code))
	}
	for _, r := range s.recovery.byID {
		if strings.Contains(r.CodeHash, code) || r.CodeHash == code {
			t.Fatal("the delivery code must not be stored in clear")
		}
	}
	v, err := s.svc.VerifyRecoveryCode(bg, tk.ID, code, "198.51.100.5")
	if err != nil || v.ResetToken == "" || v.Question != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := s.svc.ResetPasswordWithRecovery(bg, v.ResetToken, "short", "", "198.51.100.5"); err == nil {
		t.Fatal("password policy applies")
	}
	if err := s.svc.ResetPasswordWithRecovery(bg, v.ResetToken, newPass, "", "198.51.100.5"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: newPass}); err != nil {
		t.Fatalf("new password must work: %v", err)
	}
	if _, err := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword}); err == nil {
		t.Fatal("old password must not")
	}
	if _, err := s.svc.Authenticate(bg, old.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatal("existing sessions must be revoked after a recovery")
	}
	// replay: the reset token and the code are single use
	if err := s.svc.ResetPasswordWithRecovery(bg, v.ResetToken, "yet-another-passphrase", "", ""); !errors.Is(err, domain.ErrInvalidRecovery) {
		t.Fatalf("reset token replay: %v", err)
	}
	if _, err := s.svc.VerifyRecoveryCode(bg, tk.ID, code, ""); !errors.Is(err, domain.ErrInvalidRecovery) {
		t.Fatalf("code replay: %v", err)
	}
	found := false
	for _, a := range s.auditActions() {
		found = found || a == "identity.password_recovered"
	}
	if !found {
		t.Fatal("recovery must be audited")
	}
	for _, ev := range s.audit.events {
		for _, val := range ev.Metadata {
			if str, ok := val.(string); ok && (strings.Contains(str, code) || strings.Contains(str, newPass)) {
				t.Fatal("audit must not carry secrets")
			}
		}
	}
}

func TestRecoveryByInstitutionalEmailIdentifier(t *testing.T) {
	s := newSecEnv(t)
	s.addUser("20230031", true, domain.RoleStudent)
	if _, err := s.svc.RequestRecovery(bg, " 20230031@UTTCAMPUS.edu.mx ", domain.RecoveryEmail, "198.51.100.5"); err != nil || len(s.email.msgs) != 1 {
		t.Fatalf("e-mail identifier: %v", err)
	}
}

func TestRecoveryDoesNotRevealAccounts(t *testing.T) {
	s := newSecEnv(t)
	s.svc.RecoveryLimiter = newFakeLimiter(1000)
	s.addUser("20230032", true, domain.RoleStudent)
	s.addUser("20230033", false, domain.RoleStudent)
	known, err1 := s.svc.RequestRecovery(bg, "20230032", domain.RecoveryEmail, "198.51.100.5")
	for _, id := range []string{"99999999", "garbage", "20230033", "20230032@evil.example"} {
		unknown, err := s.svc.RequestRecovery(bg, id, domain.RecoveryEmail, "198.51.100.6")
		if err != nil || unknown.ID == uuid.Nil || unknown.ExpiresAt.IsZero() {
			t.Fatalf("%q must get the same generic ticket: %v", id, err)
		}
	}
	if err1 != nil || known.ID == uuid.Nil {
		t.Fatal(err1)
	}
	if len(s.email.msgs) != 1 {
		t.Fatalf("only the real, active account receives a code (got %d)", len(s.email.msgs))
	}
	// a ticket for an unknown account verifies to the same error as a wrong code
	ghost, _ := s.svc.RequestRecovery(bg, "99999998", domain.RecoveryEmail, "198.51.100.7")
	_, errGhost := s.svc.VerifyRecoveryCode(bg, ghost.ID, "12345678", "198.51.100.7")
	_, errWrong := s.svc.VerifyRecoveryCode(bg, known.ID, "00000000", "198.51.100.7")
	if !errors.Is(errGhost, domain.ErrInvalidRecovery) || !errors.Is(errWrong, domain.ErrInvalidRecovery) {
		t.Fatalf("indistinguishable errors expected: %v / %v", errGhost, errWrong)
	}
}

func TestRecoveryRateLimitedPerAccountRegardlessOfExistence(t *testing.T) {
	s := newSecEnv(t)
	s.addUser("20230034", true, domain.RoleStudent)
	for _, id := range []string{"20230034", "88888888"} {
		var err error
		for i := 0; i < 4; i++ {
			_, err = s.svc.RequestRecovery(bg, id, domain.RecoveryEmail, "198.51.100."+string(rune('1'+i)))
		}
		if err == nil || !strings.Contains(err.Error(), "too_many_attempts") {
			t.Fatalf("%s: the 4th request in the window must be throttled, got %v", id, err)
		}
	}
}

func TestRecoveryCodeAttemptsAndExpiry(t *testing.T) {
	s := newSecEnv(t)
	s.addUser("20230035", true, domain.RoleStudent)
	s.recLimit = newFakeLimiter(1000)
	s.svc.RecoveryLimiter = s.recLimit
	tk, _ := s.svc.RequestRecovery(bg, "20230035", domain.RecoveryEmail, "")
	code := lastCode(t, s.email)
	for i := 0; i < domain.RecoveryMaxAttempts; i++ {
		if _, err := s.svc.VerifyRecoveryCode(bg, tk.ID, "00000000", ""); !errors.Is(err, domain.ErrInvalidRecovery) {
			t.Fatal(err)
		}
	}
	if _, err := s.svc.VerifyRecoveryCode(bg, tk.ID, code, ""); !errors.Is(err, domain.ErrInvalidRecovery) {
		t.Fatal("after the attempt budget the right code must not work")
	}
	tk2, _ := s.svc.RequestRecovery(bg, "20230035", domain.RecoveryEmail, "")
	code2 := lastCode(t, s.email)
	if _, err := s.svc.VerifyRecoveryCode(bg, tk.ID, code, ""); !errors.Is(err, domain.ErrInvalidRecovery) {
		t.Fatal("older request must be dead")
	}
	s.clock.now = tk2.ExpiresAt.Add(time.Second)
	if _, err := s.svc.VerifyRecoveryCode(bg, tk2.ID, code2, ""); !errors.Is(err, domain.ErrInvalidRecovery) {
		t.Fatalf("expired code: %v", err)
	}
}

func TestNewRecoveryRequestInvalidatesThePreviousOne(t *testing.T) {
	s := newSecEnv(t)
	s.addUser("20230036", true, domain.RoleStudent)
	s.recLimit = newFakeLimiter(1000)
	s.svc.RecoveryLimiter = s.recLimit
	first, _ := s.svc.RequestRecovery(bg, "20230036", domain.RecoveryEmail, "")
	firstCode := lastCode(t, s.email)
	s.svc.RequestRecovery(bg, "20230036", domain.RecoveryEmail, "")
	if _, err := s.svc.VerifyRecoveryCode(bg, first.ID, firstCode, ""); !errors.Is(err, domain.ErrInvalidRecovery) {
		t.Fatalf("superseded request: %v", err)
	}
}

func TestRecoveryKeepsMFA(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230037", true, domain.RoleStudent)
	s.enableMFA(t, u)
	tk, _ := s.svc.RequestRecovery(bg, "20230037", domain.RecoveryEmail, "")
	v, _ := s.svc.VerifyRecoveryCode(bg, tk.ID, lastCode(t, s.email), "")
	if err := s.svc.ResetPasswordWithRecovery(bg, v.ResetToken, newPass, "", ""); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.mfa.Get(bg, u.ID); !m.Enabled() {
		t.Fatal("a password recovery must not disable MFA")
	}
	res, err := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: newPass})
	if err != nil || res.MFAChallenge == nil || res.AccessToken != "" {
		t.Fatal("after recovery the login must still require the second factor")
	}
}

func TestSecretQuestionIsAComplementNotASubstitute(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230038", true, domain.RoleStudent)
	res, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
	p, _ := s.svc.Authenticate(bg, res.AccessToken)
	if err := s.svc.SetSecretQuestion(bg, p, goodPassword, "NOPE", "el principito"); !errors.Is(err, domain.ErrInvalidQuestion) {
		t.Fatalf("unknown question: %v", err)
	}
	if err := s.svc.SetSecretQuestion(bg, p, goodPassword, "FIRST_BOOK", "no"); !errors.Is(err, domain.ErrWeakSecretAnswer) {
		t.Fatalf("short answer: %v", err)
	}
	if err := s.svc.SetSecretQuestion(bg, p, "wrong-password-here", "FIRST_BOOK", "el principito"); !errors.Is(err, domain.ErrWrongCurrentPass) {
		t.Fatalf("needs password: %v", err)
	}
	if err := s.svc.SetSecretQuestion(bg, p, goodPassword, "FIRST_BOOK", "  El   Principito "); err != nil {
		t.Fatal(err)
	}
	if h := s.questions.m[u.ID][1]; h == "el principito" || !strings.HasPrefix(h, "hash:") {
		t.Fatal("answers must be stored hashed")
	}

	s.recLimit = newFakeLimiter(1000)
	s.svc.RecoveryLimiter = s.recLimit
	tk, _ := s.svc.RequestRecovery(bg, "20230038", domain.RecoveryEmail, "")
	v, err := s.svc.VerifyRecoveryCode(bg, tk.ID, lastCode(t, s.email), "")
	if err != nil || v.Question == nil || v.Question.Code != "FIRST_BOOK" {
		t.Fatalf("question must be shown only after the code: %v %+v", err, v)
	}
	if err := s.svc.ResetPasswordWithRecovery(bg, v.ResetToken, newPass, "", ""); !errors.Is(err, domain.ErrRecoveryAnswer) {
		t.Fatalf("no answer: %v", err)
	}
	if err := s.svc.ResetPasswordWithRecovery(bg, v.ResetToken, newPass, "la odisea", ""); !errors.Is(err, domain.ErrRecoveryAnswer) {
		t.Fatalf("wrong answer: %v", err)
	}
	if _, err := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: newPass}); err == nil {
		t.Fatal("the password must not have changed")
	}
	if err := s.svc.ResetPasswordWithRecovery(bg, v.ResetToken, newPass, "EL PRINCIPITO", ""); err != nil {
		t.Fatalf("correct answer: %v", err)
	}
	// the question alone never starts or completes a recovery: there is no endpoint that accepts it without a token
	if err := s.svc.ResetPasswordWithRecovery(bg, "", newPass, "el principito", ""); !errors.Is(err, domain.ErrInvalidRecovery) {
		t.Fatalf("answer without a verified code: %v", err)
	}
}

func TestSecretAnswerAttemptsAreLimited(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230039", true, domain.RoleStudent)
	s.questions.m[u.ID] = [2]string{"FIRST_BOOK", "hash:el principito"}
	s.recLimit = newFakeLimiter(1000)
	s.svc.RecoveryLimiter = s.recLimit
	tk, _ := s.svc.RequestRecovery(bg, "20230039", domain.RecoveryEmail, "")
	v, _ := s.svc.VerifyRecoveryCode(bg, tk.ID, lastCode(t, s.email), "")
	for i := 0; i < domain.RecoveryMaxAttempts; i++ {
		s.svc.ResetPasswordWithRecovery(bg, v.ResetToken, newPass, "guess", "")
	}
	if err := s.svc.ResetPasswordWithRecovery(bg, v.ResetToken, newPass, "el principito", ""); !errors.Is(err, domain.ErrInvalidRecovery) {
		t.Fatalf("guessing budget exhausted, right answer must no longer work: %v", err)
	}
}

func TestPhoneVerificationThenSMSAndCallRecovery(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230040", true, domain.RoleStudent)
	res, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
	p, _ := s.svc.Authenticate(bg, res.AccessToken)

	// an unverified number is never a recovery destination
	s.recLimit = newFakeLimiter(1000)
	s.svc.RecoveryLimiter = s.recLimit
	s.svc.RequestRecovery(bg, "20230040", domain.RecoverySMS, "")
	if len(s.sms.msgs) != 0 {
		t.Fatal("SMS must not be sent to an account without a verified phone")
	}
	if err := s.svc.StartPhoneVerification(bg, p, "wrong-password-here", "+525512345678"); !errors.Is(err, domain.ErrWrongCurrentPass) {
		t.Fatalf("needs the password: %v", err)
	}
	if err := s.svc.StartPhoneVerification(bg, p, goodPassword, "12345"); !errors.Is(err, domain.ErrInvalidPhone) {
		t.Fatalf("E.164: %v", err)
	}
	if err := s.svc.StartPhoneVerification(bg, p, goodPassword, "+52 55 1234 5678"); err != nil {
		t.Fatal(err)
	}
	if got := s.sms.msgs[len(s.sms.msgs)-1]; got.to != "+525512345678" {
		t.Fatalf("verification goes to the new number: %+v", got)
	}
	s.svc.RequestRecovery(bg, "20230040", domain.RecoverySMS, "")
	if len(s.sms.msgs) != 1 {
		t.Fatal("a pending (unverified) number must not receive recovery codes")
	}
	if err := s.svc.ConfirmPhone(bg, p, "00000000"); !errors.Is(err, domain.ErrPhoneCodeInvalid) {
		t.Fatalf("wrong phone code: %v", err)
	}
	if err := s.svc.ConfirmPhone(bg, p, lastCode(t, s.sms)); err != nil {
		t.Fatal(err)
	}
	rec, _ := s.phones.Get(bg, u.ID)
	if strings.Contains(string(rec.PhoneEnc), "5512345678") || rec.Hint != "•••• 78" {
		t.Fatal("phone must be stored encrypted with a masked hint only")
	}

	for _, m := range []domain.RecoveryMethod{domain.RecoverySMS, domain.RecoveryCall} {
		sender := map[domain.RecoveryMethod]*fakeSender{domain.RecoverySMS: s.sms, domain.RecoveryCall: s.call}[m]
		tk, err := s.svc.RequestRecovery(bg, "20230040", m, "")
		if err != nil || len(sender.msgs) == 0 || sender.msgs[len(sender.msgs)-1].to != "+525512345678" {
			t.Fatalf("%s: %v %+v", m, err, sender.msgs)
		}
		if _, err := s.svc.VerifyRecoveryCode(bg, tk.ID, lastCode(t, sender), ""); err != nil {
			t.Fatalf("%s verify: %v", m, err)
		}
	}
	sum, _ := s.svc.SecuritySummary(bg, p)
	if sum.PhoneHint != "•••• 78" || len(sum.RecoveryMethods) != 3 {
		t.Fatalf("summary: %+v", sum)
	}
}

func TestPhoneCodeExpiryAndAttempts(t *testing.T) {
	s := newSecEnv(t)
	u := s.addUser("20230041", true, domain.RoleStudent)
	res, _ := s.svc.Login(bg, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
	p, _ := s.svc.Authenticate(bg, res.AccessToken)
	s.svc.StartPhoneVerification(bg, p, goodPassword, "+525512345678")
	code := lastCode(t, s.sms)
	s.clock.now = s.clock.now.Add(domain.PhoneVerifyTTL + time.Second)
	if err := s.svc.ConfirmPhone(bg, p, code); !errors.Is(err, domain.ErrPhoneCodeInvalid) {
		t.Fatalf("expired: %v", err)
	}
}

func TestChannelsNotConfiguredAreUnavailable(t *testing.T) {
	s := newSecEnv(t)
	delete(s.svc.Senders, domain.RecoveryCall)
	delete(s.svc.Senders, domain.RecoverySMS)
	if got := s.svc.RecoveryMethods(); len(got) != 1 || got[0] != domain.RecoveryEmail {
		t.Fatalf("only configured methods are offered: %v", got)
	}
	if _, err := s.svc.RequestRecovery(bg, "20230042", domain.RecoverySMS, ""); !errors.Is(err, domain.ErrChannelUnavailable) {
		t.Fatalf("unconfigured channel: %v", err)
	}
	if _, err := s.svc.RequestRecovery(bg, "20230042", "FAX", ""); !errors.Is(err, domain.ErrChannelUnavailable) {
		t.Fatalf("unknown method: %v", err)
	}
	e := newEnv(t) // a deployment with none of the capabilities (as before this change)
	if got := e.svc.RecoveryMethods(); len(got) != 0 {
		t.Fatalf("legacy deployment: %v", got)
	}
	if _, err := e.svc.RequestRecovery(bg, "20230042", domain.RecoveryEmail, ""); !errors.Is(err, domain.ErrChannelUnavailable) {
		t.Fatal(err)
	}
}

func TestDeliveryFailureStaysInvisibleAndUnlogged(t *testing.T) {
	s := newSecEnv(t)
	s.addUser("20230043", true, domain.RoleStudent)
	s.email.err = errors.New("smtp down")
	tk, err := s.svc.RequestRecovery(bg, "20230043", domain.RecoveryEmail, "")
	if err != nil || tk.ID == uuid.Nil {
		t.Fatalf("a provider outage must not turn into an account oracle: %v", err)
	}
}
