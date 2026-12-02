package linkpreview

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// FR-8.8: only og:title, og:site_name, og:description and og:image of the head are read, as
// plain text.
func TestParse(t *testing.T) {
	base := mustURL(t, "https://news.example.org/a/b.html")
	long := strings.Repeat("x", 400)
	cases := []struct {
		name, html, charset      string
		wantErr                  error
		title, site, desc, image string
	}{
		{name: "full card", html: `<html><head>
			<meta property="og:title" content="A &amp; B &lt;script&gt;">
			<meta property="og:site_name" content="Example News">
			<meta property="og:description" content="  Line one
			line   two  ">
			<meta property="og:image" content="/img/c.png">
			</head><body><meta property="og:title" content="not this"></body></html>`,
			title: "A & B <script>", site: "Example News", desc: "Line one line two", image: "https://news.example.org/img/c.png"},
		{name: "name attribute and first wins", html: `<meta name="og:title" content="First"><meta property="og:title" content="Second">`, title: "First"},
		{name: "no og:title", html: `<head><title>Plain title</title><meta property="og:description" content="d"></head>`, wantErr: ErrNoCard},
		{name: "blank og:title", html: `<meta property="og:title" content="  ">`, wantErr: ErrNoCard},
		{name: "body ends the head", html: `<head></head><body><meta property="og:title" content="late"></body>`, wantErr: ErrNoCard},
		{name: "control and bidi characters removed", html: "<meta property=\"og:title\" content=\"Safe\u202eevil\u0007 text\">", title: "Safeevil text"},
		{name: "title truncated", html: `<meta property="og:title" content="` + long + `">`, title: long[:MaxTitle]},
		{name: "image javascript refused", html: `<meta property="og:title" content="T"><meta property="og:image" content="javascript:alert(1)">`, title: "T"},
		{name: "image with password refused", html: `<meta property="og:title" content="T"><meta property="og:image" content="https://u:p@cdn.example.org/i.png">`, title: "T"},
		{name: "image protocol-relative", html: `<meta property="og:title" content="T"><meta property="og:image" content="//cdn.example.org/i.png">`, title: "T", image: "https://cdn.example.org/i.png"},
		{name: "header charset not UTF-8", html: `<meta property="og:title" content="T">`, charset: "iso-8859-1", wantErr: ErrCharset},
		{name: "meta charset not UTF-8", html: `<meta charset="windows-1252"><meta property="og:title" content="T">`, wantErr: ErrCharset},
		{name: "http-equiv charset not UTF-8", html: `<meta http-equiv="Content-Type" content="text/html; charset=shift_jis"><meta property="og:title" content="T">`, wantErr: ErrCharset},
		{name: "UTF-8 declared", html: `<meta charset="UTF-8"><meta property="og:title" content="Ünïcode ✓">`, charset: "utf-8", title: "Ünïcode ✓"},
		{name: "invalid UTF-8 replaced", html: "<meta property=\"og:title\" content=\"bad\xff byte\">", title: "bad� byte"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			card, err := Parse([]byte(c.html), c.charset, base)
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err = %v, want %v", err, c.wantErr)
			}
			if err != nil {
				return
			}
			if card.Title != c.title || card.ImageURL != c.image {
				t.Errorf("title %q image %q; want %q %q", card.Title, card.ImageURL, c.title, c.image)
			}
			if got := deref(card.SiteName); got != c.site {
				t.Errorf("site %q, want %q", got, c.site)
			}
			if got := deref(card.Description); got != c.desc {
				t.Errorf("description %q, want %q", got, c.desc)
			}
		})
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Parse reads at most maxTokens tokens of a page, so a huge head costs bounded work.
func TestParseStopsEarly(t *testing.T) {
	page := strings.Repeat("<i>", maxTokens+10) + `<meta property="og:title" content="too late">`
	if _, err := Parse([]byte(page), "", mustURL(t, "https://example.org/")); !errors.Is(err, ErrNoCard) {
		t.Errorf("err = %v, want ErrNoCard", err)
	}
}
