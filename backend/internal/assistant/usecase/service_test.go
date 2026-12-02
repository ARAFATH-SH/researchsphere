package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
)

const (
	project  = "p1"
	editor   = "u-editor"
	owner    = "u-owner"
	viewer   = "u-viewer"
	outside  = "u-outside"
	frozen   = "u-suspended"
	provider = "Test Provider"
	model    = "test-model-1"

	compileWithContext = "c-context"
	compileNoFile      = "c-nofile"
	compileLost        = "c-lost"
	compileClean       = "c-clean"

	// secretMarker is text that exists in the project but must never reach the model.
	secretMarker = "SECRET-OTHER-FILE-7f3a"
)

type env struct {
	store *memStore
	model *fakeModel
	docs  *memDocuments
	svc   *Service
	now   time.Time
	logs  *bytes.Buffer
}

// window is lines 31 to 50 of main.tex, the error on line 41.
func window() *domain.ErrorContext {
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("text of line %d", 31+i)
	}
	lines[10] = `\begin{itemize} \item one \end{itemiz}`
	return &domain.ErrorContext{File: "main.tex", Line: 41, StartLine: 31, Lines: lines}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{model: &fakeModel{answer: `{"explanation": "The environment name is misspelled.", "fix": {"fromLine": 41, "toLine": 41, "replacement": "\\begin{itemize} \\item one \\end{itemize}"}}`},
		now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), logs: &bytes.Buffer{}}
	e.store = newMemStore(func() time.Time { return e.now })
	file, line := "main.tex", 41
	e.docs = &memDocuments{main: "main.tex", files: map[string]string{
		"main.tex":     "\\documentclass{article}\n% preamble comment\n\\begin{document}\nHello world.\n\\end{document}\n",
		"appendix.tex": secretMarker,
	}}
	e.svc = New(Deps{
		Store: e.store, Tx: noTx{},
		Access: memAccess{viewer: domain.ErrForbidden, outside: domain.ErrNotFound, frozen: &domain.SuspendedError{}},
		Compiles: memCompiles{
			compileWithContext: {Message: "Environment itemiz undefined.", File: &file, Line: &line, Context: window()},
			compileNoFile:      {Message: "Emergency stop."},
			compileLost:        {Message: "Undefined control sequence.", File: &file, Line: &line},
			compileClean:       {},
		},
		Documents: e.docs, Model: e.model,
		Logger: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Now:    func() time.Time { return e.now },
		Config: Config{Provider: provider, Model: model, Deadline: 200 * time.Millisecond},
	})
	for _, u := range []string{editor, owner, viewer, outside, frozen} {
		if _, err := e.svc.AcceptConsent(t.Context(), u, e.svc.noticeVersion); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// SRS 2.3, "Compile, use the assistant, edit the abstract": editors and the owner only.
func TestEditorsOnly(t *testing.T) {
	e := newEnv(t)
	var suspended *domain.SuspendedError
	tests := []struct {
		user  string
		check func(error) bool
	}{
		{editor, func(err error) bool { return err == nil }},
		{owner, func(err error) bool { return err == nil }},
		{viewer, func(err error) bool { return errors.Is(err, domain.ErrForbidden) }},
		{outside, func(err error) bool { return errors.Is(err, domain.ErrNotFound) }},
		{frozen, func(err error) bool { return errors.As(err, &suspended) }},
	}
	for _, tt := range tests {
		_, err := e.svc.Explain(t.Context(), tt.user, project, compileWithContext)
		if !tt.check(err) {
			t.Errorf("explain as %s: %v", tt.user, err)
		}
		_, err = e.svc.Draft(t.Context(), tt.user, project, domain.DraftTitle)
		if !tt.check(err) {
			t.Errorf("draft as %s: %v", tt.user, err)
		}
	}
	if n := len(e.model.calls()); n != 4 {
		t.Errorf("model calls = %d, want 4 (only the editor's and the owner's)", n)
	}
}

// AI-8.3: nothing is sent before the user accepts the current notice for this provider;
// withdrawing asks again.
func TestConsent(t *testing.T) {
	e := newEnv(t)
	const fresh = "u-fresh"
	if _, err := e.svc.Explain(t.Context(), fresh, project, compileWithContext); !errors.Is(err, domain.ErrConsentRequired) {
		t.Fatalf("before consent: %v", err)
	}
	if _, err := e.svc.Draft(t.Context(), fresh, project, domain.DraftAbstract); !errors.Is(err, domain.ErrConsentRequired) {
		t.Fatalf("draft before consent: %v", err)
	}
	st, err := e.svc.ConsentStatus(t.Context(), fresh)
	if err != nil || st.Accepted || st.NoticeVersion != NoticeVersion(st.Notice) || !st.Available || st.Provider != provider ||
		!strings.Contains(st.Notice, provider) || !strings.Contains(st.Notice, "20 lines") {
		t.Fatalf("status = %+v %v", st, err)
	}
	if _, err := e.svc.AcceptConsent(t.Context(), fresh, NoticeVersion("another text")); !errors.Is(err, domain.ErrNoticeChanged) {
		t.Errorf("another version: %v", err)
	}
	if st, err := e.svc.AcceptConsent(t.Context(), fresh, st.NoticeVersion); err != nil || !st.Accepted || st.AcceptedAt == nil {
		t.Fatalf("accept = %+v %v", st, err)
	}
	if _, err := e.svc.Explain(t.Context(), fresh, project, compileWithContext); err != nil {
		t.Fatalf("after consent: %v", err)
	}
	if err := e.svc.WithdrawConsent(t.Context(), fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Explain(t.Context(), fresh, project, compileWithContext); !errors.Is(err, domain.ErrConsentRequired) {
		t.Errorf("after withdrawal: %v", err)
	}
	if n := len(e.model.calls()); n != 1 {
		t.Errorf("model calls = %d, want 1", n)
	}
}

// AI-8.3: a consent is to one notice text. When the provider or the daily limit changes,
// the notice reads differently, its version changes, and the user must agree again; the old
// version is refused, so a client that showed the old text cannot record agreement to the new.
func TestConsentFollowsNoticeText(t *testing.T) {
	e := newEnv(t)
	before, err := e.svc.ConsentStatus(t.Context(), editor)
	if err != nil || !before.Accepted {
		t.Fatalf("before = %+v %v", before, err)
	}
	for name, cfg := range map[string]Config{
		"another provider":    {Provider: "Another Provider", Model: model},
		"another daily limit": {Provider: provider, Model: model, DailyLimit: 10},
	} {
		t.Run(name, func(t *testing.T) {
			svc := New(Deps{Store: e.store, Tx: noTx{}, Access: memAccess{}, Compiles: memCompiles{compileWithContext: {Message: "x"}},
				Documents: e.docs, Model: e.model, Now: func() time.Time { return e.now }, Config: cfg})
			st, err := svc.ConsentStatus(t.Context(), editor)
			if err != nil || st.Accepted || st.AcceptedAt != nil {
				t.Fatalf("status = %+v %v", st, err)
			}
			if st.NoticeVersion == before.NoticeVersion || st.Notice == before.Notice || !domain.ValidNoticeVersion(st.NoticeVersion) {
				t.Fatalf("version %q (was %q) did not follow the text", st.NoticeVersion, before.NoticeVersion)
			}
			if u, err := svc.Usage(t.Context(), editor); err != nil || u.Consented {
				t.Errorf("usage = %+v %v", u, err)
			}
			calls := len(e.model.calls())
			if _, err := svc.Explain(t.Context(), editor, project, compileWithContext); !errors.Is(err, domain.ErrConsentRequired) {
				t.Errorf("explain: %v", err)
			}
			if _, err := svc.Draft(t.Context(), editor, project, domain.DraftTitle); !errors.Is(err, domain.ErrConsentRequired) {
				t.Errorf("draft: %v", err)
			}
			if n := len(e.model.calls()); n != calls {
				t.Errorf("model called %d times without consent", n-calls)
			}
			if _, err := svc.AcceptConsent(t.Context(), editor, before.NoticeVersion); !errors.Is(err, domain.ErrNoticeChanged) {
				t.Errorf("accept the old notice: %v", err)
			}
			if st, err := svc.AcceptConsent(t.Context(), editor, st.NoticeVersion); err != nil || !st.Accepted {
				t.Fatalf("accept the new notice = %+v %v", st, err)
			}
			if got := e.store.consents[editor]; got.Version != st.NoticeVersion || got.Provider != cfg.Provider {
				t.Errorf("stored consent = %+v", got)
			}
			// Back on the first configuration, the new consent does not count either.
			if st, err := e.svc.ConsentStatus(t.Context(), editor); err != nil || st.Accepted {
				t.Errorf("first configuration = %+v %v", st, err)
			}
			if _, err := e.svc.AcceptConsent(t.Context(), editor, before.NoticeVersion); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The version is a stable hash of the rendered notice, which names the provider and the limit.
func TestNoticeVersion(t *testing.T) {
	a, b, c := Notice("Alpha", 30), Notice("Beta", 30), Notice("Alpha", 31)
	if !strings.Contains(a, "Alpha") || !strings.Contains(a, "30 requests a day") || strings.Contains(a, "{provider}") || strings.Contains(a, "{limit}") {
		t.Errorf("notice = %q", a)
	}
	if NoticeVersion(a) != NoticeVersion(Notice("Alpha", 30)) {
		t.Error("the same text gave two versions")
	}
	for _, other := range []string{b, c, a + " "} {
		if NoticeVersion(other) == NoticeVersion(a) {
			t.Errorf("%q has the version of %q", other, a)
		}
	}
	if v := NoticeVersion(a); !domain.ValidNoticeVersion(v) {
		t.Errorf("version %q is not 32 hexadecimal digits", v)
	}
	for _, bad := range []string{"", "1", strings.Repeat("A", 32), strings.Repeat("g", 32), strings.Repeat("a", 31), strings.Repeat("a", 33)} {
		if domain.ValidNoticeVersion(bad) {
			t.Errorf("%q passed as a version", bad)
		}
	}
}

// AI-7.2: the model gets the error message, the file name and the 20 lines around the error,
// nothing else; the exact payload.
func TestExplainSendsOnlyTheWindow(t *testing.T) {
	e := newEnv(t)
	got, err := e.svc.Explain(t.Context(), editor, project, compileWithContext)
	if err != nil {
		t.Fatal(err)
	}
	calls := e.model.calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	var want strings.Builder
	want.WriteString("File: main.tex\nError: Environment itemiz undefined.\nError line: 41\nLines 31-50:\n<<<DOCUMENT\n")
	for i, l := range window().Lines {
		fmt.Fprintf(&want, "%d| %s\n", 31+i, l)
	}
	want.WriteString("DOCUMENT>>>\n")
	if calls[0].User != want.String() {
		t.Errorf("user message =\n%s\nwant\n%s", calls[0].User, want.String())
	}
	if calls[0].System != explainSystem || !calls[0].JSON || calls[0].MaxTokens != DefaultMaxOutputTokens {
		t.Errorf("prompt = %+v", calls[0])
	}
	for _, p := range []string{calls[0].System, calls[0].User} {
		if strings.Contains(p, secretMarker) || strings.Contains(p, "Hello world") || strings.Contains(p, editor) || strings.Contains(p, project) {
			t.Errorf("the prompt holds more than the window: %q", p)
		}
	}
	if got.Text != "The environment name is misspelled." || got.Label != "AI-generated" || got.Model != model || got.RequestID == "" {
		t.Errorf("explanation = %+v", got)
	}
	if got.Fix == nil || got.Fix.File != "main.tex" || got.Fix.FromLine != 41 || got.Fix.ToLine != 41 ||
		got.Fix.Original != window().Lines[10] || got.Fix.Replacement != `\begin{itemize} \item one \end{itemize}` {
		t.Errorf("fix = %+v", got.Fix)
	}
}

// An error that names no file or line: the message alone, no fix.
func TestExplainMessageOnly(t *testing.T) {
	e := newEnv(t)
	got, err := e.svc.Explain(t.Context(), editor, project, compileNoFile)
	if err != nil {
		t.Fatal(err)
	}
	if u := e.model.calls()[0].User; u != "Error: Emergency stop.\n" {
		t.Errorf("user message = %q", u)
	}
	if got.Fix != nil {
		t.Errorf("fix = %+v without lines", got.Fix)
	}
}

func TestExplainRefusals(t *testing.T) {
	e := newEnv(t)
	tests := []struct {
		compile, project string
		want             error
	}{
		{"c-missing", project, domain.ErrNotFound},
		{compileWithContext, "p-other", domain.ErrNotFound},
		{compileClean, project, domain.ErrNoError},
		{compileLost, project, domain.ErrNoContext},
	}
	for _, tt := range tests {
		if _, err := e.svc.Explain(t.Context(), editor, tt.project, tt.compile); !errors.Is(err, tt.want) {
			t.Errorf("%s: err = %v, want %v", tt.compile, err, tt.want)
		}
	}
	if len(e.model.calls()) != 0 || e.store.last() != nil {
		t.Error("a refused request reached the model or was counted")
	}
}

// AI-7.1, AI-7.3: the fix is checked, never trusted.
func TestFixValidation(t *testing.T) {
	c := window()
	c.Cut = []int{45}
	tests := []struct {
		name string
		fix  *modelFix
		ok   bool
	}{
		{"inside", &modelFix{FromLine: 40, ToLine: 42, Replacement: "a\nb"}, true},
		{"whole window", &modelFix{FromLine: 31, ToLine: 44, Replacement: "x"}, true},
		{"before the window", &modelFix{FromLine: 30, ToLine: 31, Replacement: "x"}, false},
		{"after the window", &modelFix{FromLine: 50, ToLine: 51, Replacement: "x"}, false},
		{"backwards", &modelFix{FromLine: 42, ToLine: 41, Replacement: "x"}, false},
		{"a cut line", &modelFix{FromLine: 44, ToLine: 46, Replacement: "x"}, false},
		{"too many lines", &modelFix{FromLine: 41, ToLine: 41, Replacement: strings.Repeat("x\n", MaxFixLines+1)}, false},
		{"too large", &modelFix{FromLine: 41, ToLine: 41, Replacement: strings.Repeat("x", MaxFixBytes+1)}, false},
		{"control character", &modelFix{FromLine: 41, ToLine: 41, Replacement: "a\x00b"}, false},
		{"bidi override", &modelFix{FromLine: 41, ToLine: 41, Replacement: "a\u202eb"}, false},
		{"no change", &modelFix{FromLine: 41, ToLine: 41, Replacement: c.Lines[10]}, false},
		{"none", nil, false},
	}
	for _, tt := range tests {
		f := validFix(tt.fix, c)
		if (f != nil) != tt.ok {
			t.Errorf("%s: fix = %+v, want ok %v", tt.name, f, tt.ok)
		}
		if f != nil && (f.File != "main.tex" || f.Original != strings.Join(c.Lines[f.FromLine-31:f.ToLine-31+1], "\n")) {
			t.Errorf("%s: fix = %+v", tt.name, f)
		}
	}
	if validFix(&modelFix{FromLine: 41, ToLine: 41, Replacement: "x"}, nil) != nil {
		t.Error("a fix without lines")
	}
}

// A fix to a file deleted since the compile is not offered; the explanation still is.
func TestFixForADeletedFile(t *testing.T) {
	e := newEnv(t)
	delete(e.docs.files, "main.tex")
	got, err := e.svc.Explain(t.Context(), editor, project, compileWithContext)
	if err != nil || got.Fix != nil || got.Text == "" {
		t.Errorf("explanation = %+v %v", got, err)
	}
}

// AI-8.1: only the main file is sent, prepared.
func TestDraftSendsOnlyTheMainFile(t *testing.T) {
	e := newEnv(t)
	for _, kind := range []domain.DraftKind{domain.DraftTitle, domain.DraftAbstract, domain.DraftKeywords} {
		e.model.answer = "Graph learning, Networks, graph learning"
		got, err := e.svc.Draft(t.Context(), editor, project, kind)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		calls := e.model.calls()
		p := calls[len(calls)-1]
		if p.User != "<<<DOCUMENT\nHello world.\nDOCUMENT>>>\n" {
			t.Errorf("%s: user message = %q", kind, p.User)
		}
		if strings.Contains(p.User, secretMarker) || strings.Contains(p.User, "preamble") || strings.Contains(p.User, "documentclass") {
			t.Errorf("%s: more than the main file's body was sent", kind)
		}
		if !strings.HasPrefix(p.System, draftCommon) || !strings.HasSuffix(p.System, draftTask[kind]) || p.JSON {
			t.Errorf("%s: system = %q", kind, p.System)
		}
		if got.Label != "AI-generated" || got.Kind != kind || got.Model != model || got.RequestID == "" {
			t.Errorf("%s: draft = %+v", kind, got)
		}
		if kind == domain.DraftKeywords {
			if len(got.Keywords) != 2 || got.Keywords[0] != "Graph learning" || got.Keywords[1] != "Networks" || got.Text != "" {
				t.Errorf("keywords = %q", got.Keywords)
			}
		} else if got.Text == "" || got.Keywords != nil {
			t.Errorf("%s: draft = %+v", kind, got)
		}
	}
}

func TestDraftRefusals(t *testing.T) {
	e := newEnv(t)
	e.docs.files["main.tex"] = "\\documentclass{article}\n\\begin{document}\n% only a comment\n\\end{document}\n"
	if _, err := e.svc.Draft(t.Context(), editor, project, domain.DraftTitle); !errors.Is(err, domain.ErrDocumentEmpty) {
		t.Errorf("empty document: %v", err)
	}
	e.docs.main = "missing.tex"
	if _, err := e.svc.Draft(t.Context(), editor, project, domain.DraftTitle); !errors.Is(err, domain.ErrMainFileMissing) {
		t.Errorf("no main file: %v", err)
	}
	if _, err := e.svc.Draft(t.Context(), editor, project, "poem"); err == nil {
		t.Error("an unknown kind was drafted")
	}
	if len(e.model.calls()) != 0 || e.store.last() != nil {
		t.Error("a refused draft reached the model or was counted")
	}
}

// AI-8.5: 30 a day, counted before the model is called; the day is Asia/Dhaka's; failed
// requests do not count.
func TestDailyLimit(t *testing.T) {
	e := newEnv(t)
	// 23:30 in Dhaka on 1 December is 17:30 UTC.
	e.now = time.Date(2026, 12, 1, 17, 30, 0, 0, time.UTC)
	for i := range DefaultDailyLimit {
		if _, err := e.svc.Explain(t.Context(), editor, project, compileWithContext); err != nil {
			t.Fatalf("request %d: %v", i+1, err)
		}
	}
	var limited *domain.LimitError
	_, err := e.svc.Draft(t.Context(), editor, project, domain.DraftTitle)
	if !errors.As(err, &limited) {
		t.Fatalf("request 31: %v", err)
	}
	wantReset := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC) // midnight in Dhaka
	if !limited.ResetsAt.Equal(wantReset) {
		t.Errorf("resetsAt = %s, want %s", limited.ResetsAt, wantReset)
	}
	if n := len(e.model.calls()); n != DefaultDailyLimit {
		t.Errorf("model calls = %d: the 31st must not reach the model", n)
	}
	u, err := e.svc.Usage(t.Context(), editor)
	if err != nil || u.Used != 30 || u.Remaining != 0 || u.Limit != 30 || !u.ResetsAt.Equal(wantReset) || !u.Consented || !u.Available {
		t.Errorf("usage = %+v %v", u, err)
	}
	if u, _ := e.svc.Usage(t.Context(), owner); u.Used != 0 || u.Remaining != 30 {
		t.Errorf("another user's usage = %+v", u)
	}
	// Midnight in Dhaka: a new day.
	e.now = wantReset
	if _, err := e.svc.Explain(t.Context(), editor, project, compileWithContext); err != nil {
		t.Errorf("after midnight in Dhaka: %v", err)
	}
	if u, _ := e.svc.Usage(t.Context(), editor); u.Used != 1 || u.Remaining != 29 {
		t.Errorf("usage on the new day = %+v", u)
	}
}

func TestFailedRequestsDoNotCount(t *testing.T) {
	e := newEnv(t)
	e.model.err = errors.New("llm: status 503")
	for range DefaultDailyLimit + 5 {
		if _, err := e.svc.Explain(t.Context(), editor, project, compileWithContext); !errors.Is(err, domain.ErrUnavailable) {
			t.Fatalf("err = %v", err)
		}
	}
	if u, _ := e.svc.Usage(t.Context(), editor); u.Used != 0 {
		t.Errorf("used = %d after failures", u.Used)
	}
	if r := e.store.last(); r.status != domain.RequestFailed {
		t.Errorf("status = %s", r.status)
	}
}

// NFR-10.2: without a model the assistant says so and touches nothing.
func TestUnavailable(t *testing.T) {
	store := newMemStore(time.Now)
	svc := New(Deps{Store: store, Tx: noTx{}, Access: memAccess{}, Compiles: memCompiles{}, Documents: &memDocuments{},
		Config: Config{Provider: provider, Model: model}})
	if _, err := svc.Explain(t.Context(), editor, project, compileWithContext); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("explain: %v", err)
	}
	if _, err := svc.Draft(t.Context(), editor, project, domain.DraftTitle); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("draft: %v", err)
	}
	if _, err := svc.AcceptConsent(t.Context(), editor, svc.noticeVersion); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("accept: %v", err)
	}
	st, err := svc.ConsentStatus(t.Context(), editor)
	if err != nil || st.Available || st.Provider != "" || st.Accepted {
		t.Errorf("status = %+v %v", st, err)
	}
	if len(store.order) != 0 {
		t.Error("an unavailable request was counted")
	}
}

// AI-7.1: a model that does not answer in time ends as unavailable within the deadline.
func TestTimeout(t *testing.T) {
	e := newEnv(t)
	e.model.wait = true
	started := time.Now()
	if _, err := e.svc.Explain(t.Context(), editor, project, compileWithContext); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(started); d > 2*time.Second {
		t.Errorf("took %s, the deadline is 200 ms", d)
	}
	if r := e.store.last(); r.status != domain.RequestFailed {
		t.Errorf("status = %s", r.status)
	}
}

// A client that goes away does not leave the request pending (it would count all day).
func TestCancelledRequestIsFinished(t *testing.T) {
	e := newEnv(t)
	e.model.wait = true
	ctx, cancel := context.WithCancel(t.Context())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	if _, err := e.svc.Explain(ctx, editor, project, compileWithContext); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if r := e.store.last(); r.status != domain.RequestFailed {
		t.Errorf("status = %s", r.status)
	}
}

// An empty or useless answer is a failure, not an empty suggestion.
func TestEmptyAnswer(t *testing.T) {
	e := newEnv(t)
	e.model.answer = "  <b></b> "
	if _, err := e.svc.Draft(t.Context(), editor, project, domain.DraftAbstract); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("err = %v", err)
	}
}

// AI-8.6: the log keeps kind, model, timing and outcome, never a text; the logs neither.
func TestLogStoresNoText(t *testing.T) {
	e := newEnv(t)
	e.model.answer = `{"explanation": "MODEL-ANSWER-TEXT", "fix": null}`
	got, err := e.svc.Explain(t.Context(), editor, project, compileWithContext)
	if err != nil {
		t.Fatal(err)
	}
	r := e.store.last()
	if r.Kind != domain.KindExplainError || r.Model != model || r.Provider != provider || r.UserID != editor ||
		r.ProjectID != project || r.status != domain.RequestSucceeded || r.latency < 0 {
		t.Errorf("logged = %+v", r)
	}
	if err := e.svc.RecordOutcome(t.Context(), editor, got.RequestID, domain.OutcomeEdited); err != nil {
		t.Fatal(err)
	}
	if r.outcome != domain.OutcomeEdited {
		t.Errorf("outcome = %s", r.outcome)
	}
	logs := e.logs.String()
	for _, text := range []string{"MODEL-ANSWER-TEXT", "itemiz", "text of line", "<<<DOCUMENT"} {
		if strings.Contains(logs, text) {
			t.Errorf("the logs hold %q:\n%s", text, logs)
		}
	}
	if !strings.Contains(logs, "latency_ms") {
		t.Errorf("no timing logged:\n%s", logs)
	}
}

func TestRecordOutcome(t *testing.T) {
	e := newEnv(t)
	got, err := e.svc.Draft(t.Context(), editor, project, domain.DraftTitle)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordOutcome(t.Context(), owner, got.RequestID, domain.OutcomeAccepted); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another user's request: %v", err)
	}
	if err := e.svc.RecordOutcome(t.Context(), editor, got.RequestID, "liked"); err == nil {
		t.Error("an unknown outcome was recorded")
	}
	if err := e.svc.RecordOutcome(t.Context(), editor, got.RequestID, domain.OutcomeAccepted); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordOutcome(t.Context(), editor, got.RequestID, domain.OutcomeRejected); !errors.Is(err, domain.ErrOutcomeRecorded) {
		t.Errorf("second outcome: %v", err)
	}
	e.model.err = errors.New("down")
	_, _ = e.svc.Draft(t.Context(), editor, project, domain.DraftTitle)
	failed := e.store.order[len(e.store.order)-1]
	if err := e.svc.RecordOutcome(t.Context(), editor, failed, domain.OutcomeAccepted); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("a failed request: %v", err)
	}
}
