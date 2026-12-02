package usecase

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// NFR-8.2: post and comment bodies are plain text, trimmed, within their length, with no
// control characters but line breaks and tabs.
func TestCleanText(t *testing.T) {
	tests := []struct {
		name, in, want string
		max            int
		ok             bool
	}{
		{"trimmed", "  hello  ", "hello", 10, true},
		{"line breaks kept, CRLF made LF", "a\r\nb\tc", "a\nb\tc", 10, true},
		{"HTML is kept as text", "<b>x</b>", "<b>x</b>", 10, true},
		{"empty", "   ", "", 10, false},
		{"control character", "bell\a", "", 10, false},
		{"NUL", "a\x00b", "", 10, false},
		{"invalid UTF-8", "a\xffb", "", 10, false},
		{"at the limit, counted in characters", strings.Repeat("ব", 10), strings.Repeat("ব", 10), 10, true},
		{"over the limit", strings.Repeat("a", 11), "", 10, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := CleanText(tt.in, tt.max)
			if ok != tt.ok || (ok && got != tt.want) {
				t.Errorf("CleanText(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.ok)
			}
		})
	}
}

// FR-8.2: a cursor round-trips; anything else is ErrInvalidCursor.
func TestCursor(t *testing.T) {
	at := time.Date(2026, 12, 2, 9, 30, 0, 123456789, time.UTC)
	s := EncodeCursor(domain.Cursor{At: at, ID: "0193a5b2-0000-7000-8000-000000000001"})
	c, err := decodeCursor(&s)
	if err != nil || !c.At.Equal(at) || c.ID != "0193a5b2-0000-7000-8000-000000000001" {
		t.Errorf("round trip = %+v, %v", c, err)
	}
	if c, err := decodeCursor(nil); c != nil || err != nil {
		t.Errorf("nil cursor = %+v, %v", c, err)
	}
	for _, bad := range []string{"!!", "bm9waXBl", EncodeCursor(domain.Cursor{At: at})[:5]} {
		if _, err := decodeCursor(&bad); !errors.Is(err, domain.ErrInvalidCursor) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// AI-5.3: reciprocal rank fusion; a post found both ways ranks first and is a text match,
// a meaning-only one says so, and the list is cut at HybridMax.
func TestFusePosts(t *testing.T) {
	got := FusePosts([]string{"a", "b"}, []string{"c", "b"})
	if len(got) != 3 || got[0] != (Fused{"b", domain.MatchText}) || got[1] != (Fused{"a", domain.MatchText}) || got[2] != (Fused{"c", domain.MatchMeaning}) {
		t.Errorf("fused = %v", got)
	}
	many := make([]string, HybridMax+10)
	for i := range many {
		many[i] = fmt.Sprintf("p%03d", i)
	}
	if n := len(FusePosts(many, nil)); n != HybridMax {
		t.Errorf("cut at %d, want %d", n, HybridMax)
	}
}
