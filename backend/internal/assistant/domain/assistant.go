// Package domain holds the writing assistant's entities and the interfaces its usecase needs
// (AI-7.1, AI-7.2, AI-8.1 to AI-8.6, NFR-9.2, NFR-10.2; slice 26). The assistant explains the
// first error of a compile and drafts a title, an abstract or keywords from the main file,
// with an outside language model behind the Model interface. Only the usecase builds what is
// sent; the client never sends project text.
package domain

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Kind is the kind of an assistant request; the values match the assistant_kind enum.
type Kind string

// Kinds.
const (
	KindExplainError  Kind = "explain_error"
	KindDraftTitle    Kind = "draft_title"
	KindDraftAbstract Kind = "draft_abstract"
	KindDraftKeywords Kind = "draft_keywords"
)

// DraftKind is what a draft is of (AI-8.1).
type DraftKind string

// Draft kinds.
const (
	DraftTitle    DraftKind = "title"
	DraftAbstract DraftKind = "abstract"
	DraftKeywords DraftKind = "keywords"
)

// Kind is the request kind a draft of k is logged as; false for an unknown draft kind.
func (k DraftKind) Kind() (Kind, bool) {
	switch k {
	case DraftTitle:
		return KindDraftTitle, true
	case DraftAbstract:
		return KindDraftAbstract, true
	case DraftKeywords:
		return KindDraftKeywords, true
	}
	return "", false
}

// Outcome is what the user did with a suggestion (AI-8.6).
type Outcome string

// Outcomes.
const (
	OutcomeAccepted Outcome = "accepted"
	OutcomeEdited   Outcome = "edited"
	OutcomeRejected Outcome = "rejected"
)

// Valid reports whether o is one of the outcomes.
func (o Outcome) Valid() bool {
	return o == OutcomeAccepted || o == OutcomeEdited || o == OutcomeRejected
}

// Label is shown beside every assistant output (AI-8.4).
const Label = "AI-generated"

// Consent is what a user agreed to (AI-8.3): nil AcceptedAt when nothing.
type Consent struct {
	AcceptedAt *time.Time
	Version    string // hash of the notice text agreed to
	Provider   string
}

