package application

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/edutrak/backend/internal/identity/ports"
	"github.com/google/uuid"
)

var recoveryEmailRe = regexp.MustCompile(`^([0-9]{8})@` + regexp.QuoteMeta(domain.InstitutionalEmailDomain) + `$`)

func (s *Service) recoveryConfigured() bool {
	return s.Recovery != nil && s.Box != nil && s.RecoveryLimiter != nil && len(s.Senders) > 0
}

// RecoveryMethods lists the delivery channels this deployment has configured. It depends on configuration
// only, never on an account, so it reveals nothing about anyone.
func (s *Service) RecoveryMethods() []domain.RecoveryMethod {
	if !s.recoveryConfigured() {
		return []domain.RecoveryMethod{}
	}
	out := []domain.RecoveryMethod{}
	for _, m := range []domain.RecoveryMethod{domain.RecoveryEmail, domain.RecoverySMS, domain.RecoveryCall} {
		if s.Senders[m] != nil {
			out = append(out, m)
		}
	}
	return out
}

func (s *Service) async(fn func()) {
	if s.Async != nil {
		s.Async(fn)
		return
	}
	go fn()
}

func (s *Service) logDeliveryFailure(method domain.RecoveryMethod, id uuid.UUID, err error) {
	if s.Logger != nil {
		s.Logger.Error("recovery code delivery failed", "method", string(method), "request_id", id.String(), "error", err.Error())
	}
}

// RecoveryTicket is the generic answer to a recovery request: identical for known and unknown accounts.
type RecoveryTicket struct {
	ID        uuid.UUID
	ExpiresAt time.Time
}

func recoveryNumber(identifier string) (string, bool) {
	id := strings.ToLower(strings.TrimSpace(identifier))
	if domain.ValidateInstitutionalNumber(id) == nil {
		return id, true
	}
	if m := recoveryEmailRe.FindStringSubmatch(id); m != nil {
		return m[1], true
	}
	return "", false
}

// RequestRecovery starts a recovery by matricula or institutional e-mail. The answer never depends on
// whether the account exists or has the method: the code is delivered (or silently not) in the background.
// Throttling is keyed on the IP and on the (normalized) account regardless of existence, so the 429 is
// not an oracle either.
func (s *Service) RequestRecovery(ctx context.Context, identifier string, method domain.RecoveryMethod, ip string) (*RecoveryTicket, error) {
	if !s.recoveryConfigured() {
		return nil, domain.ErrChannelUnavailable
	}
	if !method.Valid() || s.Senders[method] == nil {
		return nil, domain.ErrChannelUnavailable
	}
	number, valid := recoveryNumber(identifier)
	if !valid {
		number = "invalid"
	}
	keys := []string{"ip:rec:" + ip, "rec:" + number}
	for _, k := range keys {
		if ok, wait := s.RecoveryLimiter.Allow(k); !ok {
			return nil, domain.NewTooManyAttempts(wait)
		}
	}
	for _, k := range keys { // every request counts, successful or not
		s.RecoveryLimiter.Fail(k)
	}
	now := s.Clock.Now()
	ticket := &RecoveryTicket{ID: s.NewID(), ExpiresAt: now.Add(domain.RecoveryCodeTTL)}
	if !valid {
		return ticket, nil
	}
	user, err := s.Users.FindByInstitutionalNumber(ctx, number)
	if errors.Is(err, domain.ErrUserNotFound) || (err == nil && !user.IsActive) {
		return ticket, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find user: %w", err)
	}
	destination, ok, err := s.recoveryDestination(ctx, user, method)
	if err != nil {
		return nil, err
	}
	if !ok {
		return ticket, nil
	}
	code, err := domain.NewNumericCode(domain.RecoveryCodeDigits)
	if err != nil {
		return nil, err
	}
	req := &domain.RecoveryRequest{
		ID: ticket.ID, UserID: user.ID, Method: method, CreatedAt: now, ExpiresAt: ticket.ExpiresAt,
		CodeHash: s.Box.MAC("recovery-code", ticket.ID.String()+":"+code),
	}
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.Recovery.Create(ctx, req, now); err != nil {
			return fmt.Errorf("create recovery: %w", err)
		}
		return s.record(ctx, nil, "identity.recovery_requested", user.ID, map[string]any{"method": string(method)})
	})
	if err != nil {
		return nil, err
	}
	sender := s.Senders[method]
	s.async(func() {
		dctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := sender.SendCode(dctx, destination, code, ports.PurposePasswordRecovery); err != nil {
			s.logDeliveryFailure(method, req.ID, err)
		}
	})
	return ticket, nil
}

