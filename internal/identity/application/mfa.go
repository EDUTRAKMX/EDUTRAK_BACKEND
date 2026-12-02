package application

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/google/uuid"
)

const defaultMFAChallengeTTL = 5 * time.Minute

func (s *Service) mfaConfigured() bool { return s.MFA != nil && s.Box != nil }

func (s *Service) policyRequiresMFA(roles []domain.Role) bool {
	for _, r := range roles {
		for _, req := range s.MFARequiredRoles {
			if r == req {
				return true
			}
		}
	}
	return false
}

// MFAChallengeResult is what the client needs for the second step of a login.
type MFAChallengeResult struct {
	Token     string // opaque, single use, only its hash is stored
	ExpiresAt time.Time
}

func (s *Service) beginMFAChallenge(ctx context.Context, user *domain.User, now time.Time) (*AuthResult, error) {
	token, hash, err := s.Tokens.NewRefreshToken() // any 256-bit random token with a stored hash
	if err != nil {
		return nil, fmt.Errorf("challenge token: %w", err)
	}
	ttl := s.MFAChallengeTTL
	if ttl <= 0 {
		ttl = defaultMFAChallengeTTL
	}
	ch := &domain.MFAChallenge{ID: s.NewID(), UserID: user.ID, TokenHash: hash, CreatedAt: now, ExpiresAt: now.Add(ttl)}
	if err := s.MFA.CreateChallenge(ctx, ch); err != nil {
		return nil, fmt.Errorf("create challenge: %w", err)
	}
	return &AuthResult{User: user, MFAChallenge: &MFAChallengeResult{Token: token, ExpiresAt: ch.ExpiresAt}}, nil
}

type MFALoginInput struct {
	ChallengeToken string
	Code           string // 6-digit TOTP code or a backup code
	UserAgent      string
	IPAddress      string
}

// CompleteMFALogin finishes a login that stopped at the challenge. The challenge is single use, expires
// quickly, tolerates MFAMaxAttempts wrong codes, and failures also count against a per-account limiter, so
// repeating the password step cannot buy more guesses. Nothing is issued before the code is verified.
func (s *Service) CompleteMFALogin(ctx context.Context, in MFALoginInput) (*AuthResult, error) {
	if !s.mfaConfigured() || in.ChallengeToken == "" {
		return nil, domain.ErrMFAChallengeInvalid
	}
	now := s.Clock.Now()
	ch, err := s.MFA.FindChallengeByHash(ctx, s.Tokens.HashRefreshToken(in.ChallengeToken))
	if err != nil {
		if errors.Is(err, domain.ErrMFAChallengeInvalid) {
			return nil, err
		}
		return nil, fmt.Errorf("find challenge: %w", err)
	}
	if !ch.Usable(now) {
		return nil, domain.ErrMFAChallengeInvalid
	}
	key := "mfa:" + ch.UserID.String()
	if ok, wait := s.Limiter.Allow(key); !ok {
		return nil, domain.NewTooManyAttempts(wait)
	}
	user, err := s.Users.FindByID(ctx, ch.UserID)
	if err != nil || !user.IsActive {
		if err != nil && !errors.Is(err, domain.ErrUserNotFound) {
			return nil, fmt.Errorf("find user: %w", err)
		}
		return nil, domain.ErrMFAChallengeInvalid
	}
	m, err := s.MFA.Get(ctx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("load mfa: %w", err)
	}
	if !m.Enabled() {
		return nil, domain.ErrMFAChallengeInvalid
	}
	attempts, err := s.MFA.RegisterAttempt(ctx, ch.ID)
	if err != nil {
		if errors.Is(err, domain.ErrMFAChallengeInvalid) {
			return nil, err
		}
		return nil, fmt.Errorf("register attempt: %w", err)
	}
	if attempts > domain.MFAMaxAttempts {
		return nil, domain.ErrMFAChallengeInvalid
	}

	var res *AuthResult
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		usedBackup, ok, err := s.verifySecondFactor(ctx, user.ID, m, in.Code, now)
		if err != nil {
			return err
		}
		if !ok {
			return domain.ErrInvalidMFACode
		}
		consumed, err := s.MFA.ConsumeChallenge(ctx, ch.ID, now)
		if err != nil {
			return fmt.Errorf("consume challenge: %w", err)
		}
		if !consumed { // a concurrent request used it first
			return domain.ErrMFAChallengeInvalid
		}
		if usedBackup {
			left, err := s.MFA.CountBackupCodes(ctx, user.ID)
			if err != nil {
				return fmt.Errorf("count backup codes: %w", err)
			}
			if err := s.record(ctx, &user.ID, "identity.mfa_backup_code_used", user.ID, map[string]any{"remaining": left}); err != nil {
				return err
			}
		}
		res, err = s.startSession(ctx, user, in.UserAgent, in.IPAddress, now, now.Add(s.SessionAbsoluteTTL), uuid.Nil)
		return err
	})
	switch {
	case errors.Is(err, domain.ErrInvalidMFACode):
		s.Limiter.Fail(key)
		return nil, err
	case err != nil:
		return nil, err
	}
	s.Limiter.Reset(key)
	return res, nil
}

