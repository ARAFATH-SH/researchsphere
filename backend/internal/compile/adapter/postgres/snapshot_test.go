//go:build integration

package postgres

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/compile/domain"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/testenv"
)

// snapshotProject stores a user and a project they own.
func snapshotProject(t *testing.T, pool *pgxpool.Pool) (string, string) {
	t.Helper()
	var owner, projectID string
	if err := pool.QueryRow(t.Context(), `INSERT INTO users (email, password_hash) VALUES ($1, 'hash') RETURNING id::text`, testenv.Email(t)).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `WITH p AS (INSERT INTO projects (title, description) VALUES ('Paper', 'About') RETURNING id),
		m AS (INSERT INTO project_members (project_id, user_id, role) SELECT id, $1, 'owner' FROM p)
		SELECT id::text FROM p`, owner).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	return owner, projectID
}

// AI-7.2 (migration 000042): the text snapshot lives only while the job runs. The finish
// drops it and keeps the error window; the sweep drops it from a lost job; the database
// refuses a snapshot on a job that does not run.
func TestSnapshotLivesWhileTheJobRuns(t *testing.T) {
	pool := testenv.DB(t)
	ctx := t.Context()
	s := NewStore(pool)
	owner, projectID := snapshotProject(t, pool)

	run := func() string {
		t.Helper()
		if _, err := s.Insert(ctx, domain.NewJob{ProjectID: projectID, RequestedBy: owner, Engine: domain.EnginePDFLaTeX, MainFilePath: "main.tex"}); err != nil {
			t.Fatal(err)
		}
		c, ok, err := s.Claim(ctx, "worker-1", time.Minute)
		if err != nil || !ok {
			t.Fatalf("claim: %v %v", ok, err)
		}
		if err := s.SetSource(ctx, c.ID, nil, true, []byte("snapshot")); err != nil {
			t.Fatal(err)
		}
		if b, err := s.SourceTexts(ctx, c.ID); err != nil || string(b) != "snapshot" {
			t.Fatalf("SourceTexts = %q %v", b, err)
		}
		return c.ID
	}

	finished := run()
	file, line := "main.tex", 3
	window := &domain.ErrorContext{File: file, Line: line, StartLine: 1, Lines: []string{"a", "b", `\bad`}}
	if _, err := s.Finish(ctx, finished, domain.Finish{Status: domain.StatusFailed, Failure: new(domain.FailNoPDF),
		Problems:     []domain.Problem{{File: &file, Line: &line, Message: "Undefined control sequence.", Severity: domain.SeverityError}},
		ErrorContext: window}); err != nil {
		t.Fatal(err)
	}
	if b, err := s.SourceTexts(ctx, finished); err != nil || b != nil {
		t.Errorf("snapshot after the finish = %q %v", b, err)
	}
	fe, err := s.FirstError(ctx, projectID, finished)
	if err != nil || fe.Status != domain.StatusFailed || fe.Error == nil || fe.Error.Message != "Undefined control sequence." ||
		fe.Context == nil || fe.Context.StartLine != 1 || len(fe.Context.Lines) != 3 || fe.Context.Lines[2] != `\bad` {
		t.Fatalf("FirstError = %+v %v", fe, err)
	}
	if _, err := s.FirstError(ctx, testenv.Word(t), finished); err == nil {
		t.Error("a malformed project ID found the compile")
	}

	lost := run()
	if _, err := pool.Exec(ctx, `UPDATE compile_jobs SET lease_until = now() - interval '1 second' WHERE id = $1`, lost); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExpireLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if b, err := s.SourceTexts(ctx, lost); err != nil || b != nil {
		t.Errorf("snapshot after the sweep = %q %v", b, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE compile_jobs SET source_texts = 'x' WHERE id = $1`, finished); err == nil {
		t.Error("the database kept a snapshot on a finished job")
	}
}
