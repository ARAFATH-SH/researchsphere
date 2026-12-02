// Package http implements the writing assistant's operations of docs/openapi.yaml (AI-7.1,
// AI-7.2, AI-8.1 to AI-8.6). cmd/api checks the platform action before a request reaches
// these handlers; the usecase checks the project role, the consent and the daily limit.
package http

import (
	"context"
	"errors"
	"math"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/api/gen"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/httpx"
)

// Error codes of the assistant operations.
const (
	CodeConsentRequired    = "consent_required"
	CodeNoticeChanged      = "notice_changed"
	CodeUnavailable        = "assistant_unavailable"
	CodeLimitReached       = "assistant_limit_reached"
	CodeNoErrorToExplain   = "no_error_to_explain"
	CodeContextUnavailable = "error_context_unavailable"
	CodeMainFileMissing    = "main_file_missing"
	CodeDocumentEmpty      = "document_empty"
	CodeOutcomeRecorded    = "outcome_recorded"
	CodeAccountSuspended   = "account_suspended"
)

// Service is what the handlers need from the usecase.
type Service interface {
	ConsentStatus(ctx context.Context, userID string) (domain.ConsentStatus, error)
	AcceptConsent(ctx context.Context, userID, version string) (domain.ConsentStatus, error)
	WithdrawConsent(ctx context.Context, userID string) error
	Usage(ctx context.Context, userID string) (domain.Usage, error)
	Explain(ctx context.Context, userID, projectID, compileID string) (domain.Explanation, error)
	Draft(ctx context.Context, userID, projectID string, kind domain.DraftKind) (domain.Draft, error)
	RecordOutcome(ctx context.Context, userID, requestID string, o domain.Outcome) error
}

// Handler serves the assistant operations.
type Handler struct {
	svc Service
	now func() time.Time
}

// NewHandler returns a Handler.
func NewHandler(svc Service) *Handler { return &Handler{svc: svc, now: time.Now} }

var (
	unauthenticated = gen.UnauthorizedJSONResponse{Code: httpx.CodeUnauthenticated, Message: "Log in to continue."}
	projectNotFound = gen.NotFoundJSONResponse{Code: httpx.CodeNotFound, Message: "This project does not exist."}
	compileNotFound = gen.NotFoundJSONResponse{Code: httpx.CodeNotFound, Message: "This compile does not exist."}
	requestNotFound = gen.NotFoundJSONResponse{Code: httpx.CodeNotFound, Message: "This assistant request does not exist."}
	unavailable     = gen.AssistantUnavailableJSONResponse{Code: CodeUnavailable,
		Message: "The writing assistant is not available right now. Everything else keeps working; try again later."}
	consentRequired = gen.AssistantForbiddenJSONResponse{Code: CodeConsentRequired,
		Message: "Read and accept the assistant notice before you use it."}
	forbidden = gen.AssistantForbiddenJSONResponse{Code: httpx.CodeForbidden, Message: "You do not have permission to do this."}
)

func fieldError(field string) gen.BadSyncRequestJSONResponse {
	f := field
	return gen.BadSyncRequestJSONResponse{Code: httpx.CodeBadRequest, Message: "This field is not valid.", Field: &f}
}

func consentBody(c domain.ConsentStatus) gen.AssistantConsent {
	out := gen.AssistantConsent{Accepted: c.Accepted, AcceptedAt: c.AcceptedAt, NoticeVersion: c.NoticeVersion,
		Available: c.Available, Notice: c.Notice}
	if c.Provider != "" {
		p := c.Provider
		out.Provider = &p
	}
	return out
}

// GetAssistantConsent returns the caller's consent and the notice (AI-8.3).
func (h *Handler) GetAssistantConsent(ctx context.Context, _ gen.GetAssistantConsentRequestObject) (gen.GetAssistantConsentResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.GetAssistantConsent401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	c, err := h.svc.ConsentStatus(ctx, id)
	if err != nil {
		return nil, err
	}
	return gen.GetAssistantConsent200JSONResponse(consentBody(c)), nil
}