// recoveryDestination resolves where a code for this user and method goes. SMS and voice only ever use a
// phone the owner verified earlier from an authenticated session; nothing here accepts a number from the
// anonymous request.
func (s *Service) recoveryDestination(ctx context.Context, user *domain.User, method domain.RecoveryMethod) (string, bool, error) {
	if method == domain.RecoveryEmail {
		return user.Email, true, nil
	}
	if s.Phones == nil {
		return "", false, nil
	}
	rec, err := s.Phones.Get(ctx, user.ID)
	if err != nil {
		return "", false, fmt.Errorf("load phone: %w", err)
	}
	if rec == nil || !rec.Verified {
		return "", false, nil
	}
	phone, err := s.Box.Open(rec.PhoneEnc)
	if err != nil {
		return "", false, fmt.Errorf("open phone: %w", err)
	}
	return string(phone), true, nil
}

// RecoveryVerified is returned once the delivery code is accepted.
type RecoveryVerified struct {
	ResetToken string
	ExpiresAt  time.Time
	// Question is set when the account has a secret question: the answer is then required to reset.
	Question *domain.SecretQuestion
}

// VerifyRecoveryCode checks the delivery code. Each request tolerates RecoveryMaxAttempts wrong codes; the
// code is single use. Unknown, expired, consumed and wrong all answer the same error.
func (s *Service) VerifyRecoveryCode(ctx context.Context, id uuid.UUID, code, ip string) (*RecoveryVerified, error) {
	if !s.recoveryConfigured() {
		return nil, domain.ErrInvalidRecovery
	}
	ipKey := "ip:recv:" + ip
	if ok, wait := s.RecoveryLimiter.Allow(ipKey); !ok {
		return nil, domain.NewTooManyAttempts(wait)
	}
	now := s.Clock.Now()
	req, err := s.Recovery.FindByID(ctx, id)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidRecovery) {
			s.RecoveryLimiter.Fail(ipKey)
			return nil, err
		}
		return nil, fmt.Errorf("find recovery: %w", err)
	}
	if !req.CodeStageOpen(now) {
		s.RecoveryLimiter.Fail(ipKey)
		return nil, domain.ErrInvalidRecovery
	}
	n, err := s.Recovery.RegisterAttempt(ctx, req.ID)
	if err != nil {
		return nil, fmt.Errorf("register attempt: %w", err)
	}
	code = strings.TrimSpace(code)
	if n > domain.RecoveryMaxAttempts || !constantEqual(req.CodeHash, s.Box.MAC("recovery-code", req.ID.String()+":"+code)) {
		s.RecoveryLimiter.Fail(ipKey)
		return nil, domain.ErrInvalidRecovery
	}
	token, tokenHash, err := s.Tokens.NewRefreshToken()
	if err != nil {
		return nil, fmt.Errorf("reset token: %w", err)
	}
	exp := now.Add(domain.RecoveryResetTTL)
	won, err := s.Recovery.MarkVerified(ctx, req.ID, tokenHash, exp, now)
	if err != nil {
		return nil, fmt.Errorf("mark verified: %w", err)
	}
	if !won {
		return nil, domain.ErrInvalidRecovery
	}
	out := &RecoveryVerified{ResetToken: token, ExpiresAt: exp}
	if s.Questions != nil {
		if code, _, found, err := s.Questions.Get(ctx, req.UserID); err != nil {
			return nil, fmt.Errorf("load question: %w", err)
		} else if found {
			if q, ok := domain.FindSecretQuestion(code); ok {
				out.Question = &q
			}
		}
	}
	return out, nil
}

