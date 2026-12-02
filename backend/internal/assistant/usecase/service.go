// Package usecase holds the writing assistant's logic (AI-7.1, AI-7.2, AI-8.1 to AI-8.6,
// NFR-9.2, NFR-10.2; slice 26, docs/decisions.md 2026-12-01). Every request runs the same
// steps: the project role, whether a model is configured, the user's consent, the input the
// server builds itself, the daily limit (counted before the model is called), the model
// call under a deadline, and the checks of its answer. The log keeps the kind, the model,
// the timing and the outcome, never a text.
package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
)

// Defaults.
const (
	// DefaultDailyLimit is how many requests a user may make a day (AI-8.5).
	DefaultDailyLimit = 30
	// DefaultDeadline bounds a whole model call, its one retry included: AI-7.1 asks for an
	// answer within 15 seconds, and the API's write timeout is 15 s.
	DefaultDeadline = 13 * time.Second
	// DefaultMaxOutputTokens caps an answer.
	DefaultMaxOutputTokens = 700
)

// dhaka is the time zone of the daily limit. Bangladesh keeps UTC+6 all year (no daylight
// saving time since 2009), so a fixed zone needs no time zone database in the image.
var dhaka = time.FixedZone("Asia/Dhaka", 6*60*60)

// Config holds the settings. Provider and Model name the language model; both are empty
// when none is configured.
type Config struct {
	Provider         string
	Model            string
	DailyLimit       int
	DraftInputTokens int
	MaxOutputTokens  int
	Deadline         time.Duration
}

// Deps is what the Service needs. Model is nil when no language model is configured: then
// the assistant answers ErrUnavailable and nothing else changes (NFR-10.2).
type Deps struct {
	Store     domain.Store
	Tx        domain.Transactor
	Access    domain.Access
	Compiles  domain.Compiles
	Documents domain.Documents
	Model     domain.Model
	Logger    *slog.Logger
	Now       func() time.Time
	Config    Config
}

// Service runs the assistant.
type Service struct {
	d Deps
	// notice and noticeVersion are the rendered notice and its hash (AI-8.3).
	notice, noticeVersion string
}

// New returns a Service.
func New(d Deps) *Service {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	c := &d.Config
	if c.DailyLimit <= 0 {
		c.DailyLimit = DefaultDailyLimit
	}
	if c.DraftInputTokens <= 0 {
		c.DraftInputTokens = DefaultDraftInputTokens
	}
	if c.MaxOutputTokens <= 0 {
		c.MaxOutputTokens = DefaultMaxOutputTokens
	}
	if c.Deadline <= 0 {
		c.Deadline = DefaultDeadline
	}
	if d.Model == nil || c.Provider == "" || c.Model == "" {
		d.Model, c.Provider, c.Model = nil, "", ""
	}
	notice := Notice(c.Provider, c.DailyLimit)
	return &Service{d: d, notice: notice, noticeVersion: NoticeVersion(notice)}
}

func (s *Service) available() bool { return s.d.Model != nil }

// consented reports whether c agrees to the notice as it reads now: its hash covers the
// wording, the provider and the daily limit.
func (s *Service) consented(c domain.Consent) bool {
	return c.AcceptedAt != nil && c.Version == s.noticeVersion && s.available()
}

// day is the start of the user's day at now and the start of the next (AI-8.5).
func day(now time.Time) (time.Time, time.Time) {
	t := now.In(dhaka)
	start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, dhaka)
	return start, start.AddDate(0, 0, 1)
}

// ConsentStatus is the user's consent and the current notice (AI-8.3).
func (s *Service) ConsentStatus(ctx context.Context, userID string) (domain.ConsentStatus, error) {
	c, err := s.d.Store.Consent(ctx, userID)
	if err != nil {
		return domain.ConsentStatus{}, err
	}
	out := domain.ConsentStatus{
		Accepted: s.consented(c), NoticeVersion: s.noticeVersion, Available: s.available(),
		Provider: s.d.Config.Provider, Notice: s.notice,
	}
	if out.Accepted {
		out.AcceptedAt = c.AcceptedAt
	}
	return out, nil
}

// AcceptConsent records that the user accepted the notice whose hash is version (AI-8.3).
// ErrUnavailable without a model (nothing to agree to), ErrNoticeChanged when the notice
// reads differently now (another provider, limit or wording).
func (s *Service) AcceptConsent(ctx context.Context, userID, version string) (domain.ConsentStatus, error) {
	if !s.available() {
		return domain.ConsentStatus{}, domain.ErrUnavailable
	}
	if version != s.noticeVersion {
		return domain.ConsentStatus{}, domain.ErrNoticeChanged
	}
	if err := s.d.Store.AcceptConsent(ctx, userID, s.noticeVersion, s.d.Config.Provider); err != nil {
		return domain.ConsentStatus{}, err
	}
	return s.ConsentStatus(ctx, userID)
}

