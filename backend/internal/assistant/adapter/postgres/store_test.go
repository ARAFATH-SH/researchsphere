//go:build integration

package postgres

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/postgres"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/testenv"
)

func userAndProject(t *testing.T, pool *pgxpool.Pool) (string, string) {
	t.Helper()
	var user, projectID string
	if err := pool.QueryRow(t.Context(), `INSERT INTO users (email, password_hash) VALUES ($1, 'hash') RETURNING id::text`, testenv.Email(t)).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `WITH p AS (INSERT INTO projects (title, description) VALUES ('Paper', 'About') RETURNING id),
		m AS (INSERT INTO project_members (project_id, user_id, role) SELECT id, $1, 'owner' FROM p)
		SELECT id::text FROM p`, user).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	return user, projectID
}

// AI-8.6: the request log has no column for the text of a request or of an answer.
func TestRequestLogHasNoTextColumn(t *testing.T) {
	pool := testenv.DB(t)
	rows, err := pool.Query(t.Context(), `SELECT column_name FROM information_schema.columns
		WHERE table_name = 'assistant_requests' ORDER BY column_name`)
	if err != nil {
		t.Fatal(err)
	}
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"created_at", "finished_at", "id", "kind", "latency_ms", "model", "outcome", "outcome_at", "project_id", "provider", "status", "user_id"}
	if !slices.Equal(cols, want) {
		t.Errorf("columns = %v, want %v: a new column must not hold request or answer text", cols, want)
	}
}

// AI-8.3: consent with its version and provider, and its withdrawal.
func TestConsentRoundTrip(t *testing.T) {
	pool := testenv.DB(t)
	ctx := t.Context()
	s := NewStore(pool)
	user, _ := userAndProject(t, pool)
	if c, err := s.Consent(ctx, user); err != nil || c.AcceptedAt != nil {
		t.Fatalf("before = %+v %v", c, err)
	}
	// The database refuses a version that is not a notice hash.
	if err := s.AcceptConsent(ctx, user, "1", "Groq"); err == nil {
		t.Error("a malformed notice version was stored")
	}
	const version = "0123456789abcdef0123456789abcdef"
	if err := s.AcceptConsent(ctx, user, version, "Groq"); err != nil {
		t.Fatal(err)
	}
	c, err := s.Consent(ctx, user)
	if err != nil || c.AcceptedAt == nil || c.Version != version || c.Provider != "Groq" {
		t.Fatalf("after = %+v %v", c, err)
	}
	if err := s.WithdrawConsent(ctx, user); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Consent(ctx, user); c.AcceptedAt != nil {
		t.Errorf("after withdrawal = %+v", c)
	}
	if err := s.WithdrawConsent(ctx, user); err != nil {
		t.Errorf("a second withdrawal: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET ai_consent_at = now() WHERE id = $1`, user); err == nil {
		t.Error("the database kept a consent without its version and provider")
	}
	if c, err := s.Consent(ctx, "not-a-uuid"); err != nil || c.AcceptedAt != nil {
		t.Errorf("unknown user = %+v %v", c, err)
	}
}

// AI-8.5, AI-8.6: the log, the count that skips failures, the outcome once.
func TestRequestLog(t *testing.T) {
	pool := testenv.DB(t)
	ctx := t.Context()
	s := NewStore(pool)
	user, projectID := userAndProject(t, pool)
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.FixedZone("Asia/Dhaka", 6*3600))
	insert := func(at time.Time, kind domain.Kind) string {
		t.Helper()
		id, err := s.InsertRequest(ctx, domain.NewRequest{UserID: user, ProjectID: projectID, Kind: kind, Provider: "Groq", Model: "m", At: at})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	yesterday := insert(day.Add(-time.Minute), domain.KindDraftTitle)
	ok := insert(day.Add(time.Hour), domain.KindExplainError)
	failed := insert(day.Add(2*time.Hour), domain.KindDraftKeywords)
	pending := insert(day.Add(3*time.Hour), domain.KindDraftAbstract)
	if err := s.FinishRequest(ctx, yesterday, domain.RequestSucceeded, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRequest(ctx, ok, domain.RequestSucceeded, 1500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRequest(ctx, failed, domain.RequestFailed, 6*time.Second); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CountSince(ctx, user, day); err != nil || n != 2 {
		t.Errorf("count = %d %v, want 2 (the succeeded and the pending, not the failed or yesterday's)", n, err)
	}
	if n, _ := s.CountSince(ctx, user, day.Add(150*time.Minute)); n != 1 {
		t.Errorf("a pending request counts: %d", n)
	}
	_ = pending

	var latency int
	if err := pool.QueryRow(ctx, `SELECT latency_ms FROM assistant_requests WHERE id = $1`, ok).Scan(&latency); err != nil || latency != 1500 {
		t.Errorf("latency = %d %v", latency, err)
	}

	if status, has, err := s.RequestOutcome(ctx, ok, user); err != nil || status != domain.RequestSucceeded || has {
		t.Fatalf("before = %s %v %v", status, has, err)
	}
	if err := s.SetOutcome(ctx, ok, domain.OutcomeEdited); err != nil {
		t.Fatal(err)
	}
	if _, has, _ := s.RequestOutcome(ctx, ok, user); !has {
		t.Error("the outcome was not recorded")
	}
	var other string
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ($1, 'hash') RETURNING id::text`, testenv.Email(t)).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RequestOutcome(ctx, ok, other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another user's request: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE assistant_requests SET outcome = 'accepted', outcome_at = now() WHERE id = $1`, failed); err == nil {
		t.Error("the database kept an outcome on a failed request")
	}
	if _, err := pool.Exec(ctx, `UPDATE assistant_requests SET outcome = 'liked', outcome_at = now() WHERE id = $1`, ok); err == nil {
		t.Error("the database kept an unknown outcome")
	}
}

// AI-8.5: the advisory lock makes concurrent reservations take turns, so the limit holds.
func TestLockSerialisesReservations(t *testing.T) {
	pool := testenv.DB(t)
	ctx := t.Context()
	s := NewStore(pool)
	tx := postgres.NewTransactor(pool)
	user, projectID := userAndProject(t, pool)
	const limit, tries = 3, 8
	since := time.Now().Add(-time.Hour)
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	for range tries {
		wg.Go(func() {
			err := tx.InTx(ctx, func(ctx context.Context) error {
				if err := s.LockUser(ctx, user); err != nil {
					return err
				}
				n, err := s.CountSince(ctx, user, since)
				if err != nil || n >= limit {
					return err
				}
				_, err = s.InsertRequest(ctx, domain.NewRequest{UserID: user, ProjectID: projectID, Kind: domain.KindDraftTitle, Provider: "p", Model: "m", At: time.Now()})
				if err == nil {
					mu.Lock()
					granted++
					mu.Unlock()
				}
				return err
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n, _ := s.CountSince(ctx, user, since); n != limit || granted != limit {
		t.Errorf("granted %d, stored %d, want %d", granted, n, limit)
	}
}
