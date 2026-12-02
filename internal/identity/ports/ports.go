// Package ports declares what the identity application layer needs from the outside world.
package ports

import (
	"context"
	"time"

	auditdomain "github.com/edutrak/backend/internal/audit/domain"
	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/google/uuid"
)

// UserRepository returns domain.ErrUserNotFound when a user does not exist and
// domain.ErrDuplicateUser from Create on a unique violation.
type UserRepository interface {
	Create(ctx context.Context, u *domain.User) error
	FindByInstitutionalNumber(ctx context.Context, number string) (*domain.User, error)
	FindByID(ctx context.Context, id uuid.UUID) (*domain.User, error)
	// FindByIDForShare is FindByID that also takes a shared row lock until the surrounding transaction ends.
	// Refresh uses it so a rotation and a password change/reset of the same user are strictly ordered: the
	// change takes the row exclusively (UpdatePassword), so it either completes first (and the rotation then
	// fails) or waits for the rotation to commit (and then revokes its successor too).
	FindByIDForShare(ctx context.Context, id uuid.UUID) (*domain.User, error)
	UpdatePassword(ctx context.Context, id uuid.UUID, hash string, mustChange bool) error
	// FindByIDForUpdate is FindByID that takes the row exclusively until the transaction ends. Session
	// administration (remote logout, MFA changes) uses it to be strictly ordered against refresh rotations.
	FindByIDForUpdate(ctx context.Context, id uuid.UUID) (*domain.User, error)
}

// UserDirectory is the read-only academic directory (teachers, tutors and students) used by the DIRECTOR.
// It returns the requested page and the total number of matching people, ordered deterministically
// (last name, first name, institutional number). The filter is already normalized by the use case.
type UserDirectory interface {
	ListDirectory(ctx context.Context, f domain.DirectoryFilter) (entries []domain.DirectoryEntry, total int, err error)
}

// SessionRepository returns domain.ErrUnauthenticated when a session is not found.
type SessionRepository interface {
	Create(ctx context.Context, s *domain.Session) error
	FindByID(ctx context.Context, id uuid.UUID) (*domain.Session, error)
	FindByRefreshTokenHash(ctx context.Context, hash string) (*domain.Session, error)
	// Revoke revokes an active session and reports whether it was active; it is
	// atomic, so only one of several concurrent callers gets true. An already
	// revoked session keeps its original reason.
	Revoke(ctx context.Context, id uuid.UUID, at time.Time, reason domain.RevokeReason) (revoked bool, err error)
	// RevokeSuccessor revokes the active session that a rotation created at the very instant rotatedAt
	// (a rotation stores the same timestamp as the old session's revoked_at and the new one's created_at).
	// It lets a logout that raced with a refresh close the session the refresh just created.
	RevokeSuccessor(ctx context.Context, userID uuid.UUID, rotatedAt, at time.Time, reason domain.RevokeReason) error
	// RevokeAllForUser revokes every ACTIVE session of the user.
	RevokeAllForUser(ctx context.Context, userID uuid.UUID, at time.Time, reason domain.RevokeReason) error
	// RevokeOthersForUser revokes every active session of the user except keepID.
	RevokeOthersForUser(ctx context.Context, userID, keepID uuid.UUID, at time.Time, reason domain.RevokeReason) error
	// ListActiveByUser returns the active session of each login (family) of the user, newest first.
	ListActiveByUser(ctx context.Context, userID uuid.UUID, now time.Time) ([]domain.SessionInfo, error)
	// RevokeFamily revokes the active session of one login of userID and reports whether there was one.
	// A family of another user is never matched.
	RevokeFamily(ctx context.Context, userID, familyID uuid.UUID, at time.Time, reason domain.RevokeReason) (bool, error)
}

// LoginLimiter throttles login attempts. Keys are opaque to the implementation.
// The in-memory adapter is per process; replace it with a shared store (e.g.
// PostgreSQL) if the API is ever deployed with more than one instance.
type LoginLimiter interface {
	// Allow reports whether the key may attempt now, or how long to wait.
	Allow(key string) (allowed bool, retryAfter time.Duration)
	// Fail records a failed attempt for the key.
	Fail(key string)
	// Reset clears the key's failures (after a successful login).
	Reset(key string)
}

type PasswordHasher interface {
	Hash(password string) (string, error)
	// Verify reports whether password matches hash. A malformed hash is an error.
	Verify(password, hash string) (bool, error)
}

type AccessClaims struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
}

type TokenService interface {
	IssueAccessToken(c AccessClaims, now time.Time) (token string, expiresAt time.Time, err error)
	// ParseAccessToken validates signature and expiry; any failure is an error.
	ParseAccessToken(token string, now time.Time) (AccessClaims, error)
	// NewRefreshToken returns a random opaque token and its hash for storage.
	NewRefreshToken() (token, hash string, err error)
	HashRefreshToken(token string) string
}

type Clock interface{ Now() time.Time }

// AuditRecorder is satisfied by the audit module's recorder.
type AuditRecorder interface {
	Record(ctx context.Context, e auditdomain.Event) error
}

