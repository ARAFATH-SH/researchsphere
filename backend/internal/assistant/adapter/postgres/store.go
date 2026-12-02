// Package postgres keeps the writing assistant's consents and request log in PostgreSQL
// (AI-8.3, AI-8.5, AI-8.6; migration 000042). No table it writes has a column for the text
// of a request or of an answer.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/adapter/postgres/sqlcgen"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/postgres"
)

// Store implements domain.Store; every query runs on the context's transaction, if any.
type Store struct {
	pool *pgxpool.Pool
}

var _ domain.Store = (*Store)(nil)

// NewStore returns a Store that uses pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func (s *Store) q(ctx context.Context) *sqlcgen.Queries {
	return sqlcgen.New(postgres.Conn(ctx, s.pool))
}

func parseUUID(v string) (pgtype.UUID, bool) {
	var u pgtype.UUID
	if err := u.Scan(v); err != nil {
		return u, false
	}
	return u, true
}

// Consent reads what the user agreed to; nothing for an unknown user.
func (s *Store) Consent(ctx context.Context, userID string) (domain.Consent, error) {
	id, ok := parseUUID(userID)
	if !ok {
		return domain.Consent{}, nil
	}
	r, err := s.q(ctx).AssistantConsent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Consent{}, nil
	}
	if err != nil {
		return domain.Consent{}, fmt.Errorf("read assistant consent: %w", err)
	}
	if !r.AiConsentAt.Valid {
		return domain.Consent{}, nil
	}
	at := r.AiConsentAt.Time
	return domain.Consent{AcceptedAt: &at, Version: r.AiConsentVersion.String, Provider: r.AiConsentProvider.String}, nil
}

// AcceptConsent records the user's agreement to a notice (its hash) and provider.
func (s *Store) AcceptConsent(ctx context.Context, userID, version, provider string) error {
	id, ok := parseUUID(userID)
	if !ok {
		return domain.ErrNotFound
	}
	if err := s.q(ctx).AcceptAssistantConsent(ctx, sqlcgen.AcceptAssistantConsentParams{
		UserID: id, Version: pgtype.Text{String: version, Valid: true}, Provider: pgtype.Text{String: provider, Valid: true},
	}); err != nil {
		return fmt.Errorf("record assistant consent: %w", err)
	}
	return nil
}

// WithdrawConsent forgets the user's agreement.
func (s *Store) WithdrawConsent(ctx context.Context, userID string) error {
	id, ok := parseUUID(userID)
	if !ok {
		return nil
	}
	if err := s.q(ctx).WithdrawAssistantConsent(ctx, id); err != nil {
		return fmt.Errorf("withdraw assistant consent: %w", err)
	}
	return nil
}

// LockUser takes a transaction-level advisory lock on the user's assistant requests.
func (s *Store) LockUser(ctx context.Context, userID string) error {
	if err := s.q(ctx).LockAssistantUser(ctx, userID); err != nil {
		return fmt.Errorf("lock assistant user: %w", err)
	}
	return nil
}

// CountSince counts the user's requests since since that did not fail.
func (s *Store) CountSince(ctx context.Context, userID string, since time.Time) (int, error) {
	id, ok := parseUUID(userID)
	if !ok {
		return 0, nil
	}
	n, err := s.q(ctx).AssistantRequestsSince(ctx, sqlcgen.AssistantRequestsSinceParams{
		UserID: id, Since: pgtype.Timestamptz{Time: since, Valid: true},
	})
	if err != nil {
		return 0, fmt.Errorf("count assistant requests: %w", err)
	}
	return int(n), nil
}

// InsertRequest logs a pending request.
func (s *Store) InsertRequest(ctx context.Context, r domain.NewRequest) (string, error) {
	uid, ok := parseUUID(r.UserID)
	pid, ok2 := parseUUID(r.ProjectID)
	if !ok || !ok2 {
		return "", domain.ErrNotFound
	}
	id, err := s.q(ctx).InsertAssistantRequest(ctx, sqlcgen.InsertAssistantRequestParams{
		UserID: uid, ProjectID: pid, Kind: sqlcgen.AssistantKind(r.Kind), Provider: r.Provider, Model: r.Model,
		CreatedAt: pgtype.Timestamptz{Time: r.At, Valid: true},
	})
	if err != nil {
		return "", fmt.Errorf("log assistant request: %w", err)
	}
	return id.String(), nil
}

// FinishRequest records how a pending request ended.
func (s *Store) FinishRequest(ctx context.Context, id string, status domain.RequestStatus, latency time.Duration) error {
	rid, ok := parseUUID(id)
	if !ok {
		return domain.ErrNotFound
	}
	ms := min(max(latency.Milliseconds(), 0), math.MaxInt32)
	if err := s.q(ctx).FinishAssistantRequest(ctx, sqlcgen.FinishAssistantRequestParams{
		ID: rid, Status: string(status), LatencyMs: pgtype.Int4{Int32: int32(ms), Valid: true},
	}); err != nil {
		return fmt.Errorf("finish assistant request: %w", err)
	}
	return nil
}

// RequestOutcome locks the user's request and reads its status and whether it has an
// outcome.
func (s *Store) RequestOutcome(ctx context.Context, id, userID string) (domain.RequestStatus, bool, error) {
	rid, ok := parseUUID(id)
	uid, ok2 := parseUUID(userID)
	if !ok || !ok2 {
		return "", false, domain.ErrNotFound
	}
	r, err := s.q(ctx).AssistantRequestForOutcome(ctx, sqlcgen.AssistantRequestForOutcomeParams{ID: rid, UserID: uid})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, domain.ErrNotFound
	}
	if err != nil {
		return "", false, fmt.Errorf("read assistant request: %w", err)
	}
	return domain.RequestStatus(r.Status), r.Outcome.Valid, nil
}

// SetOutcome records the outcome of a request the model answered.
func (s *Store) SetOutcome(ctx context.Context, id string, o domain.Outcome) error {
	rid, ok := parseUUID(id)
	if !ok {
		return domain.ErrNotFound
	}
	if err := s.q(ctx).SetAssistantOutcome(ctx, sqlcgen.SetAssistantOutcomeParams{
		ID: rid, Outcome: pgtype.Text{String: string(o), Valid: true},
	}); err != nil {
		return fmt.Errorf("record assistant outcome: %w", err)
	}
	return nil
}
