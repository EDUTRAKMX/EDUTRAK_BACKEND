package domain

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/edutrak/backend/internal/platform/apperr"
	"github.com/google/uuid"
)

// RecoveryMethod is a channel through which a one-time code reaches the account owner.
type RecoveryMethod string

const (
	RecoveryEmail RecoveryMethod = "EMAIL" // the institutional mailbox
	RecoverySMS   RecoveryMethod = "SMS"   // a previously verified phone
	RecoveryCall  RecoveryMethod = "CALL"  // voice call to the same verified phone
)

func (m RecoveryMethod) Valid() bool {
	return m == RecoveryEmail || m == RecoverySMS || m == RecoveryCall
}

func (m RecoveryMethod) NeedsPhone() bool { return m == RecoverySMS || m == RecoveryCall }

const (
	RecoveryCodeDigits   = 8
	RecoveryCodeTTL      = 10 * time.Minute
	RecoveryResetTTL     = 10 * time.Minute
	RecoveryMaxAttempts  = 5
	PhoneVerifyTTL       = 10 * time.Minute
	PhoneVerifyAttempts  = 5
	MinSecretAnswerChars = 6
)

var (
	ErrInvalidRecovery     = apperr.New(apperr.KindUnauthenticated, "invalid_recovery_code", "the recovery code is invalid or has expired")
	ErrRecoveryAnswer      = apperr.New(apperr.KindUnauthenticated, "invalid_secret_answer", "the secret answer is not valid")
	ErrChannelUnavailable  = apperr.New(apperr.KindUnavailable, "channel_unavailable", "this delivery channel is not available")
	ErrInvalidPhone        = apperr.New(apperr.KindValidation, "invalid_phone", "phone must be in international format, e.g. +5215512345678")
	ErrInvalidQuestion     = apperr.New(apperr.KindValidation, "invalid_secret_question", "unknown secret question")
	ErrWeakSecretAnswer    = apperr.New(apperr.KindValidation, "weak_secret_answer", "the answer must have at least 6 characters")
	ErrPhoneNotVerified    = apperr.New(apperr.KindConflict, "phone_not_verified", "there is no verified phone")
	ErrPhoneCodeInvalid    = apperr.New(apperr.KindValidation, "invalid_phone_code", "the verification code is invalid or has expired")
	ErrSessionNotFound     = apperr.New(apperr.KindNotFound, "session_not_found", "session not found")
	ErrCannotRevokeCurrent = apperr.New(apperr.KindValidation, "cannot_revoke_current", "use sign out to end the current session")
)

var phoneRe = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

// ValidatePhone requires E.164. The caller may strip spaces and dashes first (NormalizePhone).
func ValidatePhone(p string) error {
	if !phoneRe.MatchString(p) {
		return ErrInvalidPhone
	}
	return nil
}

// NormalizePhone removes the separators people type.
func NormalizePhone(p string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '(' || r == ')' || r == '.' {
			return -1
		}
		return r
	}, strings.TrimSpace(p))
}

// PhoneHint keeps only the last two digits for display.
func PhoneHint(p string) string {
	if len(p) < 2 {
		return "••"
	}
	return "•••• " + p[len(p)-2:]
}

// EmailHint masks a mailbox: m***@uttcampus.edu.mx.
func EmailHint(email string) string {
	local, dom, ok := strings.Cut(email, "@")
	if !ok || local == "" {
		return "•••"
	}
	return local[:1] + "***@" + dom
}

// NewNumericCode returns n uniformly random decimal digits.
func NewNumericCode(n int) (string, error) {
	max := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
	v, err := rand.Int(rand.Reader, max)
	if err != nil {
		return "", fmt.Errorf("numeric code: %w", err)
	}
	return fmt.Sprintf("%0*d", n, v), nil
}

// RecoveryRequest is one password-recovery attempt.
type RecoveryRequest struct {
	ID             uuid.UUID
	UserID         uuid.UUID
	Method         RecoveryMethod
	CodeHash       string
	Attempts       int
	CreatedAt      time.Time
	ExpiresAt      time.Time
	VerifiedAt     *time.Time
	ResetTokenHash string
	ResetExpiresAt *time.Time
	ResetAttempts  int
	ConsumedAt     *time.Time
}

// CodeStageOpen: the delivery code may still be tried.
func (r *RecoveryRequest) CodeStageOpen(now time.Time) bool {
	return r.ConsumedAt == nil && r.VerifiedAt == nil && now.Before(r.ExpiresAt) && r.Attempts < RecoveryMaxAttempts
}

// ResetStageOpen: the code was verified and the reset token may still be redeemed.
func (r *RecoveryRequest) ResetStageOpen(now time.Time) bool {
	return r.ConsumedAt == nil && r.VerifiedAt != nil && r.ResetExpiresAt != nil && now.Before(*r.ResetExpiresAt) &&
		r.ResetAttempts < RecoveryMaxAttempts
}

// SecretQuestion is a catalogue entry. The catalogue is fixed in code on purpose: free-text questions
// invite answers that are public or guessable ("name of your pet"), and the catalogue avoids prompts whose
// answer is on social media or in institutional records.
type SecretQuestion struct {
	Code string
	Text string
}

var SecretQuestions = []SecretQuestion{
	{"FIRST_BOOK", "¿Cuál fue el primer libro que recuerdas haber leído completo?"},
	{"CHILD_NICKNAME", "¿Qué apodo, que ya nadie usa, te pusieron en la infancia?"},
	{"FAVORITE_TEACHER_SUBJECT", "¿Qué materia te costó más trabajo y por qué no la olvidas?"},
	{"MEMORABLE_TRIP", "¿Cómo se llama el lugar de un viaje que nunca olvidarás?"},
	{"FIRST_SONG", "¿Cuál es la primera canción que aprendiste a tocar o cantar completa?"},
}

func FindSecretQuestion(code string) (SecretQuestion, bool) {
	for _, q := range SecretQuestions {
		if q.Code == code {
			return q, true
		}
	}
	return SecretQuestion{}, false
}

// NormalizeAnswer makes the answer insensitive to case, accents-free spacing and repeated blanks.
func NormalizeAnswer(a string) string {
	a = strings.ToLower(strings.TrimSpace(a))
	var b strings.Builder
	space := false
	for _, r := range a {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func ValidateSecretAnswer(a string) error {
	if len([]rune(NormalizeAnswer(a))) < MinSecretAnswerChars {
		return ErrWeakSecretAnswer
	}
	return nil
}

// SessionInfo is a login as shown to its owner. ID is the stable family id, not a token or a row id.
type SessionInfo struct {
	ID         uuid.UUID
	StartedAt  time.Time
	LastActive time.Time // when the refresh token was last rotated (or the login itself)
	ExpiresAt  time.Time
	UserAgent  string
	IPAddress  string
	Current    bool
}