// ResetPasswordWithRecovery sets the new password. It needs the reset token and, when the account has a
// secret question, its answer (a complement, never a substitute for the delivered code). MFA is untouched,
// so the next login still asks for the second factor. Every session is revoked.
func (s *Service) ResetPasswordWithRecovery(ctx context.Context, resetToken, newPassword, answer, ip string) error {
	if !s.recoveryConfigured() || resetToken == "" {
		return domain.ErrInvalidRecovery
	}
	ipKey := "ip:recv:" + ip
	if ok, wait := s.RecoveryLimiter.Allow(ipKey); !ok {
		return domain.NewTooManyAttempts(wait)
	}
	now := s.Clock.Now()
	req, err := s.Recovery.FindByResetTokenHash(ctx, s.Tokens.HashRefreshToken(resetToken))
	if err != nil {
		if errors.Is(err, domain.ErrInvalidRecovery) {
			s.RecoveryLimiter.Fail(ipKey)
			return err
		}
		return fmt.Errorf("find recovery: %w", err)
	}
	if !req.ResetStageOpen(now) {
		s.RecoveryLimiter.Fail(ipKey)
		return domain.ErrInvalidRecovery
	}
	user, err := s.Users.FindByID(ctx, req.UserID)
	if err != nil || !user.IsActive {
		if err != nil && !errors.Is(err, domain.ErrUserNotFound) {
			return fmt.Errorf("find user: %w", err)
		}
		return domain.ErrInvalidRecovery
	}
	if s.Questions != nil {
		_, answerHash, found, err := s.Questions.Get(ctx, user.ID)
		if err != nil {
			return fmt.Errorf("load question: %w", err)
		}
		if found {
			n, err := s.Recovery.RegisterResetAttempt(ctx, req.ID)
			if err != nil {
				return fmt.Errorf("register attempt: %w", err)
			}
			if n > domain.RecoveryMaxAttempts {
				return domain.ErrInvalidRecovery
			}
			ok, err := s.Hasher.Verify(domain.NormalizeAnswer(answer), answerHash)
			if err != nil {
				return fmt.Errorf("verify answer: %w", err)
			}
			if !ok {
				s.RecoveryLimiter.Fail(ipKey)
				return domain.ErrRecoveryAnswer
			}
		}
	}
	if err := domain.ValidatePassword(newPassword); err != nil {
		return err
	}
	hash, err := s.Hasher.Hash(newPassword)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.Users.FindByIDForUpdate(ctx, user.ID); err != nil {
			return fmt.Errorf("lock user: %w", err)
		}
		won, err := s.Recovery.Consume(ctx, req.ID, now)
		if err != nil {
			return fmt.Errorf("consume recovery: %w", err)
		}
		if !won {
			return domain.ErrInvalidRecovery
		}
		if err := s.Users.UpdatePassword(ctx, user.ID, hash, false); err != nil {
			return fmt.Errorf("update password: %w", err)
		}
		if err := s.Sessions.RevokeAllForUser(ctx, user.ID, now, domain.RevokePasswordRecover); err != nil {
			return fmt.Errorf("revoke sessions: %w", err)
		}
		if err := s.Recovery.ConsumeAllForUser(ctx, user.ID, now); err != nil {
			return fmt.Errorf("consume recoveries: %w", err)
		}
		return s.record(ctx, nil, "identity.password_recovered", user.ID, map[string]any{"method": string(req.Method)})
	})
}

// --- recovery phone (verified from an authenticated session) -----------------------------------------

// StartPhoneVerification sends a code by SMS to a new number; the number only becomes usable for recovery
// after ConfirmPhone. It needs the password and the SMS channel to be configured.
func (s *Service) StartPhoneVerification(ctx context.Context, p domain.Principal, password, phone string) error {
	sender := s.Senders[domain.RecoverySMS]
	if s.Phones == nil || s.Box == nil || sender == nil {
		return domain.ErrChannelUnavailable
	}
	phone = domain.NormalizePhone(phone)
	if err := domain.ValidatePhone(phone); err != nil {
		return err
	}
	key := "phone:" + p.UserID.String()
	if ok, wait := s.Limiter.Allow(key); !ok {
		return domain.NewTooManyAttempts(wait)
	}
	if _, err := s.reauth(ctx, p.UserID, password); err != nil {
		return err
	}
	s.Limiter.Fail(key) // every send counts against the quota
	code, err := domain.NewNumericCode(domain.RecoveryCodeDigits)
	if err != nil {
		return err
	}
	enc, err := s.Box.Seal([]byte(phone))
	if err != nil {
		return fmt.Errorf("seal phone: %w", err)
	}
	now := s.Clock.Now()
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.Phones.SavePending(ctx, p.UserID, enc, domain.PhoneHint(phone),
			s.Box.MAC("phone-code", p.UserID.String()+":"+code), now.Add(domain.PhoneVerifyTTL)); err != nil {
			return fmt.Errorf("save pending phone: %w", err)
		}
		return s.record(ctx, &p.UserID, "identity.phone_verification_sent", p.UserID, nil)
	})
	if err != nil {
		return err
	}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := sender.SendCode(dctx, phone, code, ports.PurposePhoneVerify); err != nil {
		if s.Logger != nil {
			s.Logger.Error("phone verification delivery failed", "error", err.Error())
		}
		return domain.ErrChannelUnavailable
	}
	return nil
}

// ConfirmPhone activates the pending number when the SMS code is right.
func (s *Service) ConfirmPhone(ctx context.Context, p domain.Principal, code string) error {
	if s.Phones == nil || s.Box == nil {
		return domain.ErrChannelUnavailable
	}
	now := s.Clock.Now()
	rec, err := s.Phones.Get(ctx, p.UserID)
	if err != nil {
		return fmt.Errorf("load phone: %w", err)
	}
	if rec == nil || rec.PendingEnc == nil || now.After(rec.VerifyExpiresAt) || rec.VerifyAttempts >= domain.PhoneVerifyAttempts {
		return domain.ErrPhoneCodeInvalid
	}
	n, err := s.Phones.RegisterAttempt(ctx, p.UserID)
	if err != nil {
		return fmt.Errorf("register attempt: %w", err)
	}
	if n > domain.PhoneVerifyAttempts || !constantEqual(rec.VerifyCodeHash, s.Box.MAC("phone-code", p.UserID.String()+":"+strings.TrimSpace(code))) {
		return domain.ErrPhoneCodeInvalid
	}
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		ok, err := s.Phones.Promote(ctx, p.UserID, now)
		if err != nil {
			return fmt.Errorf("promote phone: %w", err)
		}
		if !ok {
			return domain.ErrPhoneCodeInvalid
		}
		return s.record(ctx, &p.UserID, "identity.phone_verified", p.UserID, nil)
	})
}

