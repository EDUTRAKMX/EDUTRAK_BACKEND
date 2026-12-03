package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/edutrak/backend/internal/identity/ports"
	"github.com/edutrak/backend/internal/platform/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type MFARepository struct{ db *database.DB }

func NewMFARepository(db *database.DB) *MFARepository { return &MFARepository{db: db} }

func (r *MFARepository) Get(ctx context.Context, userID uuid.UUID) (*domain.MFA, error) {
	var m domain.MFA
	err := r.db.Q(ctx).QueryRow(ctx,
		`SELECT user_id, secret_enc, confirmed_at, last_used_step FROM user_mfa WHERE user_id = $1`, userID).
		Scan(&m.UserID, &m.SecretEnc, &m.ConfirmedAt, &m.LastUsedStep)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (r *MFARepository) SavePending(ctx context.Context, userID uuid.UUID, secretEnc []byte, now time.Time) error {
	tag, err := r.db.Q(ctx).Exec(ctx,
		`INSERT INTO user_mfa (user_id, secret_enc, created_at, updated_at) VALUES ($1, $2, $3, $3)
		 ON CONFLICT (user_id) DO UPDATE SET secret_enc = EXCLUDED.secret_enc, updated_at = EXCLUDED.updated_at
		 WHERE user_mfa.confirmed_at IS NULL`, userID, secretEnc, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrMFAAlreadyEnabled
	}
	return nil
}

func (r *MFARepository) Confirm(ctx context.Context, userID uuid.UUID, step int64, now time.Time) error {
	tag, err := r.db.Q(ctx).Exec(ctx,
		`UPDATE user_mfa SET confirmed_at = $2, last_used_step = $3, updated_at = $2 WHERE user_id = $1 AND confirmed_at IS NULL`,
		userID, now, step)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrMFANotPending
	}
	return nil
}

func (r *MFARepository) Delete(ctx context.Context, userID uuid.UUID) error {
	q := r.db.Q(ctx)
	if _, err := q.Exec(ctx, `DELETE FROM mfa_backup_codes WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE mfa_challenges SET consumed_at = now() WHERE user_id = $1 AND consumed_at IS NULL`, userID); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `DELETE FROM user_mfa WHERE user_id = $1`, userID)
	return err
}