// AcceptAssistantConsent records the caller's agreement (AI-8.3).
func (h *Handler) AcceptAssistantConsent(ctx context.Context, req gen.AcceptAssistantConsentRequestObject) (gen.AcceptAssistantConsentResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.AcceptAssistantConsent401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil || !domain.ValidNoticeVersion(req.Body.NoticeVersion) {
		return gen.AcceptAssistantConsent400JSONResponse{BadSyncRequestJSONResponse: fieldError("noticeVersion")}, nil
	}
	c, err := h.svc.AcceptConsent(ctx, id, req.Body.NoticeVersion)
	switch {
	case errors.Is(err, domain.ErrNoticeChanged):
		return gen.AcceptAssistantConsent409JSONResponse{Code: CodeNoticeChanged, Message: "The notice has changed. Read it again."}, nil
	case errors.Is(err, domain.ErrUnavailable):
		return gen.AcceptAssistantConsent503JSONResponse{AssistantUnavailableJSONResponse: unavailable}, nil
	case err != nil:
		return nil, err
	}
	return gen.AcceptAssistantConsent200JSONResponse(consentBody(c)), nil
}

// WithdrawAssistantConsent withdraws the caller's agreement (AI-8.3).
func (h *Handler) WithdrawAssistantConsent(ctx context.Context, _ gen.WithdrawAssistantConsentRequestObject) (gen.WithdrawAssistantConsentResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.WithdrawAssistantConsent401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if err := h.svc.WithdrawConsent(ctx, id); err != nil {
		return nil, err
	}
	return gen.WithdrawAssistantConsent204Response{}, nil
}

// GetAssistantStatus returns the caller's requests today (AI-8.5).
func (h *Handler) GetAssistantStatus(ctx context.Context, _ gen.GetAssistantStatusRequestObject) (gen.GetAssistantStatusResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.GetAssistantStatus401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	u, err := h.svc.Usage(ctx, id)
	if err != nil {
		return nil, err
	}
	return gen.GetAssistantStatus200JSONResponse{Available: u.Available, Consented: u.Consented, Limit: u.Limit,
		Used: u.Used, Remaining: u.Remaining, ResetsAt: u.ResetsAt}, nil
}

func (h *Handler) limit(l *domain.LimitError) gen.AssistantLimitReachedJSONResponse {
	wait := max(1, int(math.Ceil(l.ResetsAt.Sub(h.now()).Seconds())))
	return gen.AssistantLimitReachedJSONResponse{
		Body: gen.AssistantLimitError{Code: CodeLimitReached, ResetsAt: l.ResetsAt,
			Message: "You have used the assistant 30 times today. It resets at midnight (Bangladesh time)."},
		Headers: gen.AssistantLimitReachedResponseHeaders{RetryAfter: wait},
	}
}

func suspendedBody(s *domain.SuspendedError) gen.AssistantForbiddenJSONResponse {
	return gen.AssistantForbiddenJSONResponse{Code: CodeAccountSuspended, Message: "This account is suspended. Contact support.",
		Reason: s.Reason, Until: s.Until}
}

// ExplainCompileError explains the first error of a compile (AI-7.1, AI-7.2).
func (h *Handler) ExplainCompileError(ctx context.Context, req gen.ExplainCompileErrorRequestObject) (gen.ExplainCompileErrorResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.ExplainCompileError401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	e, err := h.svc.Explain(ctx, id, req.ProjectId, req.CompileId)
	var (
		limited   *domain.LimitError
		suspended *domain.SuspendedError
	)
	switch {
	case errors.As(err, &suspended):
		return gen.ExplainCompileError403JSONResponse{AssistantForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrForbidden):
		return gen.ExplainCompileError403JSONResponse{AssistantForbiddenJSONResponse: forbidden}, nil
	case errors.Is(err, domain.ErrConsentRequired):
		return gen.ExplainCompileError403JSONResponse{AssistantForbiddenJSONResponse: consentRequired}, nil
	case errors.Is(err, domain.ErrCompileNotFound):
		return gen.ExplainCompileError404JSONResponse{NotFoundJSONResponse: compileNotFound}, nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.ExplainCompileError404JSONResponse{NotFoundJSONResponse: projectNotFound}, nil
	case errors.Is(err, domain.ErrNoError):
		return gen.ExplainCompileError409JSONResponse{Code: CodeNoErrorToExplain, Message: "This compile has no error to explain."}, nil
	case errors.Is(err, domain.ErrNoContext):
		return gen.ExplainCompileError409JSONResponse{Code: CodeContextUnavailable,
			Message: "The lines around this error were not kept. Compile again, then ask."}, nil
	case errors.As(err, &limited):
		return gen.ExplainCompileError429JSONResponse{AssistantLimitReachedJSONResponse: h.limit(limited)}, nil
	case errors.Is(err, domain.ErrUnavailable):
		return gen.ExplainCompileError503JSONResponse{AssistantUnavailableJSONResponse: unavailable}, nil
	case err != nil:
		return nil, err
	}
	reqID, err := uuidOf(e.RequestID)
	if err != nil {
		return nil, err
	}
	out := gen.ExplainCompileError200JSONResponse{RequestId: reqID, Explanation: e.Text, Label: gen.AssistantLabel(e.Label), Model: e.Model}
	if f := e.Fix; f != nil {
		out.SuggestedFix = &gen.AssistantFix{File: f.File, FromLine: f.FromLine, ToLine: f.ToLine, Original: f.Original, Replacement: f.Replacement}
	}
	return out, nil
}

