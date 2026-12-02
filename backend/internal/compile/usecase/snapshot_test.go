package usecase

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/compile/domain"
)

// numbered is a file of n lines "line 1" ... "line n", ending with a newline.
func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func errAt(file string, line int) []domain.Problem {
	return []domain.Problem{{File: &file, Line: &line, Message: "Undefined control sequence.", Severity: domain.SeverityError}}
}

// AI-7.2: the window is the 20 lines around the error line, clamped to the file.
func TestErrorWindow(t *testing.T) {
	texts := map[string]string{"main.tex": numbered(100), "short.tex": numbered(5), "crlf.tex": "a\r\nb\r\nc"}
	tests := []struct {
		name      string
		file      string
		line      int
		wantStart int
		wantLen   int
	}{
		{"middle", "main.tex", 50, 40, 20},
		{"near the start", "main.tex", 3, 1, 20},
		{"near the end", "main.tex", 99, 81, 20},
		{"last line", "main.tex", 100, 81, 20},
		{"past the end", "main.tex", 101, 81, 20},
		{"short file", "short.tex", 2, 1, 5},
		{"CRLF", "crlf.tex", 2, 1, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := errorWindow(errAt(tt.file, tt.line), texts)
			if c == nil {
				t.Fatal("no window")
			}
			if c.StartLine != tt.wantStart || len(c.Lines) != tt.wantLen || c.Line != tt.line || c.File != tt.file {
				t.Fatalf("window = start %d, %d lines, line %d, want start %d, %d lines", c.StartLine, len(c.Lines), c.Line, tt.wantStart, tt.wantLen)
			}
			if tt.file == "main.tex" && c.Lines[0] != fmt.Sprintf("line %d", tt.wantStart) {
				t.Errorf("first line = %q", c.Lines[0])
			}
			if tt.file == "crlf.tex" && !slices.Equal(c.Lines, []string{"a", "b", "c"}) {
				t.Errorf("lines = %q", c.Lines)
			}
		})
	}
}

func TestErrorWindowNone(t *testing.T) {
	texts := map[string]string{"main.tex": numbered(10)}
	warn := errAt("main.tex", 2)
	warn[0].Severity = domain.SeverityWarning
	noLine := errAt("main.tex", 2)
	noLine[0].Line = nil
	tests := map[string][]domain.Problem{
		"no problems":         nil,
		"a warning first":     warn,
		"no line":             noLine,
		"not in the snapshot": errAt("other.tex", 2),
		"line zero":           errAt("main.tex", 0),
	}
	for name, problems := range tests {
		if c := errorWindow(problems, texts); c != nil {
			t.Errorf("%s: window = %+v, want none", name, c)
		}
	}
}

func TestErrorWindowCutsLongLines(t *testing.T) {
	long := strings.Repeat("é", domain.MaxContextLine+20)
	c := errorWindow(errAt("main.tex", 2), map[string]string{"main.tex": "a\n" + long + "\nc\n"})
	if c == nil || len([]rune(c.Lines[1])) != domain.MaxContextLine || !slices.Equal(c.Cut, []int{2}) {
		t.Fatalf("window = %+v", c)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	b, err := encodeTexts([]domain.SourceEntry{
		{Path: "main.tex", Kind: domain.EntryText, Content: "hello"},
		{Path: "figs/a.png", Kind: domain.EntryFigure, ObjectKey: "k"},
		{Path: "figs", Kind: domain.EntryFolder},
	})
	if err != nil || b == nil {
		t.Fatalf("encode = %v %v", b, err)
	}
	texts, err := decodeTexts(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(texts) != 1 || texts["main.tex"] != "hello" {
		t.Errorf("texts = %v: only text files are kept", texts)
	}
	if b, err := encodeTexts(nil); err != nil || b != nil {
		t.Errorf("no text files: %v %v", b, err)
	}
	if _, err := decodeTexts([]byte("not gzip")); err == nil {
		t.Error("a broken snapshot is an error")
	}
}

// AI-7.2: the window is cut from the text the compile read, not from the text as it is when
// the compile finishes (an editor may type meanwhile), and the snapshot is gone after it.
func TestFinishKeepsTheCompiledLines(t *testing.T) {
	e := newEnv(t)
	j := e.start(t)
	e.claim(t)
	e.sources.src.Entries = []domain.SourceEntry{{Path: "main.tex", Kind: domain.EntryText, Size: 30, Content: "a\nb\n\\badcommand\nd\n"}}
	if _, err := e.svc.PrepareSource(t.Context(), j.ID); err != nil {
		t.Fatal(err)
	}
	if e.store.jobs[j.ID].texts == nil {
		t.Fatal("no snapshot kept while the job runs")
	}
	// The text changes before the finish; the window must not see it.
	e.sources.src.Entries[0].Content = "changed\n"
	if err := e.svc.Finish(t.Context(), j.ID, domain.Result{Outcome: domain.OutcomeCompleted, Log: "./main.tex:3: Undefined control sequence."}); err != nil {
		t.Fatal(err)
	}
	if e.store.jobs[j.ID].texts != nil {
		t.Error("the snapshot outlived the job")
	}
	fe, err := e.svc.FirstError(t.Context(), project, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fe.Status != domain.StatusFailed || fe.Error == nil || fe.Context == nil {
		t.Fatalf("first error = %+v", fe)
	}
	if !slices.Equal(fe.Context.Lines, []string{"a", "b", `\badcommand`, "d"}) || fe.Context.StartLine != 1 || fe.Context.Line != 3 {
		t.Errorf("context = %+v", fe.Context)
	}
	if _, err := e.svc.FirstError(t.Context(), "other", j.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another project's compile: %v", err)
	}
}

func TestFinishWithoutErrorKeepsNoContext(t *testing.T) {
	e := newEnv(t)
	j := e.start(t)
	e.claim(t)
	e.sources.src.Entries = []domain.SourceEntry{{Path: "main.tex", Kind: domain.EntryText, Size: 2, Content: "ok"}}
	if _, err := e.svc.PrepareSource(t.Context(), j.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Finish(t.Context(), j.ID, domain.Result{Outcome: domain.OutcomeCompleted}); err != nil {
		t.Fatal(err)
	}
	fe, _ := e.svc.FirstError(t.Context(), project, j.ID)
	if fe.Error != nil || fe.Context != nil || e.store.jobs[j.ID].texts != nil {
		t.Errorf("first error = %+v", fe)
	}
}

// The sweep drops the snapshot of a job whose worker was lost.
func TestSweepDropsTheSnapshot(t *testing.T) {
	e := newEnv(t)
	j := e.start(t)
	e.claim(t)
	e.sources.src.Entries = []domain.SourceEntry{{Path: "main.tex", Kind: domain.EntryText, Size: 2, Content: "ok"}}
	if _, err := e.svc.PrepareSource(t.Context(), j.ID); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(Lease + time.Second)
	if _, err := e.svc.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.store.jobs[j.ID].texts != nil {
		t.Error("the snapshot outlived the lost job")
	}
}
