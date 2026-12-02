package main

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	assistantdomain "github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
)

// okAssistant answers the assistant operations so the router tests reach the handlers. The
// compile ID picks the error an explanation gets.
type okAssistant struct{}

const okAssistantRequestID = "0192f0a0-0000-7000-8000-00000000a551"

var okAssistantReset = time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)

func (okAssistant) ConsentStatus(context.Context, string) (assistantdomain.ConsentStatus, error) {
	return assistantdomain.ConsentStatus{NoticeVersion: okNoticeVersion, Available: true, Provider: "Example", Notice: "notice text"}, nil
}

// okNoticeVersion is the stub's current notice version.
const okNoticeVersion = "0123456789abcdef0123456789abcdef"

func (okAssistant) AcceptConsent(_ context.Context, _, version string) (assistantdomain.ConsentStatus, error) {
	if version != okNoticeVersion {
		return assistantdomain.ConsentStatus{}, assistantdomain.ErrNoticeChanged
	}
	at := time.Now()
	return assistantdomain.ConsentStatus{Accepted: true, AcceptedAt: &at, NoticeVersion: okNoticeVersion, Available: true, Provider: "Example", Notice: "n"}, nil
}

func (okAssistant) WithdrawConsent(context.Context, string) error { return nil }

func (okAssistant) Usage(context.Context, string) (assistantdomain.Usage, error) {
	return assistantdomain.Usage{Available: true, Consented: true, Limit: 30, Used: 4, Remaining: 26, ResetsAt: okAssistantReset}, nil
}

func (okAssistant) Explain(_ context.Context, _, _, compileID string) (assistantdomain.Explanation, error) {
	switch compileID {
	case "consent":
		return assistantdomain.Explanation{}, assistantdomain.ErrConsentRequired
	case "limit":
		return assistantdomain.Explanation{}, &assistantdomain.LimitError{ResetsAt: time.Now().Add(90 * time.Second)}
	case "down":
		return assistantdomain.Explanation{}, assistantdomain.ErrUnavailable
	case "viewer":
		return assistantdomain.Explanation{}, assistantdomain.ErrForbidden
	case "gone":
		return assistantdomain.Explanation{}, assistantdomain.ErrCompileNotFound
	case "clean":
		return assistantdomain.Explanation{}, assistantdomain.ErrNoError
	}
	return assistantdomain.Explanation{RequestID: okAssistantRequestID, Text: "Misspelled.", Model: "m", Label: assistantdomain.Label,
		Fix: &assistantdomain.Fix{File: "main.tex", FromLine: 3, ToLine: 3, Original: `\end{itemiz}`, Replacement: `\end{itemize}`}}, nil
}

func (okAssistant) Draft(_ context.Context, _, _ string, kind assistantdomain.DraftKind) (assistantdomain.Draft, error) {
	d := assistantdomain.Draft{RequestID: okAssistantRequestID, Kind: kind, Model: "m", Label: assistantdomain.Label}
	if kind == assistantdomain.DraftKeywords {
		d.Keywords = []string{"graphs", "learning"}
	} else {
		d.Text = "A drafted text."
	}
	return d, nil
}

func (okAssistant) RecordOutcome(_ context.Context, _, requestID string, _ assistantdomain.Outcome) error {
	if requestID != okAssistantRequestID {
		return assistantdomain.ErrNotFound
	}
	return nil
}

