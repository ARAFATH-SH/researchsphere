package usecase

import (
	"slices"
	"strings"
	"unicode"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
)

// Limits of a suggested fix (AI-7.1, AI-7.3).
const (
	MaxFixLines = 40
	MaxFixBytes = 4096
)

// validFix turns the model's fix into one the client may offer, or nil. The model cannot
// choose the file: it is the error's. The lines must be inside the window it was shown and
// none of them cut short (Original must be their whole text), and the replacement plain text
// of at most MaxFixLines lines and MaxFixBytes bytes that changes something.
func validFix(m *modelFix, c *domain.ErrorContext) *domain.Fix {
	if m == nil || c == nil || len(c.Lines) == 0 {
		return nil
	}
	last := c.StartLine + len(c.Lines) - 1
	if m.FromLine < c.StartLine || m.ToLine > last || m.FromLine > m.ToLine {
		return nil
	}
	for n := m.FromLine; n <= m.ToLine; n++ {
		if slices.Contains(c.Cut, n) {
			return nil
		}
	}
	r := strings.TrimSuffix(strings.ReplaceAll(m.Replacement, "\r\n", "\n"), "\n")
	if len(r) > MaxFixBytes || strings.Count(r, "\n")+1 > MaxFixLines {
		return nil
	}
	for _, ch := range r {
		if ch != '\n' && ch != '\t' && (unicode.IsControl(ch) || unicode.Is(unicode.Cf, ch) && ch != '‌' && ch != '‍') {
			return nil
		}
	}
	original := strings.Join(c.Lines[m.FromLine-c.StartLine:m.ToLine-c.StartLine+1], "\n")
	if r == original {
		return nil
	}
	return &domain.Fix{File: c.File, FromLine: m.FromLine, ToLine: m.ToLine, Original: original, Replacement: r}
}