// verifySecondFactor checks a TOTP code or a backup code and burns it atomically. Callers run it inside a
// transaction when the burn must be undone on a later failure.
func (s *Service) verifySecondFactor(ctx context.Context, userID uuid.UUID, m *domain.MFA, code string, now time.Time) (usedBackup, ok bool, err error) {
	if domain.IsTOTPShape(code) {
		secret, err := s.Box.Open(m.SecretEnc)
		if err != nil {
			return false, false, fmt.Errorf("open secret: %w", err)
		}
		step, matched := domain.MatchTOTP(secret, code, now)
		if !matched || step <= m.LastUsedStep {
			return false, false, nil
		}
		adv, err := s.MFA.AdvanceStep(ctx, userID, step)
		return false, adv, err
	}
	if nb := domain.NormalizeBackupCode(code); domain.IsBackupCodeShape(nb) {
		used, err := s.MFA.ConsumeBackupCode(ctx, userID, domain.HashBackupCode(nb), now)
		return used, used, err
	}
	return false, false, nil
}

// reauth proves the caller still knows the password (sensitive operations on an already open session).
func (s *Service) reauth(ctx context.Context, userID uuid.UUID, password string) (*domain.User, error) {
	key := "reauth:" + userID.String()
	if ok, wait := s.Limiter.Allow(key); !ok {
		return nil, domain.NewTooManyAttempts(wait)
	}
	user, err := s.Users.FindByID(ctx, userID)
	if errors.Is(err, domain.ErrUserNotFound) {
		return nil, domain.ErrUnauthenticated
	}
	if err != nil {
		return nil, fmt.Errorf("find user: %w", err)
	}
	ok, err := s.Hasher.Verify(password, user.PasswordHash)
	if err != nil {
		return nil, fmt.Errorf("verify password: %w", err)
	}
	if !ok {
		s.Limiter.Fail(key)
		return nil, domain.ErrWrongCurrentPass
	}
	s.Limiter.Reset(key)
	return user, nil
}

// MFAEnrollment is shown once to the authenticated owner so they can add the account to an authenticator.
type MFAEnrollment struct {
	Secret     string // Base32, for manual entry
	OTPAuthURI string // otpauth:// URI to render as a QR code
}

