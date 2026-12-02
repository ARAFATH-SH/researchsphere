package usecase

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/compile/domain"
)

// The text snapshot (AI-7.2, docs/decisions.md 2026-12-01): when a running job reads its
// files, the text files are kept on the job, compressed, so that its finish can keep the 20
// lines around the first error exactly as they were compiled. The snapshot is dropped when the
// job ends; only the window stays.
const (
	// MaxSnapshotBytes is the largest compressed snapshot kept (compile_jobs_source_texts);
	// a project whose text is larger gets no error window.
	MaxSnapshotBytes = 8 << 20
	// ContextBefore and ContextLines place the window: the error's line is line
	// ContextBefore+1 of ContextLines when the file allows.
	ContextBefore = 10
	ContextLines  = 20
)

// encodeTexts compresses the text files of a source as a JSON object of path to text. It
// returns nil when there is no text file or the result passes MaxSnapshotBytes.
func encodeTexts(entries []domain.SourceEntry) ([]byte, error) {
	texts := map[string]string{}
	for _, e := range entries {
		if e.Kind == domain.EntryText {
			texts[e.Path] = e.Content
		}
	}
	if len(texts) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(zw).Encode(texts); err != nil {
		return nil, fmt.Errorf("encode compile snapshot: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("encode compile snapshot: %w", err)
	}
	if buf.Len() > MaxSnapshotBytes {
		return nil, nil
	}
	return buf.Bytes(), nil
}

// decodeTexts reads a snapshot encodeTexts made.
func decodeTexts(b []byte) (map[string]string, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("read compile snapshot: %w", err)
	}
	defer func() { _ = zr.Close() }()
	// The texts are at most the compile's input limit; a broken snapshot cannot inflate past it.
	var texts map[string]string
	if err := json.NewDecoder(io.LimitReader(zr, DefaultMaxInputBytes)).Decode(&texts); err != nil {
		return nil, fmt.Errorf("read compile snapshot: %w", err)
	}
	return texts, nil
}

// errorWindow cuts the lines around the first problem when it is an error in a file of the
// snapshot: nil otherwise. A line past the end of the file (TeX reports some errors there)
// is placed at the last line.
func errorWindow(problems []domain.Problem, texts map[string]string) *domain.ErrorContext {
	if len(problems) == 0 {
		return nil
	}
	p := problems[0]
	if p.Severity != domain.SeverityError || p.File == nil || p.Line == nil || *p.Line < 1 {
		return nil
	}
	text, ok := texts[*p.File]
	if !ok {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1] // the newline that ends the file starts no line
	}
	at := min(*p.Line, len(lines))
	start := max(1, at-ContextBefore)
	end := min(len(lines), start+ContextLines-1)
	start = max(1, end-ContextLines+1)
	c := &domain.ErrorContext{File: *p.File, Line: *p.Line, StartLine: start, Lines: make([]string, 0, end-start+1)}
	for n := start; n <= end; n++ {
		line := lines[n-1]
		if utf8.RuneCountInString(line) > domain.MaxContextLine {
			line = string([]rune(line)[:domain.MaxContextLine])
			c.Cut = append(c.Cut, n)
		}
		c.Lines = append(c.Lines, line)
	}
	return c
}

// FirstError is what the writing assistant may read of a compile of the project (AI-7.1,
// AI-7.2): its status, its first problem when that is an error, and the lines kept around
// it. It checks no role: the assistant module asks the project module first, with the same
// rule as starting a compile. domain.ErrNotFound when the project has no such compile.
func (s *Service) FirstError(ctx context.Context, projectID, jobID string) (domain.FirstError, error) {
	return s.d.Store.FirstError(ctx, projectID, jobID)
}