// RemovePhone deletes the recovery phone (password required).
func (s *Service) RemovePhone(ctx context.Context, p domain.Principal, password string) error {
	if s.Phones == nil {
		return domain.ErrChannelUnavailable
	}
	if _, err := s.reauth(ctx, p.UserID, password); err != nil {
		return err
	}
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.Phones.Delete(ctx, p.UserID); err != nil {
			return fmt.Errorf("delete phone: %w", err)
		}
		return s.record(ctx, &p.UserID, "identity.phone_removed", p.UserID, nil)
	})
}

// --- secret question (complementary factor) ----------------------------------------------------------

// SetSecretQuestion stores a hashed answer to one of the catalogue questions (password required).
func (s *Service) SetSecretQuestion(ctx context.Context, p domain.Principal, password, questionCode, answer string) error {
	if s.Questions == nil {
		return domain.ErrChannelUnavailable
	}
	if _, ok := domain.FindSecretQuestion(questionCode); !ok {
		return domain.ErrInvalidQuestion
	}
	if err := domain.ValidateSecretAnswer(answer); err != nil {
		return err
	}
	if _, err := s.reauth(ctx, p.UserID, password); err != nil {
		return err
	}
	hash, err := s.Hasher.Hash(domain.NormalizeAnswer(answer))
	if err != nil {
		return fmt.Errorf("hash answer: %w", err)
	}
	now := s.Clock.Now()
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.Questions.Upsert(ctx, p.UserID, questionCode, hash, now); err != nil {
			return fmt.Errorf("save question: %w", err)
		}
		return s.record(ctx, &p.UserID, "identity.secret_question_set", p.UserID, nil)
	})
}

// RemoveSecretQuestion deletes the question (password required).
func (s *Service) RemoveSecretQuestion(ctx context.Context, p domain.Principal, password string) error {
	if s.Questions == nil {
		return domain.ErrChannelUnavailable
	}
	if _, err := s.reauth(ctx, p.UserID, password); err != nil {
		return err
	}
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.Questions.Delete(ctx, p.UserID); err != nil {
			return fmt.Errorf("delete question: %w", err)
		}
		return s.record(ctx, &p.UserID, "identity.secret_question_removed", p.UserID, nil)
	})
}

// SecuritySummary is the owner's view of their own security settings. It carries no secret.
type SecuritySummary struct {
	MFAEnabled           bool
	MFAEnrollmentPending bool
	MFARequiredByPolicy  bool
	BackupCodesRemaining int
	PhoneHint            string // empty when no verified phone
	PhonePending         bool
	SecretQuestionCode   string // empty when none
	RecoveryMethods      []domain.RecoveryMethod
	MFAAvailable         bool
	AvailableQuestions   []domain.SecretQuestion
}

func (s *Service) SecuritySummary(ctx context.Context, p domain.Principal) (*SecuritySummary, error) {
	out := &SecuritySummary{
		MFARequiredByPolicy: s.policyRequiresMFA(p.Roles), MFAAvailable: s.mfaConfigured(),
		RecoveryMethods: s.RecoveryMethods(), AvailableQuestions: domain.SecretQuestions,
	}
	if s.mfaConfigured() {
		m, err := s.MFA.Get(ctx, p.UserID)
		if err != nil {
			return nil, fmt.Errorf("load mfa: %w", err)
		}
		out.MFAEnabled = m.Enabled()
		out.MFAEnrollmentPending = m != nil && !m.Enabled()
		if out.MFAEnabled {
			if out.BackupCodesRemaining, err = s.MFA.CountBackupCodes(ctx, p.UserID); err != nil {
				return nil, fmt.Errorf("count backup codes: %w", err)
			}
		}
	}
	if s.Phones != nil {
		rec, err := s.Phones.Get(ctx, p.UserID)
		if err != nil {
			return nil, fmt.Errorf("load phone: %w", err)
		}
		if rec != nil {
			if rec.Verified {
				out.PhoneHint = rec.Hint
			}
			out.PhonePending = rec.PendingEnc != nil
		}
	}
	if s.Questions != nil {
		code, _, found, err := s.Questions.Get(ctx, p.UserID)
		if err != nil {
			return nil, fmt.Errorf("load question: %w", err)
		}
		if found {
			out.SecretQuestionCode = code
		}
	}
	return out, nil
}