// ValidNoticeVersion reports whether v has the shape of a notice version: 32 lowercase
// hexadecimal digits (the first 16 bytes of the notice's SHA-256).
func ValidNoticeVersion(v string) bool {
	if len(v) != 32 {
		return false
	}
	for _, r := range v {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// ConsentStatus is the consent as the user sees it, with the current notice.
type ConsentStatus struct {
	Accepted      bool
	AcceptedAt    *time.Time
	NoticeVersion string // hash of Notice: changes whenever its text does
	Available     bool
	Provider      string // "" when no model is configured
	Notice        string
}

// Usage is a user's requests today (AI-8.5).
type Usage struct {
	Available bool
	Consented bool
	Limit     int
	Used      int
	Remaining int
	ResetsAt  time.Time
}

// Prompt is what is sent to the model. JSON asks for one JSON object as the answer.
type Prompt struct {
	System    string
	User      string
	MaxTokens int
	JSON      bool
}

// Model is the outside language model (docs/decisions.md 2026-12-01). It returns the answer
// text; an error never holds the prompt or the answer.
type Model interface {
	Complete(ctx context.Context, p Prompt) (string, error)
}

// NewRequest is a request to log before the model is called.
type NewRequest struct {
	UserID    string
	ProjectID string
	Kind      Kind
	Provider  string
	Model     string
	At        time.Time
}

// RequestStatus is a logged request's state.
type RequestStatus string

// Request states.
const (
	RequestPending   RequestStatus = "pending"
	RequestSucceeded RequestStatus = "succeeded"
	RequestFailed    RequestStatus = "failed"
)

// Store keeps consents and the request log. It never stores the text of a request or of an
// answer (AI-8.6). Every method runs on the transaction the context carries, if any.
type Store interface {
	Consent(ctx context.Context, userID string) (Consent, error)
	AcceptConsent(ctx context.Context, userID, version, provider string) error
	WithdrawConsent(ctx context.Context, userID string) error
	// LockUser serialises one user's reservations until the transaction ends.
	LockUser(ctx context.Context, userID string) error
	// CountSince counts the user's requests since since that did not fail.
	CountSince(ctx context.Context, userID string, since time.Time) (int, error)
	InsertRequest(ctx context.Context, r NewRequest) (string, error)
	// FinishRequest records how a pending request ended.
	FinishRequest(ctx context.Context, id string, status RequestStatus, latency time.Duration) error
	// RequestOutcome locks the user's request and reads its status and whether it has an
	// outcome; ErrNotFound when the user has no such request.
	RequestOutcome(ctx context.Context, id, userID string) (RequestStatus, bool, error)
	SetOutcome(ctx context.Context, id string, o Outcome) error
}

// Transactor runs fn in one transaction.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// Access asks the project module whether the user may use the assistant in the project now
// (SRS 2.3, "Compile, use the assistant, edit the abstract": editor and owner). Errors:
// ErrNotFound for a non-member, ErrForbidden for a viewer, *SuspendedError.
type Access interface {
	Authorize(ctx context.Context, userID, projectID string) error
}

// ErrorContext is the window of a file around a compile error, as the compile read it:
// Lines[0] is line StartLine. Cut lists lines that were cut short.
type ErrorContext struct {
	File      string
	Line      int
	StartLine int
	Lines     []string
	Cut       []int
}

// CompileError is the first error of a finished compile (AI-7.1).
type CompileError struct {
	Message string
	File    *string
	Line    *int
	Context *ErrorContext // nil when the lines were not kept
}

// Compiles reads compiles from the compile module. FirstError: ErrNotFound when the project
// has no such compile, ErrNoError when it is not finished or has no error.
type Compiles interface {
	FirstError(ctx context.Context, projectID, compileID string) (CompileError, error)
}

// Documents reads project files from the project module, as last saved.
type Documents interface {
	// MainText is the main file's path and text; ErrMainFileMissing when there is none.
	MainText(ctx context.Context, projectID string) (string, string, error)
	// TextFileExists reports whether the project has a text file at path.
	TextFileExists(ctx context.Context, projectID, path string) (bool, error)
}

// Explanation is an explained compile error (AI-7.1).
type Explanation struct {
	RequestID string
	Text      string
	Fix       *Fix
	Model     string
	Label     string
}

// Fix replaces lines FromLine to ToLine of File with Replacement; Original is the text of
// those lines as the compile read them (AI-7.3: the client applies it only on request).
type Fix struct {
	File        string
	FromLine    int
	ToLine      int
	Original    string
	Replacement string
}

// Draft is a drafted title, abstract or keyword list (AI-8.1). Text for a title or an
// abstract, Keywords for keywords.
type Draft struct {
	RequestID string
	Kind      DraftKind
	Text      string
	Keywords  []string
	Model     string
	Label     string
}

// Errors.
var (
	// ErrNotFound covers a project the caller may not see, a compile not in it, and a
	// request that is not the caller's or that the model did not answer.
	ErrNotFound = errors.New("assistant: not found")
	// ErrCompileNotFound: the project has no such compile (kept compiles only). It is an
	// ErrNotFound.
	ErrCompileNotFound = fmt.Errorf("%w: compile", ErrNotFound)
	// ErrForbidden refuses a viewer.
	ErrForbidden = errors.New("assistant: forbidden")
	// ErrConsentRequired: the user has not accepted the current notice (AI-8.3).
	ErrConsentRequired = errors.New("assistant: consent required")
	// ErrNoticeChanged refuses a consent to another notice version than the current.
	ErrNoticeChanged = errors.New("assistant: the notice has changed")
	// ErrUnavailable: no model is configured, or it failed or did not answer in time
	// (NFR-10.2). The request does not count.
	ErrUnavailable = errors.New("assistant: unavailable")
	// ErrNoError: the compile is not finished or has no error to explain.
	ErrNoError = errors.New("assistant: no error to explain")
	// ErrNoContext: the lines around the error were not kept.
	ErrNoContext = errors.New("assistant: error context unavailable")
	// ErrMainFileMissing: the project's main file does not exist.
	ErrMainFileMissing = errors.New("assistant: main file missing")
	// ErrDocumentEmpty: the main file has no text once comments and the preamble are gone.
	ErrDocumentEmpty = errors.New("assistant: document empty")
	// ErrOutcomeRecorded: the request already has an outcome.
	ErrOutcomeRecorded = errors.New("assistant: outcome recorded")
)

// LimitError refuses a request over the daily limit (AI-8.5).
type LimitError struct {
	ResetsAt time.Time
}

func (e *LimitError) Error() string { return "assistant: daily limit reached" }

// SuspendedError refuses a suspended account.
type SuspendedError struct {
	Reason *string
	Until  *time.Time
}

func (e *SuspendedError) Error() string { return "assistant: account suspended" }
