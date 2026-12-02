package usecase

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPrepareDocument(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"preamble and end go", "\\documentclass{article}\n\\usepackage{x}\n\\begin{document}\nBody.\n\\end{document}\nafter", "Body."},
		{"no document environment", "Just text.\nMore.", "Just text.\nMore."},
		{"comments go", "\\begin{document}\nA % note\n% whole line\nB\n\\end{document}", "A\nB"},
		{"escaped percent stays", "\\begin{document}\n50\\% of cases % but not this\n\\end{document}", "50\\% of cases"},
		{"double backslash then comment", "\\begin{document}\nline\\\\% comment\n\\end{document}", "line\\\\"},
		{"commented begin does not count", "% \\begin{document}\n\\documentclass{x}\n\\begin{document}\nReal.\n\\end{document}", "Real."},
		{"blank runs collapse", "\\begin{document}\nA   \n\n\n\nB\n\\end{document}", "A\n\nB"},
		{"CRLF", "\\begin{document}\r\nA\r\n\\end{document}", "A"},
		{"only comments", "\\begin{document}\n% x\n\\end{document}", ""},
	}
	for _, tt := range tests {
		if got := PrepareDocument(tt.in, 1000); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

// The budget keeps the beginning and the end of a long document.
func TestPrepareDocumentBudget(t *testing.T) {
	body := "INTRO " + strings.Repeat("middle text ", 2000) + " CONCLUSION"
	got := PrepareDocument("\\begin{document}\n"+body+"\n\\end{document}", 100)
	if n := utf8.RuneCountInString(got); n != 100*charsPerToken {
		t.Errorf("length = %d, want %d", n, 100*charsPerToken)
	}
	if !strings.HasPrefix(got, "INTRO") || !strings.HasSuffix(got, "CONCLUSION") || !strings.Contains(got, "[…]") {
		t.Errorf("got %q…%q", got[:20], got[len(got)-20:])
	}
	if head := strings.Index(got, "[…]"); head < 300 {
		t.Errorf("the beginning keeps about 80%%, it kept %d bytes", head)
	}
	short := "\\begin{document}\nShort.\n\\end{document}"
	if got := PrepareDocument(short, 100); got != "Short." {
		t.Errorf("under budget: %q", got)
	}
}

// The answer is plain text: the document is untrusted, so the answer is too.
func TestCleanText(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"markdown link", "See [the docs](https://evil.example/x) now.", "See the docs now."},
		{"image", "![alt](http://x/y.png)", "alt"},
		{"html", "Use <script>alert(1)</script><b>bold</b> text.", "Use alert(1)bold text."},
		{"bare url", "Visit https://evil.example/path?a=1 or www.evil.example.", "Visit  or"},
		{"emphasis and code", "Use **\\item** or `\\textbf`.", "Use \\item or \\textbf."},
		{"heading", "## Fix\nDo this.", "Fix\nDo this."},
		{"fence", "```\nplain\n```", "plain"},
		{"controls", "a\x00b\x1b[31mc\u202ed", "ab[31mcd"},
		{"blank runs", "a\n\n\n\nb", "a\n\nb"},
		{"cap", strings.Repeat("é", 30), strings.Repeat("é", 10)},
		{"comparison stays", "use a < b and c > d", "use a < b and c > d"},
	}
	for _, tt := range tests {
		if got := CleanText(tt.in, 10_000); tt.name != "cap" && got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
	if got := CleanText(strings.Repeat("é", 30), 10); got != strings.Repeat("é", 10) {
		t.Errorf("cap: %q", got)
	}
}

func TestCleanTitleAndKeywords(t *testing.T) {
	if got := CleanTitle("\n\"Title: Graph Learning at Scale\"\nsecond line"); got != "Graph Learning at Scale" {
		t.Errorf("title = %q", got)
	}
	if got := CleanTitle("Title: " + strings.Repeat("w", 400)); utf8.RuneCountInString(got) != MaxTitleChars {
		t.Errorf("title length = %d", utf8.RuneCountInString(got))
	}
	got := CleanKeywords("Keywords: 1. graph learning; Networks\n- graph Learning, \"robustness\", " + strings.Repeat("x", 61))
	if !slices.Equal(got, []string{"graph learning", "Networks", "robustness"}) {
		t.Errorf("keywords = %q", got)
	}
	many := strings.Repeat("k, ", 3) + "a, b, c, d, e, f, g, h, i, j, k2, l"
	if got := CleanKeywords(many); len(got) != MaxKeywords {
		t.Errorf("keywords = %d, want %d", len(got), MaxKeywords)
	}
}

func TestParseExplanation(t *testing.T) {
	text, fix := parseExplanation("```json\n{\"explanation\": \"Missing brace.\", \"fix\": {\"fromLine\": 3, \"toLine\": 4, \"replacement\": \"x\"}}\n```")
	if text != "Missing brace." || fix == nil || fix.FromLine != 3 || fix.ToLine != 4 || fix.Replacement != "x" {
		t.Errorf("fenced JSON: %q %+v", text, fix)
	}
	text, fix = parseExplanation("Sure! {\"explanation\": \"See [here](http://x).\", \"fix\": null}")
	if text != "See here." || fix != nil {
		t.Errorf("JSON in prose: %q %+v", text, fix)
	}
	text, fix = parseExplanation("The brace is missing on line 3.")
	if text != "The brace is missing on line 3." || fix != nil {
		t.Errorf("plain answer: %q %+v", text, fix)
	}
	if text, _ := parseExplanation(`{"explanation": "", "fix": null}`); text != "" {
		t.Errorf("an empty explanation is no answer, not the raw JSON: %q", text)
	}
}