func (r *MFARepository) AdvanceStep(ctx context.Context, userID uuid.UUID, step int64) (bool, error) {
	tag, err := r.db.Q(ctx).Exec(ctx,
		`UPDATE user_mfa SET last_used_step = $2 WHERE user_id = $1 AND confirmed_at IS NOT NULL AND last_used_step < $2`, userID, step)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (r *MFARepository) ReplaceBackupCodes(ctx context.Context, userID uuid.UUID, hashes []string, now time.Time) error {
	q := r.db.Q(ctx)
	if _, err := q.Exec(ctx, `DELETE FROM mfa_backup_codes WHERE user_id = $1`, userID); err != nil {
		return err
	}
	for _, h := range hashes {
		if _, err := q.Exec(ctx,
			`INSERT INTO mfa_backup_codes (id, user_id, code_hash, created_at) VALUES ($1, $2, $3, $4)`,
			uuid.New(), userID, h, now); err != nil {
			return err
		}
	}
	return nil
}

func (r *MFARepository) ConsumeBackupCode(ctx context.Context, userID uuid.UUID, hash string, now time.Time) (bool, error) {
	tag, err := r.db.Q(ctx).Exec(ctx,
		`UPDATE mfa_backup_codes SET used_at = $3 WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL`, userID, hash, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (r *MFARepository) CountBackupCodes(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	err := r.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM mfa_backup_codes WHERE user_id = $1 AND used_at IS NULL`, userID).Scan(&n)
	return n, err
}

func (r *MFARepository) CreateChallenge(ctx context.Context, c *domain.MFAChallenge) error {
	q := r.db.Q(ctx)
	if _, err := q.Exec(ctx, `UPDATE mfa_challenges SET consumed_at = $2 WHERE user_id = $1 AND consumed_at IS NULL`, c.UserID, c.CreatedAt); err != nil {
		return err
	}
	_, err := q.Exec(ctx,
		`INSERT INTO mfa_challenges (id, user_id, token_hash, created_at, expires_at) VALUES ($1, $2, $3, $4, $5)`,
		c.ID, c.UserID, c.TokenHash, c.CreatedAt, c.ExpiresAt)
	return err
}

func (r *MFARepository) FindChallengeByHash(ctx context.Context, hash string) (*domain.MFAChallenge, error) {
	var c domain.MFAChallenge
	err := r.db.Q(ctx).QueryRow(ctx,
		`SELECT id, user_id, token_hash, attempts, created_at, expires_at, consumed_at FROM mfa_challenges WHERE token_hash = $1`, hash).
		Scan(&c.ID, &c.UserID, &c.TokenHash, &c.Attempts, &c.CreatedAt, &c.ExpiresAt, &c.ConsumedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrMFAChallengeInvalid
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *MFARepository) RegisterAttempt(ctx context.Context, id uuid.UUID) (int, error) {
	var n int
	err := r.db.Q(ctx).QueryRow(ctx,
		`UPDATE mfa_challenges SET attempts = attempts + 1 WHERE id = $1 AND consumed_at IS NULL RETURNING attempts`, id).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, domain.ErrMFAChallengeInvalid
	}
	return n, err
}

func (r *MFARepository) ConsumeChallenge(ctx context.Context, id uuid.UUID, now time.Time) (bool, error) {
	tag, err := r.db.Q(ctx).Exec(ctx, `UPDATE mfa_challenges SET consumed_at = $2 WHERE id = $1 AND consumed_at IS NULL`, id, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// --- phone ---------------------------------------------------------------------------------------------

type PhoneRepository struct{ db *database.DB }

func NewPhoneRepository(db *database.DB) *PhoneRepository { return &PhoneRepository{db: db} }

func (r *PhoneRepository) Get(ctx context.Context, userID uuid.UUID) (*ports.PhoneRecord, error) {
	var rec ports.PhoneRecord
	var hint, pendingHint, codeHash *string
	var verified, expires *time.Time
	err := r.db.Q(ctx).QueryRow(ctx,
		`SELECT phone_enc, phone_hint, verified_at, pending_phone_enc, pending_hint, verify_code_hash, verify_expires_at, verify_attempts
		   FROM user_phones WHERE user_id = $1`, userID).
		Scan(&rec.PhoneEnc, &hint, &verified, &rec.PendingEnc, &pendingHint, &codeHash, &expires, &rec.VerifyAttempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.Verified = verified != nil
	if hint != nil {
		rec.Hint = *hint
	}
	if pendingHint != nil {
		rec.PendingHint = *pendingHint
	}
	if codeHash != nil {
		rec.VerifyCodeHash = *codeHash
	}
	if expires != nil {
		rec.VerifyExpiresAt = *expires
	}
	return &rec, nil
}

func (r *PhoneRepository) SavePending(ctx context.Context, userID uuid.UUID, enc []byte, hint, codeHash string, expires time.Time) error {
	_, err := r.db.Q(ctx).Exec(ctx,
		`INSERT INTO user_phones (user_id, pending_phone_enc, pending_hint, verify_code_hash, verify_expires_at, verify_attempts)
		 VALUES ($1, $2, $3, $4, $5, 0)
		 ON CONFLICT (user_id) DO UPDATE SET pending_phone_enc = EXCLUDED.pending_phone_enc, pending_hint = EXCLUDED.pending_hint,
		   verify_code_hash = EXCLUDED.verify_code_hash, verify_expires_at = EXCLUDED.verify_expires_at, verify_attempts = 0, updated_at = now()`,
		userID, enc, hint, codeHash, expires)
	return err
}

func (r *PhoneRepository) RegisterAttempt(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	err := r.db.Q(ctx).QueryRow(ctx,
		`UPDATE user_phones SET verify_attempts = verify_attempts + 1 WHERE user_id = $1 AND pending_phone_enc IS NOT NULL RETURNING verify_attempts`,
		userID).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, domain.ErrPhoneCodeInvalid
	}
	return n, err
}

func (r *PhoneRepository) Promote(ctx context.Context, userID uuid.UUID, now time.Time) (bool, error) {
	tag, err := r.db.Q(ctx).Exec(ctx,
		`UPDATE user_phones SET phone_enc = pending_phone_enc, phone_hint = pending_hint, verified_at = $2,
		   pending_phone_enc = NULL, pending_hint = NULL, verify_code_hash = NULL, verify_expires_at = NULL, verify_attempts = 0, updated_at = $2
		 WHERE user_id = $1 AND pending_phone_enc IS NOT NULL AND verify_expires_at > $2`, userID, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (r *PhoneRepository) Delete(ctx context.Context, userID uuid.UUID) error {
	_, err := r.db.Q(ctx).Exec(ctx, `DELETE FROM user_phones WHERE user_id = $1`, userID)
	return err
}

// --- secret question -----------------------------------------------------------------------------------

type SecretQuestionRepository struct{ db *database.DB }

func NewSecretQuestionRepository(db *database.DB) *SecretQuestionRepository {
	return &SecretQuestionRepository{db: db}
}

func (r *SecretQuestionRepository) Get(ctx context.Context, userID uuid.UUID) (string, string, bool, error) {
	var code, hash string
	err := r.db.Q(ctx).QueryRow(ctx, `SELECT question_code, answer_hash FROM user_secret_questions WHERE user_id = $1`, userID).Scan(&code, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return code, hash, true, nil
}

func (r *SecretQuestionRepository) Upsert(ctx context.Context, userID uuid.UUID, code, answerHash string, now time.Time) error {
	_, err := r.db.Q(ctx).Exec(ctx,
		`INSERT INTO user_secret_questions (user_id, question_code, answer_hash, updated_at) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (user_id) DO UPDATE SET question_code = EXCLUDED.question_code, answer_hash = EXCLUDED.answer_hash, updated_at = EXCLUDED.updated_at`,
		userID, code, answerHash, now)
	return err
}

func (r *SecretQuestionRepository) Delete(ctx context.Context, userID uuid.UUID) error {
	_, err := r.db.Q(ctx).Exec(ctx, `DELETE FROM user_secret_questions WHERE user_id = $1`, userID)
	return err
}

// --- password recovery ---------------------------------------------------------------------------------

type RecoveryRepository struct{ db *database.DB }

func NewRecoveryRepository(db *database.DB) *RecoveryRepository { return &RecoveryRepository{db: db} }

const recoveryColumns = `id, user_id, method, code_hash, attempts, created_at, expires_at, verified_at,
	COALESCE(reset_token_hash, ''), reset_expires_at, reset_attempts, consumed_at`

func scanRecovery(row pgx.Row) (*domain.RecoveryRequest, error) {
	var r domain.RecoveryRequest
	var method string
	err := row.Scan(&r.ID, &r.UserID, &method, &r.CodeHash, &r.Attempts, &r.CreatedAt, &r.ExpiresAt, &r.VerifiedAt,
		&r.ResetTokenHash, &r.ResetExpiresAt, &r.ResetAttempts, &r.ConsumedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrInvalidRecovery
	}
	if err != nil {
		return nil, err
	}
	r.Method = domain.RecoveryMethod(method)
	return &r, nil
}

func (r *RecoveryRepository) Create(ctx context.Context, req *domain.RecoveryRequest, now time.Time) error {
	q := r.db.Q(ctx)
	if _, err := q.Exec(ctx, `UPDATE password_recovery_requests SET consumed_at = $2 WHERE user_id = $1 AND consumed_at IS NULL`, req.UserID, now); err != nil {
		return err
	}
	_, err := q.Exec(ctx,
		`INSERT INTO password_recovery_requests (id, user_id, method, code_hash, created_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		req.ID, req.UserID, string(req.Method), req.CodeHash, req.CreatedAt, req.ExpiresAt)
	return err
}

func (r *RecoveryRepository) FindByID(ctx context.Context, id uuid.UUID) (*domain.RecoveryRequest, error) {
	return scanRecovery(r.db.Q(ctx).QueryRow(ctx, `SELECT `+recoveryColumns+` FROM password_recovery_requests WHERE id = $1`, id))
}

func (r *RecoveryRepository) FindByResetTokenHash(ctx context.Context, hash string) (*domain.RecoveryRequest, error) {
	return scanRecovery(r.db.Q(ctx).QueryRow(ctx, `SELECT `+recoveryColumns+` FROM password_recovery_requests WHERE reset_token_hash = $1`, hash))
}

func (r *RecoveryRepository) bump(ctx context.Context, column string, id uuid.UUID) (int, error) {
	var n int
	// column is one of two constants chosen by the callers below, never user input.
	err := r.db.Q(ctx).QueryRow(ctx,
		fmt.Sprintf(`UPDATE password_recovery_requests SET %[1]s = %[1]s + 1 WHERE id = $1 AND consumed_at IS NULL RETURNING %[1]s`, column), id).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, domain.ErrInvalidRecovery
	}
	return n, err
}

func (r *RecoveryRepository) RegisterAttempt(ctx context.Context, id uuid.UUID) (int, error) {
	return r.bump(ctx, "attempts", id)
}

func (r *RecoveryRepository) RegisterResetAttempt(ctx context.Context, id uuid.UUID) (int, error) {
	return r.bump(ctx, "reset_attempts", id)
}

func (r *RecoveryRepository) MarkVerified(ctx context.Context, id uuid.UUID, tokenHash string, resetExpires, now time.Time) (bool, error) {
	tag, err := r.db.Q(ctx).Exec(ctx,
		`UPDATE password_recovery_requests SET verified_at = $4, reset_token_hash = $2, reset_expires_at = $3
		  WHERE id = $1 AND verified_at IS NULL AND consumed_at IS NULL`, id, tokenHash, resetExpires, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (r *RecoveryRepository) Consume(ctx context.Context, id uuid.UUID, now time.Time) (bool, error) {
	tag, err := r.db.Q(ctx).Exec(ctx, `UPDATE password_recovery_requests SET consumed_at = $2 WHERE id = $1 AND consumed_at IS NULL`, id, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (r *RecoveryRepository) ConsumeAllForUser(ctx context.Context, userID uuid.UUID, now time.Time) error {
	_, err := r.db.Q(ctx).Exec(ctx, `UPDATE password_recovery_requests SET consumed_at = $2 WHERE user_id = $1 AND consumed_at IS NULL`, userID, now)
	return err
}
