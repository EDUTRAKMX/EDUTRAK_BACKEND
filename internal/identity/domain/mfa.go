package domain

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // HMAC-SHA1 is the algorithm of RFC 6238 that every authenticator app implements.
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/edutrak/backend/internal/platform/apperr"
	"github.com/google/uuid"
)

// TOTP parameters (RFC 6238 defaults, the only ones all authenticator apps honour): HMAC-SHA1, 6 digits,
// 30 s step. Acceptance window: the current step and one step either side (±30 s) to absorb clock skew;
// a code is additionally single-use (see MFA.LastUsedStep).
const (
	TOTPDigits     = 6
	TOTPPeriod     = 30
	TOTPSkewSteps  = 1
	TOTPSecretLen  = 20 // 160 bits, the RFC 4226 recommended length
	MFAIssuer      = "EDUTRAK"
	BackupCodeN    = 10
	MFAMaxAttempts = 5 // wrong codes tolerated per challenge
)

var (
	ErrMFAChallengeInvalid = apperr.New(apperr.KindUnauthenticated, "mfa_challenge_invalid", "the verification challenge is invalid or has expired; sign in again")
	ErrInvalidMFACode      = apperr.New(apperr.KindUnauthenticated, "invalid_mfa_code", "the verification code is not valid")
	ErrMFAAlreadyEnabled   = apperr.New(apperr.KindConflict, "mfa_already_enabled", "multi-factor authentication is already enabled")
	ErrMFANotEnabled       = apperr.New(apperr.KindConflict, "mfa_not_enabled", "multi-factor authentication is not enabled")
	ErrMFANotPending       = apperr.New(apperr.KindConflict, "mfa_enrollment_not_started", "start the authenticator setup first")
	ErrMFARequiredByPolicy = apperr.New(apperr.KindForbidden, "mfa_required_by_policy", "your role requires multi-factor authentication; it cannot be disabled")
	ErrMFASetupRequired    = apperr.New(apperr.KindForbidden, "mfa_setup_required", "you must set up multi-factor authentication before continuing")
)

// MFA is the stored TOTP state of a user.
type MFA struct {
	UserID       uuid.UUID
	SecretEnc    []byte // AES-GCM ciphertext; never leaves the application layer in clear except at enrolment
	ConfirmedAt  *time.Time
	LastUsedStep int64
}

func (m *MFA) Enabled() bool { return m != nil && m.ConfirmedAt != nil }

// MFAChallenge links the password step to the code step of one login.
type MFAChallenge struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	TokenHash  string
	Attempts   int
	CreatedAt  time.Time
	ExpiresAt  time.Time
	ConsumedAt *time.Time
}

func (c *MFAChallenge) Usable(now time.Time) bool {
	return c.ConsumedAt == nil && now.Before(c.ExpiresAt) && c.Attempts < MFAMaxAttempts
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a fresh random shared secret.
func NewTOTPSecret() ([]byte, error) {
	s := make([]byte, TOTPSecretLen)
	if _, err := rand.Read(s); err != nil {
		return nil, fmt.Errorf("totp secret: %w", err)
	}
	return s, nil
}

// EncodeSecret is the Base32 form shown to the user for manual entry.
func EncodeSecret(secret []byte) string { return b32.EncodeToString(secret) }

// TOTPStep is the time step that contains t.
func TOTPStep(t time.Time) int64 { return t.Unix() / TOTPPeriod }

// TOTPCode computes the code of a step (RFC 4226 dynamic truncation over HMAC-SHA1).
func TOTPCode(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, secret) //nolint:gosec // see import comment
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := (uint32(sum[off])&0x7f)<<24 | uint32(sum[off+1])<<16 | uint32(sum[off+2])<<8 | uint32(sum[off+3])
	return fmt.Sprintf("%0*d", TOTPDigits, bin%1_000_000)
}

// MatchTOTP returns the step whose code equals the input, searching the acceptance window, and whether one
// matched. Every candidate is compared in constant time. The caller must still reject steps <= LastUsedStep.
func MatchTOTP(secret []byte, code string, now time.Time) (int64, bool) {
	code = strings.TrimSpace(code)
	if len(code) != TOTPDigits {
		return 0, false
	}
	cur := TOTPStep(now)
	var matched int64
	found := false
	for d := int64(-TOTPSkewSteps); d <= TOTPSkewSteps; d++ {
		if subtle.ConstantTimeCompare([]byte(TOTPCode(secret, cur+d)), []byte(code)) == 1 && (!found || cur+d > matched) {
			matched, found = cur+d, true
		}
	}
	return matched, found
}

// IsTOTPShape reports whether s looks like an authenticator code (six digits).
func IsTOTPShape(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) != TOTPDigits {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// OTPAuthURI is the otpauth:// URI that authenticator apps import (usually through a QR code).
func OTPAuthURI(account string, secret []byte) string {
	label := url.PathEscape(MFAIssuer + ":" + account)
	q := url.Values{}
	q.Set("secret", EncodeSecret(secret))
	q.Set("issuer", MFAIssuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(TOTPDigits))
	q.Set("period", fmt.Sprint(TOTPPeriod))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// NewBackupCodes returns n codes of 80 random bits, formatted xxxx-xxxx-xxxx-xxxx (Base32, no ambiguity
// with the 6-digit TOTP shape).
func NewBackupCodes(n int) ([]string, error) {
	out := make([]string, n)
	for i := range out {
		raw := make([]byte, 10)
		if _, err := rand.Read(raw); err != nil {
			return nil, fmt.Errorf("backup code: %w", err)
		}
		s := strings.ToLower(b32.EncodeToString(raw)) // 16 chars
		out[i] = s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
	}
	return out, nil
}

// NormalizeBackupCode lower-cases and strips separators so users can type the code in any layout.
func NormalizeBackupCode(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.NewReplacer("-", "", " ", "").Replace(s)
	return s
}

// HashBackupCode hashes a normalized backup code. SHA-256 is adequate because the input is 80 random bits.
func HashBackupCode(normalized string) string {
	sum := sha256.Sum256([]byte("edutrak-backup-code:" + normalized))
	return hex.EncodeToString(sum[:])
}

// IsBackupCodeShape reports whether the normalized text could be a backup code.
func IsBackupCodeShape(normalized string) bool {
	if len(normalized) != 16 {
		return false
	}
	for _, r := range normalized {
		if !((r >= 'a' && r <= 'z') || (r >= '2' && r <= '7')) {
			return false
		}
	}
	return true
}
