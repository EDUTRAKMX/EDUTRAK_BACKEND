package database_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/edutrak/backend/internal/platform/database/dbtest"
	"github.com/edutrak/backend/migrations"
	"github.com/google/uuid"
)

// TestMigration0013BackfillsTheAbsoluteLimitWithoutExtendingAnySession upgrades a database that already
// holds sessions (schema 0012) and proves that no existing session gets a longer life than it had.
func TestMigration0013BackfillsTheAbsoluteLimitWithoutExtendingAnySession(t *testing.T) {
	db := dbtest.NewEmpty(t)
	ctx := context.Background()

	old := fstest.MapFS{}
	for _, name := range []string{
		"0001_identity.sql", "0002_academic.sql", "0003_grades_attendance.sql", "0004_justifications_tutoring_analytics_audit.sql",
		"0005_dictionary_alignment_and_session_revocation.sql", "0006_level_columns.sql", "0007_academic_dictionary_alignment.sql",
		"0008_grades_dictionary_alignment.sql", "0009_attendance_integrity.sql", "0010_justifications_integrity.sql",
		"0011_tutoring_context.sql", "0012_analytics_alerts.sql",
	} {
		body, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		old[name] = &fstest.MapFile{Data: body}
	}
	if err := db.Migrate(ctx, old, discardLogger()); err != nil {
		t.Fatalf("migrate to 0012: %v", err)
	}

	user := insertUser(t, db, "10000001")
	live, revoked, expired := uuid.New(), uuid.New(), uuid.New()
	mustExec(t, db, `INSERT INTO auth_sessions (id, user_id, refresh_token_hash, created_at, expires_at) VALUES ($1, $2, $3, now(), now() + interval '3 days')`,
		live, user, strings.Repeat("a", 64))
	mustExec(t, db, `INSERT INTO auth_sessions (id, user_id, refresh_token_hash, created_at, expires_at, revoked_at, revoked_reason) VALUES ($1, $2, $3, now() - interval '2 days', now() + interval '1 day', now(), 'LOGOUT')`,
		revoked, user, strings.Repeat("b", 64))
	mustExec(t, db, `INSERT INTO auth_sessions (id, user_id, refresh_token_hash, created_at, expires_at) VALUES ($1, $2, $3, now() - interval '9 days', now() - interval '2 days')`,
		expired, user, strings.Repeat("c", 64))

	if err := db.Migrate(ctx, migrations.FS, discardLogger()); err != nil {
		t.Fatalf("upgrade to latest: %v", err)
	}

	rows, err := db.Q(ctx).Query(ctx, `SELECT id, expires_at, absolute_expires_at FROM auth_sessions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var id uuid.UUID
		var exp, abs time.Time
		if err := rows.Scan(&id, &exp, &abs); err != nil {
			t.Fatal(err)
		}
		if !abs.Equal(exp) {
			t.Errorf("session %s: absolute %v != expires %v (a legacy session must not be extended)", id, abs, exp)
		}
		seen++
	}
	if seen != 3 {
		t.Fatalf("rows after upgrade = %d, want 3 (nothing lost)", seen)
	}

	// The column is mandatory and can never be earlier than the inactivity expiry.
	if err := execErr(db, `INSERT INTO auth_sessions (id, user_id, refresh_token_hash, created_at, expires_at) VALUES ($1, $2, $3, now(), now() + interval '1 day')`,
		uuid.New(), user, strings.Repeat("d", 64)); err == nil {
		t.Error("a session without absolute_expires_at must be rejected")
	}
	if err := execErr(db, `INSERT INTO auth_sessions (id, user_id, refresh_token_hash, created_at, expires_at, absolute_expires_at) VALUES ($1, $2, $3, now(), now() + interval '2 days', now() + interval '1 day')`,
		uuid.New(), user, strings.Repeat("e", 64)); err == nil {
		t.Error("absolute_expires_at before expires_at must be rejected")
	}
	if err := execErr(db, `INSERT INTO auth_sessions (id, user_id, refresh_token_hash, created_at, expires_at, absolute_expires_at) VALUES ($1, $2, $3, now(), now() + interval '1 day', now() + interval '30 days')`,
		uuid.New(), user, strings.Repeat("f", 64)); err != nil {
		t.Errorf("a normal new session must be accepted: %v", err)
	}

	// Idempotent: applying again changes nothing.
	if err := db.Migrate(ctx, migrations.FS, discardLogger()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}
