package usecase

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
)

// memRequest is a logged request as the database keeps it: no text at all.
type memRequest struct {
	domain.NewRequest
	status  domain.RequestStatus
	latency time.Duration
	outcome domain.Outcome
}

type memStore struct {
	mu       sync.Mutex
	consents map[string]domain.Consent
	requests map[string]*memRequest
	order    []string
	now      func() time.Time
}

func newMemStore(now func() time.Time) *memStore {
	return &memStore{consents: map[string]domain.Consent{}, requests: map[string]*memRequest{}, now: now}
}

func (m *memStore) Consent(_ context.Context, userID string) (domain.Consent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.consents[userID], nil
}

func (m *memStore) AcceptConsent(_ context.Context, userID, version, provider string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	at := m.now()
	m.consents[userID] = domain.Consent{AcceptedAt: &at, Version: version, Provider: provider}
	return nil
}

func (m *memStore) WithdrawConsent(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.consents, userID)
	return nil
}

func (m *memStore) LockUser(context.Context, string) error { return nil }

func (m *memStore) CountSince(_ context.Context, userID string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.requests {
		if r.UserID == userID && !r.At.Before(since) && r.status != domain.RequestFailed {
			n++
		}
	}
	return n, nil
}

func (m *memStore) InsertRequest(_ context.Context, r domain.NewRequest) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := "req" + strconv.Itoa(len(m.order)+1)
	m.requests[id] = &memRequest{NewRequest: r, status: domain.RequestPending}
	m.order = append(m.order, id)
	return id, nil
}

func (m *memStore) FinishRequest(_ context.Context, id string, status domain.RequestStatus, latency time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.requests[id]
	r.status, r.latency = status, latency
	return nil
}

func (m *memStore) RequestOutcome(_ context.Context, id, userID string) (domain.RequestStatus, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requests[id]
	if !ok || r.UserID != userID {
		return "", false, domain.ErrNotFound
	}
	return r.status, r.outcome != "", nil
}

func (m *memStore) SetOutcome(_ context.Context, id string, o domain.Outcome) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[id].outcome = o
	return nil
}

func (m *memStore) last() *memRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.order) == 0 {
		return nil
	}
	return m.requests[m.order[len(m.order)-1]]
}

type noTx struct{}

func (noTx) InTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

// memAccess answers by a table of user -> error; a missing user may use the assistant.
type memAccess map[string]error

func (a memAccess) Authorize(_ context.Context, userID, _ string) error { return a[userID] }

type memCompiles map[string]domain.CompileError

func (c memCompiles) FirstError(_ context.Context, projectID, compileID string) (domain.CompileError, error) {
	if projectID != project {
		return domain.CompileError{}, domain.ErrNotFound
	}
	e, ok := c[compileID]
	if !ok {
		return domain.CompileError{}, domain.ErrNotFound
	}
	if e.Message == "" {
		return domain.CompileError{}, domain.ErrNoError
	}
	return e, nil
}

// memDocuments is the project's files: path -> text, and its main file's path.
type memDocuments struct {
	main  string
	files map[string]string
}

func (d *memDocuments) MainText(context.Context, string) (string, string, error) {
	text, ok := d.files[d.main]
	if !ok {
		return "", "", domain.ErrMainFileMissing
	}
	return d.main, text, nil
}

func (d *memDocuments) TextFileExists(_ context.Context, _, path string) (bool, error) {
	_, ok := d.files[path]
	return ok, nil
}

// fakeModel records every prompt and answers with answer, or err; with wait it answers only
// when the context ends, as a model that does not answer in time.
type fakeModel struct {
	mu      sync.Mutex
	prompts []domain.Prompt
	answer  string
	err     error
	wait    bool
}

func (f *fakeModel) Complete(ctx context.Context, p domain.Prompt) (string, error) {
	f.mu.Lock()
	f.prompts = append(f.prompts, p)
	answer, err, wait := f.answer, f.err, f.wait
	f.mu.Unlock()
	if wait {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return answer, err
}

func (f *fakeModel) calls() []domain.Prompt {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.Prompt(nil), f.prompts...)
}
