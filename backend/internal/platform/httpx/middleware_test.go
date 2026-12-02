package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/logging"
)

// logLines decodes the JSON log lines.
func logLines(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

// Every 500 logs exactly one ERROR line with the request ID and its cause; a request that
// did not fail logs one INFO line.
func TestAccessLogFailures(t *testing.T) {
	const bodyMarker = "body-secret-7c1d"
	pgErr := &pgconn.PgError{Severity: "ERROR", Code: "22P02", Message: `invalid input syntax for type integer: "` + bodyMarker + `"`}
	tests := []struct {
		name      string
		handler   http.HandlerFunc
		status    int
		level     string
		wantError string // substring of the error attribute; "" for none
		stack     bool
	}{
		{"ok", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }, 200, "INFO", "", false},
		{"503 is not a failure to log", func(w http.ResponseWriter, _ *http.Request) {
			WriteError(w, http.StatusServiceUnavailable, CodeServiceUnavailable, "later")
		}, 503, "INFO", "", false},
		{"500 with its error", func(w http.ResponseWriter, r *http.Request) {
			if !SetError(r.Context(), fmt.Errorf("record assistant consent: %w", pgErr)) {
				t.Error("SetError found no access log")
			}
			WriteError(w, http.StatusInternalServerError, CodeInternal, "An unexpected error occurred.")
		}, 500, "ERROR", "record assistant consent: postgres error SQLSTATE 22P02", false},
		{"500 written without an error", func(w http.ResponseWriter, _ *http.Request) {
			WriteError(w, http.StatusInternalServerError, CodeInternal, "An unexpected error occurred.")
		}, 500, "ERROR", noErrorRecorded, false},
		{"error after the header was sent", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			SetError(r.Context(), errors.New("encode response: broken pipe"))
		}, 200, "ERROR", "encode response: broken pipe", false},
		{"panic", func(http.ResponseWriter, *http.Request) { panic("boom") }, 500, "ERROR", "panic recovered: boom", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(logging.NewHandler(slog.NewJSONHandler(&logs, nil)))
			h := RequestID(AccessLog(logger)(Recover(logger)(tt.handler)))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/x?token=abc", strings.NewReader(bodyMarker)))
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}
			lines := logLines(t, &logs)
			if len(lines) != 1 {
				t.Fatalf("got %d log lines, want 1:\n%s", len(lines), logs.String())
			}
			e := lines[0]
			if e["msg"] != "request" || e["level"] != tt.level || e["status"] != float64(tt.status) {
				t.Errorf("line = %v, want msg request, level %s, status %d", e, tt.level, tt.status)
			}
			if e["request_id"] != rec.Header().Get(RequestIDHeader) || e["request_id"] == "" {
				t.Errorf("request_id = %v, want %q", e["request_id"], rec.Header().Get(RequestIDHeader))
			}
			got, _ := e["error"].(string)
			if tt.wantError == "" && got != "" || !strings.Contains(got, tt.wantError) {
				t.Errorf("error = %q, want it to contain %q", got, tt.wantError)
			}
			if _, ok := e["stack"]; ok != tt.stack {
				t.Errorf("stack present = %v, want %v", ok, tt.stack)
			}
			if out := logs.String(); strings.Contains(out, bodyMarker) || strings.Contains(out, "token=abc") {
				t.Errorf("the log repeats what was sent:\n%s", out)
			}
		})
	}
}

// Outside AccessLog, SetError reports that nobody will log the error.
func TestSetErrorWithoutAccessLog(t *testing.T) {
	if SetError(t.Context(), errors.New("x")) {
		t.Error("SetError = true without an access log")
	}
}

func TestSafeError(t *testing.T) {
	pg := &pgconn.PgError{Severity: "ERROR", Code: "23505", Message: `duplicate key value: "ada@example.org"`,
		ConstraintName: "users_email_key", TableName: "users"}
	tests := []struct {
		err  error
		want string
	}{
		{errors.New("plain"), "plain"},
		{fmt.Errorf("create user: %w", pg), "create user: postgres error SQLSTATE 23505 constraint users_email_key table users"},
		{pg, "postgres error SQLSTATE 23505 constraint users_email_key table users"},
	}
	for _, tt := range tests {
		if got := SafeError(tt.err); got != tt.want {
			t.Errorf("SafeError(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}
