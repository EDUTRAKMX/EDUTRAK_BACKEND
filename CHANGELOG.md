# Changelog

All notable changes to the EDUTRAK backend are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow [Semantic Versioning](https://semver.org/).
Release process: see `docs/PROCESO_DE_LIBERACION.md` in the organization repository.

## [Unreleased]

Candidate for `v1.0.0-rc.1` (a proposal: no tag has been published and nothing has been validated in production).

### Added
- TOTP multi-factor authentication (RFC 6238, no external dependency): enrolment with password re-authentication,
  confirmation by a valid code, single-use challenge (5 min, 5 attempts, per-account limiter), replay protection,
  10 single-use backup codes (hashed), secrets encrypted at rest (AES-256-GCM, `DATA_ENCRYPTION_KEY`),
  disable/regenerate with password + code, optional policy `MFA_REQUIRED_ROLES`, ADMIN reset of a lost authenticator.
- Session management: `GET/DELETE /api/auth/sessions`, remote revocation by a stable per-login identifier
  (`auth_sessions.family_id`), serialized against refresh rotation.
- Password recovery by e-mail (SMTP), SMS and voice call (Twilio adapters), with a verified recovery phone and a
  secret question used only as a complement; generic answers, throttling, single-use codes, session revocation, MFA preserved.
- Migration `0014_mfa_sessions_recovery.sql`; 19 new OpenAPI operations (95 in total).
- Pull request template.

### Changed
- `POST /api/auth/login` may answer `{mfa_required, challenge_token}` instead of a session when the account has MFA.
- Production now requires `DATA_ENCRYPTION_KEY` (see README, "Production requirements").

### Security
- New audit events: `identity.mfa_*`, `identity.session_revoked`, `identity.other_sessions_revoked`,
  `identity.recovery_requested`, `identity.password_recovered`, `identity.phone_*`, `identity.secret_question_*`.
  None carries a secret, code, token or phone number.

### Not verified
- Delivery through a real SMTP relay and a real Twilio account has **not** been exercised: the adapters are tested
  against fake servers only.
- The new GitHub Actions run for this branch has not happened yet.

## [0.x] - before this change
Phases 0-9.1 (identity, academic, grades, attendance, justifications, tutoring, analytics, audit, hardening, cookie
sessions, local integration scripts). See the repository history and `docs/`.
