package usecase

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Draft input (AI-8.1, docs/decisions.md 2026-12-01): the main file only, without comments
// and preamble, within a token budget.
const (
	// DefaultDraftInputTokens is the budget for a draft's document (ASSISTANT_DRAFT_INPUT_TOKENS).
	DefaultDraftInputTokens = 6000
	// charsPerToken estimates tokens without a tokenizer: about 4 characters of English or
	// LaTeX per token for the common models. Bangla text takes more tokens per character;
	// the provider's own limit still holds, and the output cap bounds the cost.
	charsPerToken = 4
	// headShare of a document over the budget is kept from its beginning, the rest from its
	// end: the introduction and the conclusion say most about a paper.
	headShare = 0.8
	elision   = "\n[…]\n"
)

// PrepareDocument turns a LaTeX file into what a draft sends: comments removed (an unescaped
// % to the end of its line; \% stays), only the text between \begin{document} and
// \end{document} when they are there, blank runs collapsed, trailing spaces gone, and at most
// budgetTokens*4 characters: the first 80 % and the last 20 % with […] between them.
func PrepareDocument(src string, budgetTokens int) string {
	text := stripComments(strings.ReplaceAll(src, "\r\n", "\n"))
	if i := strings.Index(text, `\begin{document}`); i >= 0 {
		text = text[i+len(`\begin{document}`):]
	}
	if i := strings.Index(text, `\end{document}`); i >= 0 {
		text = text[:i]
	}
	text = collapseBlank(text)
	return fitBudget(text, budgetTokens*charsPerToken)
}

// stripComments removes LaTeX comments. A % is a comment unless an odd number of
// backslashes stands right before it. A line that held only a comment goes.
func stripComments(text string) string {
	lines := strings.Split(text, "\n")
	out := lines[:0]
	for _, line := range lines {
		cut := commentStart(line)
		if cut < 0 {
			out = append(out, line)
			continue
		}
		if kept := line[:cut]; strings.TrimSpace(kept) != "" {
			out = append(out, kept)
		}
	}
	return strings.Join(out, "\n")
}

func commentStart(line string) int {
	for i := 0; i < len(line); i++ {
		if line[i] != '%' {
			continue
		}
		slashes := 0
		for j := i - 1; j >= 0 && line[j] == '\\'; j-- {
			slashes++
		}
		if slashes%2 == 0 {
			return i
		}
	}
	return -1
}

// collapseBlank trims trailing spaces and keeps at most one blank line in a row.
func collapseBlank(text string) string {
	var b strings.Builder
	blank := 0
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		if line == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func fitBudget(text string, maxChars int) string {
	runes := []rune(text)
	if maxChars <= 0 || len(runes) <= maxChars {
		return text
	}
	room := maxChars - utf8.RuneCountInString(elision)
	head := int(float64(room) * headShare)
	tail := room - head
	return string(runes[:head]) + elision + string(runes[len(runes)-tail:])
}

// Output limits (AI-8.4: plain text, labelled by the caller).
const (
	MaxExplanationChars = 2000
	MaxTitleChars       = 300
	MaxAbstractChars    = 3000
	MaxKeywords         = 10
	MaxKeywordChars     = 60
)

var (
	fence        = regexp.MustCompile("(?s)^\\s*```[a-zA-Z]*\\s*\n?(.*?)\n?```\\s*$")
	markdownLink = regexp.MustCompile(`!?\[([^\]\n]*)\]\([^)\n]*\)`)
	htmlTag      = regexp.MustCompile(`</?[a-zA-Z][^<>\n]{0,300}>`)
	bareURL      = regexp.MustCompile(`(?i)\b(?:https?|ftp)://[^\s)]+|\bwww\.[^\s)]+`)
	emphasis     = regexp.MustCompile(`\*\*|__|` + "`")
	heading      = regexp.MustCompile(`(?m)^[ \t]{0,3}#{1,6}[ \t]+`)
	blankRun     = regexp.MustCompile(`\n{3,}`)
)

// CleanText makes model output plain text (the document is untrusted, so the answer is too):
// no code fence, Markdown link, image, emphasis, heading, HTML tag or URL, no control
// character but newline and tab, at most maxChars characters.
func CleanText(s string, maxChars int) string {
	s = unfence(s)
	s = markdownLink.ReplaceAllString(s, "$1")
	s = htmlTag.ReplaceAllString(s, "")
	s = bareURL.ReplaceAllString(s, "")
	s = emphasis.ReplaceAllString(s, "")
	s = heading.ReplaceAllString(s, "")
	s = dropControls(s, false)
	s = blankRun.ReplaceAllString(s, "\n\n")
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxChars {
		s = strings.TrimSpace(string(r[:maxChars]))
	}
	return s
}

func unfence(s string) string {
	if m := fence.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

// dropControls removes control characters, keeping newline and tab; with keepCR false a
// carriage return goes too.
func dropControls(s string, keepCR bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || (keepCR && r == '\r'):
			return r
		case r == utf8.RuneError, unicode.IsControl(r), r == ' ', r == ' ':
			return -1
		case unicode.Is(unicode.Cf, r) && r != '‌' && r != '‍':
			// Format characters (bidirectional overrides and the like) can disguise text;
			// the joiners stay, Bangla needs them.
			return -1
		}
		return r
	}, s)
}