// BeginMFAEnrollment starts (or restarts, while unconfirmed) the authenticator setup. It needs a live
// session AND the password, and it never replaces an enabled authenticator: that needs DisableMFA first.
func (s *Service) BeginMFAEnrollment(ctx context.Context, p domain.Principal, password string) (*MFAEnrollment, error) {
	if !s.mfaConfigured() {
		return nil, domain.ErrChannelUnavailable
	}
	user, err := s.reauth(ctx, p.UserID, password)
	if err != nil {
		return nil, err
	}
	existing, err := s.MFA.Get(ctx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("load mfa: %w", err)
	}
	if existing.Enabled() {
		return nil, domain.ErrMFAAlreadyEnabled
	}
	secret, err := domain.NewTOTPSecret()
	if err != nil {
		return nil, err
	}
	enc, err := s.Box.Seal(secret)
	if err != nil {
		return nil, fmt.Errorf("seal secret: %w", err)
	}
	now := s.Clock.Now()
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.MFA.SavePending(ctx, user.ID, enc, now); err != nil {
			return err
		}
		return s.record(ctx, &user.ID, "identity.mfa_enrollment_started", user.ID, nil)
	})
	if err != nil {
		return nil, err
	}
	return &MFAEnrollment{Secret: domain.EncodeSecret(secret), OTPAuthURI: domain.OTPAuthURI(user.Email, secret)}, nil
}

// ConfirmMFAEnrollment activates MFA after the user proves the authenticator works, returns the backup
// codes (the only time they exist in clear) and closes the user's other sessions, which were opened
// without the second factor.
func (s *Service) ConfirmMFAEnrollment(ctx context.Context, p domain.Principal, code string) ([]string, error) {
	if !s.mfaConfigured() {
		return nil, domain.ErrChannelUnavailable
	}
	key := "mfa:" + p.UserID.String()
	if ok, wait := s.Limiter.Allow(key); !ok {
		return nil, domain.NewTooManyAttempts(wait)
	}
	m, err := s.MFA.Get(ctx, p.UserID)
	if err != nil {
		return nil, fmt.Errorf("load mfa: %w", err)
	}
	if m == nil || m.Enabled() {
		return nil, domain.ErrMFANotPending
	}
	secret, err := s.Box.Open(m.SecretEnc)
	if err != nil {
		return nil, fmt.Errorf("open secret: %w", err)
	}
	now := s.Clock.Now()
	step, ok := domain.MatchTOTP(secret, code, now)
	if !ok {
		s.Limiter.Fail(key)
		return nil, domain.ErrInvalidMFACode
	}
	codes, err := domain.NewBackupCodes(domain.BackupCodeN)
	if err != nil {
		return nil, err
	}
	hashes := make([]string, len(codes))
	for i, c := range codes {
		hashes[i] = domain.HashBackupCode(domain.NormalizeBackupCode(c))
	}
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.Users.FindByIDForUpdate(ctx, p.UserID); err != nil {
			return fmt.Errorf("lock user: %w", err)
		}
		if err := s.MFA.Confirm(ctx, p.UserID, step, now); err != nil {
			return err
		}
		if err := s.MFA.ReplaceBackupCodes(ctx, p.UserID, hashes, now); err != nil {
			return fmt.Errorf("store backup codes: %w", err)
		}
		if err := s.Sessions.RevokeOthersForUser(ctx, p.UserID, p.SessionID, now, domain.RevokeMFAChanged); err != nil {
			return fmt.Errorf("revoke other sessions: %w", err)
		}
		return s.record(ctx, &p.UserID, "identity.mfa_enabled", p.UserID, nil)
	})
	if err != nil {
		return nil, err
	}
	s.Limiter.Reset(key)
	return codes, nil
}