// WithdrawConsent forgets the user's agreement; the next use asks again.
func (s *Service) WithdrawConsent(ctx context.Context, userID string) error {
	return s.d.Store.WithdrawConsent(ctx, userID)
}

// Usage is the user's requests today (AI-8.5).
func (s *Service) Usage(ctx context.Context, userID string) (domain.Usage, error) {
	c, err := s.d.Store.Consent(ctx, userID)
	if err != nil {
		return domain.Usage{}, err
	}
	start, next := day(s.d.Now())
	used, err := s.d.Store.CountSince(ctx, userID, start)
	if err != nil {
		return domain.Usage{}, err
	}
	limit := s.d.Config.DailyLimit
	return domain.Usage{
		Available: s.available(), Consented: s.consented(c), Limit: limit,
		Used: used, Remaining: max(0, limit-used), ResetsAt: next,
	}, nil
}

// allowed runs the checks every model request starts with: the project role, a configured
// model, the user's consent.
func (s *Service) allowed(ctx context.Context, userID, projectID string) error {
	if err := s.d.Access.Authorize(ctx, userID, projectID); err != nil {
		return err
	}
	if !s.available() {
		return domain.ErrUnavailable
	}
	c, err := s.d.Store.Consent(ctx, userID)
	if err != nil {
		return err
	}
	if !s.consented(c) {
		return domain.ErrConsentRequired
	}
	return nil
}

// reserve logs a pending request when the user is under the daily limit; *domain.LimitError
// otherwise. One user's reservations take turns, so the limit holds under concurrent requests.
func (s *Service) reserve(ctx context.Context, userID, projectID string, kind domain.Kind) (string, error) {
	now := s.d.Now()
	start, next := day(now)
	var id string
	err := s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.LockUser(ctx, userID); err != nil {
			return err
		}
		used, err := s.d.Store.CountSince(ctx, userID, start)
		if err != nil {
			return err
		}
		if used >= s.d.Config.DailyLimit {
			return &domain.LimitError{ResetsAt: next}
		}
		id, err = s.d.Store.InsertRequest(ctx, domain.NewRequest{
			UserID: userID, ProjectID: projectID, Kind: kind,
			Provider: s.d.Config.Provider, Model: s.d.Config.Model, At: now,
		})
		return err
	})
	return id, err
}

// call sends p to the model under the deadline and records how the request ended. A failure
// or a timeout is ErrUnavailable and the request does not count. Neither the prompt nor the
// answer is logged (docs/decisions.md 2026-12-01).
// ok reads the answer and reports whether it holds something to show.
func (s *Service) call(ctx context.Context, id string, kind domain.Kind, p domain.Prompt, ok func(string) bool) error {
	p.MaxTokens = s.d.Config.MaxOutputTokens
	started := s.d.Now()
	callCtx, cancel := context.WithTimeout(ctx, s.d.Config.Deadline)
	answer, err := s.d.Model.Complete(callCtx, p)
	cancel()
	latency := s.d.Now().Sub(started)
	status := domain.RequestSucceeded
	if err == nil && !ok(answer) {
		err = errors.New("assistant: the model's answer was empty")
	}
	if err != nil {
		status = domain.RequestFailed
	}
	// The request may have been cancelled by the client; the log is still finished, or a
	// pending row would count against the user all day.
	if ferr := s.d.Store.FinishRequest(context.WithoutCancel(ctx), id, status, latency); ferr != nil {
		s.d.Logger.ErrorContext(ctx, "assistant request not finished", slog.String("request_id", id), slog.Any("error", ferr))
	}
	s.d.Logger.InfoContext(ctx, "assistant request", slog.String("request_id", id), slog.String("kind", string(kind)),
		slog.String("status", string(status)), slog.Int64("latency_ms", latency.Milliseconds()), slog.String("model", s.d.Config.Model))
	if err != nil {
		s.d.Logger.WarnContext(ctx, "assistant model failed", slog.String("request_id", id), slog.Any("error", err))
		return domain.ErrUnavailable
	}
	return nil
}