// CleanTitle is the first non-empty line of the answer, without quotes around it.
func CleanTitle(s string) string {
	s = CleanText(s, MaxAbstractChars)
	for line := range strings.SplitSeq(s, "\n") {
		const quotes = `"'“”‘’`
		line = strings.Trim(strings.TrimSpace(line), quotes)
		line = strings.TrimPrefix(line, "Title:")
		line = strings.Trim(strings.TrimSpace(line), quotes)
		if line != "" {
			if r := []rune(line); len(r) > MaxTitleChars {
				line = strings.TrimSpace(string(r[:MaxTitleChars]))
			}
			return line
		}
	}
	return ""
}

// CleanKeywords splits the answer at commas, semicolons and new lines, drops list marks
// and repeats (ignoring letter case) and keeps at most MaxKeywords of at most
// MaxKeywordChars characters.
func CleanKeywords(s string) []string {
	s = CleanText(s, MaxAbstractChars)
	s = strings.TrimPrefix(strings.TrimSpace(s), "Keywords:")
	out := []string{}
	seen := map[string]bool{}
	for k := range strings.FieldsFuncSeq(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		k = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(k), "-*•0123456789.) "))
		k = strings.Trim(k, `"'.`)
		if k == "" || utf8.RuneCountInString(k) > MaxKeywordChars || seen[strings.ToLower(k)] {
			continue
		}
		seen[strings.ToLower(k)] = true
		out = append(out, k)
		if len(out) == MaxKeywords {
			break
		}
	}
	return out
}

// modelFix is the fix as the model writes it.
type modelFix struct {
	FromLine    int    `json:"fromLine"`
	ToLine      int    `json:"toLine"`
	Replacement string `json:"replacement"`
}

type modelExplanation struct {
	Explanation string    `json:"explanation"`
	Fix         *modelFix `json:"fix"`
}

// parseExplanation reads the model's JSON answer. An answer that is not the JSON asked for
// is taken as an explanation without a fix.
func parseExplanation(answer string) (string, *modelFix) {
	raw := unfence(answer)
	start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
	if start >= 0 && end > start {
		var m modelExplanation
		if err := json.Unmarshal([]byte(raw[start:end+1]), &m); err == nil {
			// An empty explanation stays empty: the caller treats it as no answer.
			return CleanText(m.Explanation, MaxExplanationChars), m.Fix
		}
	}
	return CleanText(answer, MaxExplanationChars), nil
}
