package database_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/edutrak/backend/internal/platform/database/dbtest"
	"github.com/edutrak/backend/migrations"
	"github.com/google/uuid"
)

// TestMigration0014GivesExistingSessionsTheirOwnFamily upgrades a database holding sessions (schema 0013)
// and proves the stable-identity column is backfilled without losing or merging any session, that legacy
// writers that ignore it still work, and that the new revoke reasons and tables constrain correctly.
func TestMigration0014GivesExistingSessionsTheirOwnFamily(t *testing.T) {
	db := dbtest.NewEmpty(t)
	ctx := context.Background()
	old := fstest.MapFS{}
	entries, err := migrations.FS.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		n := e.Name()
		if strings.HasSuffix(n, ".sql") && n < "0014" {
			body, _ := migrations.FS.ReadFile(n)
			old[n] = &fstest.MapFile{Data: body}
		}
	}
	if err := db.Migrate(ctx, old, discardLogger()); err != nil {
		t.Fatalf("migrate to 0013: %v", err)
	}
	user := insertUser(t, db, "10000002")
	a, b := uuid.New(), uuid.New()
	for i, id := range []uuid.UUID{a, b} {
		mustExec(t, db, `INSERT INTO auth_sessions (id, user_id, refresh_token_hash, created_at, expires_at, absolute_expires_at)
			VALUES ($1, $2, $3, now(), now() + interval '1 day', now() + interval '2 days')`, id, user, strings.Repeat(string(rune('a'+i)), 64))
	}
	if err := db.Migrate(ctx, migrations.FS, discardLogger()); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	rows, err := db.Q(ctx).Query(ctx, `SELECT id, family_id FROM auth_sessions`)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		var id, fam uuid.UUID
		if err := rows.Scan(&id, &fam); err != nil {
			t.Fatal(err)
		}
		if id != fam {
			t.Errorf("session %s must be its own family, got %s", id, fam)
		}
		n++
	}
	rows.Close()
	if n != 2 {
		t.Fatalf("rows = %d, want 2", n)
	}

	// a legacy writer that omits family_id still gets one
	legacy := uuid.New()
	mustExec(t, db, `INSERT INTO auth_sessions (id, user_id, refresh_token_hash, created_at, expires_at, absolute_expires_at)
		VALUES ($1, $2, $3, now(), now() + interval '1 day', now() + interval '2 days')`, legacy, user, strings.Repeat("z", 64))
	var fam uuid.UUID
	if err := db.Q(ctx).QueryRow(ctx, `SELECT family_id FROM auth_sessions WHERE id = $1`, legacy).Scan(&fam); err != nil || fam != legacy {
		t.Fatalf("trigger default: %v %v", fam, err)
	}

	// new revoke reasons are accepted, unknown ones are not
	for _, reason := range []string{"REMOTE_LOGOUT", "MFA_CHANGED", "MFA_RESET", "PASSWORD_RECOVERED"} {
		if err := execErr(db, `UPDATE auth_sessions SET revoked_at = now(), revoked_reason = $2 WHERE id = $1 AND revoked_at IS NULL`, a, reason); err != nil {
			t.Errorf("reason %s: %v", reason, err)
		}
		mustExec(t, db, `UPDATE auth_sessions SET revoked_at = NULL, revoked_reason = NULL WHERE id = $1`, a)
	}
	if err := execErr(db, `UPDATE auth_sessions SET revoked_at = now(), revoked_reason = 'WHATEVER' WHERE id = $1`, a); err == nil {
		t.Error("an unknown revoke reason must be rejected")
	}

	// table constraints
	if err := execErr(db, `INSERT INTO password_recovery_requests (id, user_id, method, code_hash, created_at, expires_at) VALUES ($1, $2, 'FAX', $3, now(), now() + interval '1 minute')`,
		uuid.New(), user, strings.Repeat("a", 64)); err == nil {
		t.Error("unknown recovery method must be rejected")
	}
	if err := execErr(db, `INSERT INTO user_phones (user_id, phone_enc) VALUES ($1, '\x01')`, user); err == nil {
		t.Error("a phone without verified_at must be rejected")
	}
	mustExec(t, db, `INSERT INTO mfa_backup_codes (id, user_id, code_hash) VALUES ($1, $2, $3)`, uuid.New(), user, strings.Repeat("c", 64))
	if err := execErr(db, `INSERT INTO mfa_backup_codes (id, user_id, code_hash) VALUES ($1, $2, $3)`, uuid.New(), user, strings.Repeat("c", 64)); err == nil {
		t.Error("duplicate backup code hash for one user must be rejected")
	}
}
