-- Identity: absolute (maximum) lifetime of a login.
--
-- Until now every refresh rotation created a new auth_sessions row with expires_at = now + REFRESH_TOKEN_TTL
-- and a fresh created_at, so a login that kept refreshing never ended and nothing recorded when the chain
-- started. absolute_expires_at is the instant after which the session can no longer be refreshed, no matter
-- how recently it was used. It is set once at login (now + SESSION_ABSOLUTE_TTL) and COPIED to every rotated
-- successor, so a refresh never moves it. expires_at keeps meaning "inactivity window": it is always
-- min(now + REFRESH_TOKEN_TTL, absolute_expires_at).
--
-- Transition: rows that already exist cannot tell when their chain started, and the limit must not silently
-- extend them, so they are given absolute_expires_at = expires_at. They keep working until the expiry they
-- already had (at most REFRESH_TOKEN_TTL, 7 days by default) and their rotated successors inherit that same
-- limit; after that the user signs in again and receives a normal 30-day session. Additive and
-- non-destructive: no existing value is changed or removed.
ALTER TABLE auth_sessions ADD COLUMN absolute_expires_at TIMESTAMPTZ;

UPDATE auth_sessions SET absolute_expires_at = expires_at;

ALTER TABLE auth_sessions
    ALTER COLUMN absolute_expires_at SET NOT NULL,
    ADD CONSTRAINT auth_sessions_absolute_expiry_check CHECK (absolute_expires_at >= expires_at);