// Explain explains the first error of a finished compile of the project and suggests a fix
// (AI-7.1, AI-7.2). The model gets only the error message and, when the error names a line of
// a project file, the file name and the 20 lines around it as the compile read them. Errors,
// in order: the access errors, ErrUnavailable (no model), ErrConsentRequired; ErrNotFound for
// a compile not in the project, ErrNoError, ErrNoContext; *domain.LimitError; ErrUnavailable
// when the model fails or is late.
func (s *Service) Explain(ctx context.Context, userID, projectID, compileID string) (domain.Explanation, error) {
	if err := s.allowed(ctx, userID, projectID); err != nil {
		return domain.Explanation{}, err
	}
	e, err := s.d.Compiles.FirstError(ctx, projectID, compileID)
	if err != nil {
		return domain.Explanation{}, err
	}
	if e.File != nil && e.Line != nil && e.Context == nil {
		return domain.Explanation{}, domain.ErrNoContext
	}
	if e.File == nil || e.Line == nil {
		e.Context = nil // only the message is sent
	}
	id, err := s.reserve(ctx, userID, projectID, domain.KindExplainError)
	if err != nil {
		return domain.Explanation{}, err
	}
	var text string
	var fix *modelFix
	err = s.call(ctx, id, domain.KindExplainError, domain.Prompt{System: explainSystem, User: explainUser(e), JSON: true},
		func(answer string) bool {
			text, fix = parseExplanation(answer)
			return text != ""
		})
	if err != nil {
		return domain.Explanation{}, err
	}
	out := domain.Explanation{RequestID: id, Text: text, Model: s.d.Config.Model, Label: domain.Label}
	if f := validFix(fix, e.Context); f != nil {
		// The file may have been deleted or renamed since the compile.
		exists, err := s.d.Documents.TextFileExists(ctx, projectID, f.File)
		if err != nil {
			s.d.Logger.WarnContext(ctx, "assistant fix not checked", slog.Any("error", err))
		}
		if exists {
			out.Fix = f
		}
	}
	return out, nil
}

// Draft drafts a title, an abstract or keywords from the project's main file (AI-8.1) and
// returns it without writing it anywhere (AI-8.2). The model gets the main file only, as
// PrepareDocument leaves it. Errors as Explain, with ErrMainFileMissing and ErrDocumentEmpty
// in place of the compile's.
func (s *Service) Draft(ctx context.Context, userID, projectID string, kind domain.DraftKind) (domain.Draft, error) {
	logKind, ok := kind.Kind()
	if !ok {
		return domain.Draft{}, errors.New("assistant: unknown draft kind")
	}
	if err := s.allowed(ctx, userID, projectID); err != nil {
		return domain.Draft{}, err
	}
	_, text, err := s.d.Documents.MainText(ctx, projectID)
	if err != nil {
		return domain.Draft{}, err
	}
	doc := PrepareDocument(text, s.d.Config.DraftInputTokens)
	if doc == "" {
		return domain.Draft{}, domain.ErrDocumentEmpty
	}
	id, err := s.reserve(ctx, userID, projectID, logKind)
	if err != nil {
		return domain.Draft{}, err
	}
	out := domain.Draft{RequestID: id, Kind: kind, Model: s.d.Config.Model, Label: domain.Label}
	err = s.call(ctx, id, logKind, domain.Prompt{System: draftCommon + "\n" + draftTask[kind], User: draftUser(doc)},
		func(answer string) bool {
			switch kind {
			case domain.DraftTitle:
				out.Text = CleanTitle(answer)
			case domain.DraftAbstract:
				out.Text = CleanText(answer, MaxAbstractChars)
			case domain.DraftKeywords:
				out.Keywords = CleanKeywords(answer)
				return len(out.Keywords) > 0
			}
			return out.Text != ""
		})
	if err != nil {
		return domain.Draft{}, err
	}
	return out, nil
}

// RecordOutcome records what the user did with a suggestion (AI-8.6): the outcome only.
// ErrNotFound unless the request is the user's and the model answered it;
// ErrOutcomeRecorded the second time.
func (s *Service) RecordOutcome(ctx context.Context, userID, requestID string, o domain.Outcome) error {
	if !o.Valid() {
		return errors.New("assistant: unknown outcome")
	}
	return s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		status, has, err := s.d.Store.RequestOutcome(ctx, requestID, userID)
		if err != nil {
			return err
		}
		if status != domain.RequestSucceeded {
			return domain.ErrNotFound
		}
		if has {
			return domain.ErrOutcomeRecorded
		}
		return s.d.Store.SetOutcome(ctx, requestID, o)
	})
}
