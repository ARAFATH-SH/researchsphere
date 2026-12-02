//go:build integration

package postgres

import (
	"os"
	"testing"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/testenv"
)

// Migration 000042's down keeps users.ai_consent_at (000001's column) and drops the notice
// version and provider; applying the up again must not fail on a user who had agreed (it did:
// users_ai_consent_complete refused the row). The consent is cleared, so the user is asked
// again. Runs both files in a transaction that is rolled back: the test database is unchanged.
func TestMigration42DownUpWithConsent(t *testing.T) {
	pool := testenv.DB(t)
	ctx := t.Context()
	down, err := os.ReadFile("../../../../db/migrations/000042_writing_assistant.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("../../../../db/migrations/000042_writing_assistant.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	user, _ := userAndProject(t, pool)
	if err := NewStore(pool).AcceptConsent(ctx, user, "0123456789abcdef0123456789abcdef", "Groq"); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down: %v", err)
	}
	if _, err := tx.Exec(ctx, string(up)); err != nil {
		t.Fatalf("up after down, with a consenting user: %v", err)
	}
	var cleared bool
	if err := tx.QueryRow(ctx, `SELECT ai_consent_at IS NULL AND ai_consent_version IS NULL AND ai_consent_provider IS NULL
		FROM users WHERE id = $1`, user).Scan(&cleared); err != nil {
		t.Fatal(err)
	}
	if !cleared {
		t.Error("a consent without a notice version survived the up")
	}
}
