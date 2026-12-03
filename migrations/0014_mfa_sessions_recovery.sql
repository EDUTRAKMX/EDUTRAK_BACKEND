-- Identity: TOTP multi-factor authentication, stable session identity and password recovery.
-- Additive and forward-only. Migrations 0001-0013 are not touched.

-- 1. Stable identity for a login across refresh rotations. Every rotation inserts a new auth_sessions
--    row; family_id is the id of the first row of the chain and is copied unchanged to each successor.
--    Existing rows are their own family.
ALTER TABLE auth_sessions ADD COLUMN family_id UUID;
UPDATE auth_sessions SET family_id = id;
-- Rows inserted without a family (older code, scripts) start their own: a trigger keeps the column NOT NULL
-- without forcing every writer to know about it.
CREATE FUNCTION auth_sessions_default_family() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.family_id IS NULL THEN
        NEW.family_id := NEW.id;
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER auth_sessions_family_default BEFORE INSERT ON auth_sessions
    FOR EACH ROW EXECUTE FUNCTION auth_sessions_default_family();
ALTER TABLE auth_sessions ALTER COLUMN family_id SET NOT NULL;
CREATE INDEX auth_sessions_family_idx ON auth_sessions (user_id, family_id);

ALTER TABLE auth_sessions DROP CONSTRAINT auth_sessions_revoked_reason_check;
ALTER TABLE auth_sessions ADD CONSTRAINT auth_sessions_revoked_reason_check
    CHECK (revoked_reason IN ('ROTATED', 'LOGOUT', 'PASSWORD_CHANGED', 'PASSWORD_RESET', 'REUSE_DETECTED',
                              'REMOTE_LOGOUT', 'MFA_CHANGED', 'MFA_RESET', 'PASSWORD_RECOVERED'));

-- 2. TOTP. The shared secret is stored ENCRYPTED (AES-256-GCM, key outside the database); it cannot be
--    hashed because the server must recompute codes. last_used_step blocks replay of an accepted code.
CREATE TABLE user_mfa (
    user_id        UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    secret_enc     BYTEA       NOT NULL,
    confirmed_at   TIMESTAMPTZ,                         -- NULL = enrolment started but not yet confirmed
    last_used_step BIGINT      NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Single-use recovery codes: only a SHA-256 hash of 80 random bits is kept.
CREATE TABLE mfa_backup_codes (
    id         UUID        PRIMARY KEY,
    user_id    UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash  CHAR(64)    NOT NULL,
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT mfa_backup_codes_user_hash_key UNIQUE (user_id, code_hash)
);

-- Short-lived, single-use proof that the password step succeeded. Only the hash of the token is stored.
CREATE TABLE mfa_challenges (
    id          UUID        PRIMARY KEY,
    user_id     UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash  CHAR(64)    NOT NULL,
    attempts    SMALLINT    NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    CONSTRAINT mfa_challenges_token_hash_key UNIQUE (token_hash),
    CONSTRAINT mfa_challenges_expiry_check CHECK (expires_at > created_at)
);
CREATE INDEX mfa_challenges_user_idx ON mfa_challenges (user_id) WHERE consumed_at IS NULL;

-- 3. Verified recovery phone (one per user). The number is encrypted; phone_hint keeps only the last digits
--    for display. A change is held in pending_* until the owner proves control of the new number.
CREATE TABLE user_phones (
    user_id            UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    phone_enc          BYTEA,
    phone_hint         VARCHAR(8),
    verified_at        TIMESTAMPTZ,
    pending_phone_enc  BYTEA,
    pending_hint       VARCHAR(8),
    verify_code_hash   CHAR(64),
    verify_expires_at  TIMESTAMPTZ,
    verify_attempts    SMALLINT    NOT NULL DEFAULT 0,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT user_phones_verified_check CHECK ((phone_enc IS NULL) = (verified_at IS NULL))
);

-- 4. Secret question: complementary factor only. The answer is stored as an Argon2id hash.
CREATE TABLE user_secret_questions (
    user_id       UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    question_code VARCHAR(40) NOT NULL,
    answer_hash   TEXT        NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 5. Password recovery requests. One live request per user: a new one consumes the previous.
--    Delivery codes are stored as HMAC-SHA256 (keyed, so a database leak cannot be brute-forced offline).
CREATE TABLE password_recovery_requests (
    id                UUID        PRIMARY KEY,
    user_id           UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    method            VARCHAR(10) NOT NULL CHECK (method IN ('EMAIL', 'SMS', 'CALL')),
    code_hash         CHAR(64)    NOT NULL,
    attempts          SMALLINT    NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL,
    expires_at        TIMESTAMPTZ NOT NULL,
    verified_at       TIMESTAMPTZ,
    reset_token_hash  CHAR(64),
    reset_expires_at  TIMESTAMPTZ,
    reset_attempts    SMALLINT    NOT NULL DEFAULT 0,
    consumed_at       TIMESTAMPTZ,
    CONSTRAINT password_recovery_reset_token_key UNIQUE (reset_token_hash),
    CONSTRAINT password_recovery_expiry_check CHECK (expires_at > created_at)
);
CREATE INDEX password_recovery_user_idx ON password_recovery_requests (user_id) WHERE consumed_at IS NULL;