// The assistant routes: their codes, the AI-generated label, and the limit's Retry-After.
func TestAssistantRoutes(t *testing.T) {
	router := testRouter()
	const c = "/api/v1/projects/" + okProjectID + "/compiles/"
	const d = "/api/v1/projects/" + okProjectID + "/assistant/drafts"
	tests := []struct {
		name, method, path, body string
		cookie                   bool
		want                     int
		wantBody                 string
	}{
		{"explain", http.MethodPost, c + okCompileID + "/explain", "", true, http.StatusOK, `"label":"AI-generated"`},
		{"explain has the fix", http.MethodPost, c + okCompileID + "/explain", "", true, http.StatusOK, `"replacement":"\\end{itemize}"`},
		{"explain without a session", http.MethodPost, c + okCompileID + "/explain", "", false, http.StatusUnauthorized, ""},
		{"consent required", http.MethodPost, c + "consent/explain", "", true, http.StatusForbidden, `"code":"consent_required"`},
		{"viewer", http.MethodPost, c + "viewer/explain", "", true, http.StatusForbidden, `"code":"forbidden"`},
		{"limit", http.MethodPost, c + "limit/explain", "", true, http.StatusTooManyRequests, `"code":"assistant_limit_reached"`},
		{"unavailable", http.MethodPost, c + "down/explain", "", true, http.StatusServiceUnavailable, `"code":"assistant_unavailable"`},
		{"compile gone", http.MethodPost, c + "gone/explain", "", true, http.StatusNotFound, "This compile does not exist."},
		{"no error", http.MethodPost, c + "clean/explain", "", true, http.StatusConflict, `"code":"no_error_to_explain"`},
		{"draft", http.MethodPost, d, `{"kind":"abstract"}`, true, http.StatusOK, `"text":"A drafted text."`},
		{"draft keywords", http.MethodPost, d, `{"kind":"keywords"}`, true, http.StatusOK, `"keywords":["graphs","learning"]`},
		{"draft label", http.MethodPost, d, `{"kind":"title"}`, true, http.StatusOK, `"label":"AI-generated"`},
		{"draft bad kind", http.MethodPost, d, `{"kind":"poem"}`, true, http.StatusBadRequest, `"field":"kind"`},
		{"draft unknown field", http.MethodPost, d, `{"kind":"title","text":"x"}`, true, http.StatusBadRequest, ""},
		{"outcome", http.MethodPost, "/api/v1/assistant/requests/" + okAssistantRequestID + "/outcome", `{"outcome":"edited"}`, true, http.StatusNoContent, ""},
		{"outcome bad", http.MethodPost, "/api/v1/assistant/requests/" + okAssistantRequestID + "/outcome", `{"outcome":"liked"}`, true, http.StatusBadRequest, `"field":"outcome"`},
		{"outcome unknown", http.MethodPost, "/api/v1/assistant/requests/other/outcome", `{"outcome":"accepted"}`, true, http.StatusNotFound, ""},
		{"consent", http.MethodGet, "/api/v1/me/assistant-consent", "", true, http.StatusOK, `"provider":"Example"`},
		{"accept", http.MethodPost, "/api/v1/me/assistant-consent", `{"noticeVersion":"0123456789abcdef0123456789abcdef"}`, true, http.StatusOK, `"accepted":true`},
		{"accept an old notice", http.MethodPost, "/api/v1/me/assistant-consent", `{"noticeVersion":"ffffffffffffffffffffffffffffffff"}`, true, http.StatusConflict, `"code":"notice_changed"`},
		{"accept a malformed version", http.MethodPost, "/api/v1/me/assistant-consent", `{"noticeVersion":"1"}`, true, http.StatusBadRequest, `"field":"noticeVersion"`},
		{"withdraw", http.MethodDelete, "/api/v1/me/assistant-consent", "", true, http.StatusNoContent, ""},
		{"status", http.MethodGet, "/api/v1/me/assistant", "", true, http.StatusOK, `"remaining":26`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			role := ""
			if tt.cookie {
				role = "researcher"
			}
			var body io.Reader
			ct := ""
			if tt.body != "" {
				body, ct = strings.NewReader(tt.body), "application/json"
			}
			rec := sendAs(t, router, tt.method, tt.path, body, ct, role)
			if rec.Code != tt.want || !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Fatalf("status = %d, body %s; want %d with %q", rec.Code, rec.Body, tt.want, tt.wantBody)
			}
			if tt.name == "limit" {
				wait, err := strconv.Atoi(rec.Header().Get("Retry-After"))
				if err != nil || wait < 85 || wait > 90 || !strings.Contains(rec.Body.String(), `"resetsAt"`) {
					t.Errorf("Retry-After = %q, body %s", rec.Header().Get("Retry-After"), rec.Body)
				}
			}
		})
	}
}