// Transactor runs fn atomically; repositories called with the given ctx join the transaction.
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// SecretBox encrypts small secrets at rest (TOTP secrets, phone numbers). The key lives outside the database.
type SecretBox interface {
	Seal(plain []byte) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
	// MAC returns a keyed hash (hex) of data under a purpose label, for one-time codes stored server-side.
	MAC(purpose, data string) string
}

// MFARepository persists TOTP state, backup codes and login challenges.
type MFARepository interface {
	Get(ctx context.Context, userID uuid.UUID) (*domain.MFA, error) // (nil, nil) when none
	// SavePending stores an unconfirmed secret, replacing a previous unconfirmed one. It fails with
	// domain.ErrMFAAlreadyEnabled when a confirmed secret exists.
	SavePending(ctx context.Context, userID uuid.UUID, secretEnc []byte, now time.Time) error
	Confirm(ctx context.Context, userID uuid.UUID, step int64, now time.Time) error
	Delete(ctx context.Context, userID uuid.UUID) error
	// AdvanceStep accepts a step only if it is strictly greater than the last accepted one (replay guard).
	AdvanceStep(ctx context.Context, userID uuid.UUID, step int64) (bool, error)
	ReplaceBackupCodes(ctx context.Context, userID uuid.UUID, hashes []string, now time.Time) error
	// ConsumeBackupCode marks an unused code as used; true for exactly one concurrent caller.
	ConsumeBackupCode(ctx context.Context, userID uuid.UUID, hash string, now time.Time) (bool, error)
	CountBackupCodes(ctx context.Context, userID uuid.UUID) (int, error)

	// CreateChallenge stores a challenge and consumes the user's earlier unconsumed ones.
	CreateChallenge(ctx context.Context, c *domain.MFAChallenge) error
	FindChallengeByHash(ctx context.Context, hash string) (*domain.MFAChallenge, error)
	// RegisterAttempt atomically adds one attempt to an unconsumed challenge and returns the new count.
	RegisterAttempt(ctx context.Context, id uuid.UUID) (int, error)
	// ConsumeChallenge marks the challenge used; true for exactly one concurrent caller.
	ConsumeChallenge(ctx context.Context, id uuid.UUID, now time.Time) (bool, error)
}

// PhoneRecord is the stored recovery phone (encrypted) and any pending change.
type PhoneRecord struct {
	PhoneEnc        []byte
	Hint            string
	Verified        bool
	PendingEnc      []byte
	PendingHint     string
	VerifyCodeHash  string
	VerifyExpiresAt time.Time
	VerifyAttempts  int
}

type PhoneRepository interface {
	Get(ctx context.Context, userID uuid.UUID) (*PhoneRecord, error) // (nil, nil) when none
	SavePending(ctx context.Context, userID uuid.UUID, enc []byte, hint, codeHash string, expires time.Time) error
	RegisterAttempt(ctx context.Context, userID uuid.UUID) (int, error)
	// Promote makes the pending number the verified one; false if nothing was pending.
	Promote(ctx context.Context, userID uuid.UUID, now time.Time) (bool, error)
	Delete(ctx context.Context, userID uuid.UUID) error
}

type SecretQuestionRepository interface {
	Get(ctx context.Context, userID uuid.UUID) (code, answerHash string, found bool, err error)
	Upsert(ctx context.Context, userID uuid.UUID, code, answerHash string, now time.Time) error
	Delete(ctx context.Context, userID uuid.UUID) error
}

// RecoveryRepository persists password recovery requests.
type RecoveryRepository interface {
	// Create stores the request and consumes every other live request of the same user.
	Create(ctx context.Context, r *domain.RecoveryRequest, now time.Time) error
	FindByID(ctx context.Context, id uuid.UUID) (*domain.RecoveryRequest, error)
	FindByResetTokenHash(ctx context.Context, hash string) (*domain.RecoveryRequest, error)
	RegisterAttempt(ctx context.Context, id uuid.UUID) (int, error)
	RegisterResetAttempt(ctx context.Context, id uuid.UUID) (int, error)
	// MarkVerified moves the request to the reset stage; true for exactly one concurrent caller.
	MarkVerified(ctx context.Context, id uuid.UUID, resetTokenHash string, resetExpires, now time.Time) (bool, error)
	// Consume ends the request; true for exactly one concurrent caller.
	Consume(ctx context.Context, id uuid.UUID, now time.Time) (bool, error)
	ConsumeAllForUser(ctx context.Context, userID uuid.UUID, now time.Time) error
}

// CodeSender delivers a one-time code through one channel (email, SMS or voice). Implementations must not
// log the code or the destination in clear.
type CodeSender interface {
	SendCode(ctx context.Context, to, code string, purpose CodePurpose) error
}

// CodePurpose lets the message say why the code was sent.
type CodePurpose string

const (
	PurposePasswordRecovery CodePurpose = "password_recovery"
	PurposePhoneVerify      CodePurpose = "phone_verification"
)
