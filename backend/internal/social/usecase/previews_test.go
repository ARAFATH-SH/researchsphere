package usecase

import (
	"strings"
	"testing"
)

// FR-8.8: the first web address of a post, in its cached form.
func TestFirstLink(t *testing.T) {
	long := "https://example.org/" + strings.Repeat("a", MaxPreviewURL)
	cases := []struct{ text, want string }{
		{"no link here", ""},
		{"see https://example.org/paper.", "https://example.org/paper"},
		{"(https://example.org/a_(b)) and more", "https://example.org/a_(b)"},
		{"HTTPS://EXAMPLE.org/Path?q=1#frag", "https://example.org/Path?q=1"},
		{"two: http://a.example/ and https://b.example/", "http://a.example/"},
		{"glued xhttps://example.org/ is not a link", ""},
		{"ftp://example.org/ file:///etc/passwd javascript:alert(1)", ""},
		{"https://user:pw@example.org/ then https://ok.example/", "https://ok.example/"},
		{"https:// nothing", ""},
		{long + " https://short.example/", "https://short.example/"},
		{"quoted \"https://example.org/q\" end", "https://example.org/q"},
		{"<https://example.org/angle>", "https://example.org/angle"},
		{"বাংলা https://example.org/বাংলা!", "https://example.org/%E0%A6%AC%E0%A6%BE%E0%A6%82%E0%A6%B2%E0%A6%BE"},
	}
	for _, c := range cases {
		got := FirstLink(c.text)
		if (got == nil) != (c.want == "") || (got != nil && *got != c.want) {
			g := "<nil>"
			if got != nil {
				g = *got
			}
			t.Errorf("FirstLink(%q) = %s, want %q", c.text, g, c.want)
		}
	}
}

// FR-8.7: a file name is for display only.
func TestCleanFileName(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"report.pdf", "report.pdf", true},
		{`C:\Users\me\secret plan.docx`, "secret plan.docx", true},
		{"../../etc/passwd", "passwd", true},
		{"evil\u202Egpj.exe", "evilgpj.exe", true},
		{"tab\there\".pdf", "tabhere.pdf", true},
		{"trailing dots...", "trailing dots", true},
		{"   ", "", false},
		{"dir/", "", false},
		{"bad\xffutf8", "", false},
		{strings.Repeat("é", 300), strings.Repeat("é", MaxAttachmentName), true},
	}
	for _, c := range cases {
		got, ok := CleanFileName(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("CleanFileName(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// The stored name always ends in an extension of the detected type.
func TestWithExtension(t *testing.T) {
	cases := []struct {
		name string
		exts []string
		want string
	}{
		{"photo.JPG", []string{".jpg", ".jpeg"}, "photo.JPG"},
		{"photo.png", []string{".jpg", ".jpeg"}, "photo.png.jpg"},
		{"notes", []string{".docx"}, "notes.docx"},
		{strings.Repeat("a", MaxAttachmentName), []string{".pdf"}, strings.Repeat("a", MaxAttachmentName-4) + ".pdf"},
	}
	for _, c := range cases {
		if got := withExtension(c.name, c.exts); got != c.want {
			t.Errorf("withExtension(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}