// DraftProjectText drafts a title, an abstract or keywords (AI-8.1, AI-8.2).
func (h *Handler) DraftProjectText(ctx context.Context, req gen.DraftProjectTextRequestObject) (gen.DraftProjectTextResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.DraftProjectText401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil || !req.Body.Kind.Valid() {
		return gen.DraftProjectText400JSONResponse{BadSyncRequestJSONResponse: fieldError("kind")}, nil
	}
	d, err := h.svc.Draft(ctx, id, req.ProjectId, domain.DraftKind(req.Body.Kind))
	var (
		limited   *domain.LimitError
		suspended *domain.SuspendedError
	)
	switch {
	case errors.As(err, &suspended):
		return gen.DraftProjectText403JSONResponse{AssistantForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrForbidden):
		return gen.DraftProjectText403JSONResponse{AssistantForbiddenJSONResponse: forbidden}, nil
	case errors.Is(err, domain.ErrConsentRequired):
		return gen.DraftProjectText403JSONResponse{AssistantForbiddenJSONResponse: consentRequired}, nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.DraftProjectText404JSONResponse{NotFoundJSONResponse: projectNotFound}, nil
	case errors.Is(err, domain.ErrMainFileMissing):
		return gen.DraftProjectText409JSONResponse{Code: CodeMainFileMissing,
			Message: "The main file does not exist. Create it, or choose another main file."}, nil
	case errors.Is(err, domain.ErrDocumentEmpty):
		return gen.DraftProjectText409JSONResponse{Code: CodeDocumentEmpty, Message: "The main file has no text to draft from yet."}, nil
	case errors.As(err, &limited):
		return gen.DraftProjectText429JSONResponse{AssistantLimitReachedJSONResponse: h.limit(limited)}, nil
	case errors.Is(err, domain.ErrUnavailable):
		return gen.DraftProjectText503JSONResponse{AssistantUnavailableJSONResponse: unavailable}, nil
	case err != nil:
		return nil, err
	}
	reqID, err := uuidOf(d.RequestID)
	if err != nil {
		return nil, err
	}
	out := gen.DraftProjectText200JSONResponse{RequestId: reqID, Kind: gen.AssistantDraftKind(d.Kind), Label: gen.AssistantLabel(d.Label), Model: d.Model}
	if d.Kind == domain.DraftKeywords {
		k := d.Keywords
		out.Keywords = &k
	} else {
		t := d.Text
		out.Text = &t
	}
	return out, nil
}

// RecordAssistantOutcome records what the user did with a suggestion (AI-8.6).
func (h *Handler) RecordAssistantOutcome(ctx context.Context, req gen.RecordAssistantOutcomeRequestObject) (gen.RecordAssistantOutcomeResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.RecordAssistantOutcome401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil || !domain.Outcome(req.Body.Outcome).Valid() {
		return gen.RecordAssistantOutcome400JSONResponse{BadSyncRequestJSONResponse: fieldError("outcome")}, nil
	}
	err := h.svc.RecordOutcome(ctx, id, req.RequestId, domain.Outcome(req.Body.Outcome))
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return gen.RecordAssistantOutcome404JSONResponse{NotFoundJSONResponse: requestNotFound}, nil
	case errors.Is(err, domain.ErrOutcomeRecorded):
		return gen.RecordAssistantOutcome409JSONResponse{Code: CodeOutcomeRecorded, Message: "This suggestion already has an outcome."}, nil
	case err != nil:
		return nil, err
	}
	return gen.RecordAssistantOutcome204Response{}, nil
}

func uuidOf(s string) (openapi_types.UUID, error) {
	var u openapi_types.UUID
	err := u.UnmarshalText([]byte(s))
	return u, err
}