// requireSecondFactor demands the password and a valid current code (TOTP or backup) for destructive MFA
// operations, so a stolen session alone cannot weaken the account.
func (s *Service) requireSecondFactor(ctx context.Context, p domain.Principal, password, code string) (*domain.MFA, time.Time, error) {
	if !s.mfaConfigured() {
		return nil, time.Time{}, domain.ErrChannelUnavailable
	}
	if _, err := s.reauth(ctx, p.UserID, password); err != nil {
		return nil, time.Time{}, err
	}
	m, err := s.MFA.Get(ctx, p.UserID)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("load mfa: %w", err)
	}
	if !m.Enabled() {
		return nil, time.Time{}, domain.ErrMFANotEnabled
	}
	key := "mfa:" + p.UserID.String()
	if ok, wait := s.Limiter.Allow(key); !ok {
		return nil, time.Time{}, domain.NewTooManyAttempts(wait)
	}
	now := s.Clock.Now()
	_, ok, err := s.verifySecondFactor(ctx, p.UserID, m, code, now)
	if err != nil {
		return nil, time.Time{}, err
	}
	if !ok {
		s.Limiter.Fail(key)
		return nil, time.Time{}, domain.ErrInvalidMFACode
	}
	s.Limiter.Reset(key)
	return m, now, nil
}

// DisableMFA removes the authenticator. It needs the password and a valid code, is refused when policy
// requires MFA for the caller's roles, and closes the other sessions.
func (s *Service) DisableMFA(ctx context.Context, p domain.Principal, password, code string) error {
	if s.policyRequiresMFA(p.Roles) {
		return domain.ErrMFARequiredByPolicy
	}
	_, now, err := s.requireSecondFactor(ctx, p, password, code)
	if err != nil {
		return err
	}
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.Users.FindByIDForUpdate(ctx, p.UserID); err != nil {
			return fmt.Errorf("lock user: %w", err)
		}
		if err := s.MFA.Delete(ctx, p.UserID); err != nil {
			return fmt.Errorf("delete mfa: %w", err)
		}
		if err := s.Sessions.RevokeOthersForUser(ctx, p.UserID, p.SessionID, now, domain.RevokeMFAChanged); err != nil {
			return fmt.Errorf("revoke other sessions: %w", err)
		}
		return s.record(ctx, &p.UserID, "identity.mfa_disabled", p.UserID, nil)
	})
}

// RegenerateBackupCodes replaces every backup code (old ones stop working).
func (s *Service) RegenerateBackupCodes(ctx context.Context, p domain.Principal, password, code string) ([]string, error) {
	_, now, err := s.requireSecondFactor(ctx, p, password, code)
	if err != nil {
		return nil, err
	}
	codes, err := domain.NewBackupCodes(domain.BackupCodeN)
	if err != nil {
		return nil, err
	}
	hashes := make([]string, len(codes))
	for i, c := range codes {
		hashes[i] = domain.HashBackupCode(domain.NormalizeBackupCode(c))
	}
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.MFA.ReplaceBackupCodes(ctx, p.UserID, hashes, now); err != nil {
			return fmt.Errorf("store backup codes: %w", err)
		}
		return s.record(ctx, &p.UserID, "identity.mfa_backup_codes_regenerated", p.UserID, nil)
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// ResetUserMFA is the recovery path for a lost authenticator with no backup codes: an ADMIN, after
// verifying the person out of band, removes the user's MFA and every session. The user then signs in with
// the password and enrols again (immediately, when policy requires it).
func (s *Service) ResetUserMFA(ctx context.Context, p domain.Principal, targetID uuid.UUID) error {
	if err := p.RequireAnyRole(domain.RoleAdmin); err != nil {
		return err
	}
	if !s.mfaConfigured() {
		return domain.ErrChannelUnavailable
	}
	now := s.Clock.Now()
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.Users.FindByIDForUpdate(ctx, targetID); err != nil {
			return err
		}
		if err := s.MFA.Delete(ctx, targetID); err != nil {
			return fmt.Errorf("delete mfa: %w", err)
		}
		if err := s.Sessions.RevokeAllForUser(ctx, targetID, now, domain.RevokeMFAReset); err != nil {
			return fmt.Errorf("revoke sessions: %w", err)
		}
		return s.record(ctx, &p.UserID, "identity.mfa_reset", targetID, nil)
	})
}

// constantEqual compares two equal-purpose hex digests without leaking where they differ.
func constantEqual(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
