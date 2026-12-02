package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const okAnswer = `{"choices":[{"message":{"role":"assistant","content":"The answer."}}]}`

func client(url string, mod func(*Config)) *Client {
	c := Config{BaseURL: url + "/v1/", Model: "m-1", APIKey: "sk-test-key", Timeout: 500 * time.Millisecond,
		MaxTokens: 100, Temperature: 0.2, JSONMode: true, RetryDelay: time.Millisecond}
	if mod != nil {
		mod(&c)
	}
	return New(c)
}

// The request is the OpenAI-compatible chat completions shape.
func TestRequestShape(t *testing.T) {
	var got map[string]any
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = io.WriteString(w, okAnswer)
	}))
	defer srv.Close()
	answer, err := client(srv.URL, nil).Complete(t.Context(), Request{System: "sys", User: "usr", JSON: true})
	if err != nil || answer != "The answer." {
		t.Fatalf("answer = %q %v", answer, err)
	}
	if path != "/v1/chat/completions" || auth != "Bearer sk-test-key" {
		t.Errorf("path %q auth %q", path, auth)
	}
	msgs, _ := got["messages"].([]any)
	if got["model"] != "m-1" || got["max_tokens"] != float64(100) || got["temperature"] != 0.2 || got["stream"] != false || len(msgs) != 2 {
		t.Errorf("body = %v", got)
	}
	if rf, _ := got["response_format"].(map[string]any); rf["type"] != "json_object" {
		t.Errorf("response_format = %v", got["response_format"])
	}
	first, _ := msgs[0].(map[string]any)
	second, _ := msgs[1].(map[string]any)
	if first["role"] != "system" || first["content"] != "sys" || second["role"] != "user" || second["content"] != "usr" {
		t.Errorf("messages = %v", msgs)
	}
}

// A local Ollama needs no key; JSON mode can be turned off for a provider that refuses it.
func TestNoKeyNoJSONMode(t *testing.T) {
	var auth string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, okAnswer)
	}))
	defer srv.Close()
	c := client(srv.URL, func(c *Config) { c.APIKey, c.JSONMode = "", false })
	if _, err := c.Complete(t.Context(), Request{System: "s", User: "u", JSON: true, MaxTokens: 7}); err != nil {
		t.Fatal(err)
	}
	if auth != "" || bytes.Contains(body, []byte("response_format")) || !bytes.Contains(body, []byte(`"max_tokens":7`)) {
		t.Errorf("auth %q body %s", auth, body)
	}
}

// One retry after a 503 or a 429; none after a 400.
func TestRetry(t *testing.T) {
	tests := []struct {
		first     int
		wantCalls int32
		wantOK    bool
	}{
		{http.StatusServiceUnavailable, 2, true},
		{http.StatusTooManyRequests, 2, true},
		{http.StatusBadRequest, 1, false},
		{http.StatusUnauthorized, 1, false},
	}
	for _, tt := range tests {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 1 {
				w.WriteHeader(tt.first)
				_, _ = io.WriteString(w, `{"error":"echo of the prompt: SECRET"}`)
				return
			}
			_, _ = io.WriteString(w, okAnswer)
		}))
		_, err := client(srv.URL, nil).Complete(t.Context(), Request{System: "s", User: "u"})
		srv.Close()
		if calls.Load() != tt.wantCalls || (err == nil) != tt.wantOK {
			t.Errorf("%d: calls %d err %v", tt.first, calls.Load(), err)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%d: the error repeats the provider's body: %v", tt.first, err)
		}
	}
}

// Only one retry: two failures end the call.
func TestRetryOnce(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	_, err := client(srv.URL, nil).Complete(t.Context(), Request{})
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusBadGateway || calls.Load() != 2 {
		t.Errorf("err %v calls %d", err, calls.Load())
	}
}

// Each attempt has its own timeout; the caller's deadline bounds the whole call.
func TestTimeouts(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release) // before Close, which waits for the handlers
	started := time.Now()
	_, err := client(srv.URL, func(c *Config) { c.Timeout = 100 * time.Millisecond }).Complete(t.Context(), Request{})
	var e *Error
	if !errors.As(err, &e) || !e.Timeout || calls.Load() != 2 {
		t.Errorf("per attempt: err %v calls %d", err, calls.Load())
	}
	if d := time.Since(started); d > 2*time.Second {
		t.Errorf("took %s", d)
	}

	calls.Store(0)
	ctx, cancel := contextWithTimeout(t, 150*time.Millisecond)
	defer cancel()
	started = time.Now()
	_, err = client(srv.URL, func(c *Config) { c.Timeout = time.Second }).Complete(ctx, Request{})
	if !errors.As(err, &e) || !e.Timeout || calls.Load() != 1 {
		t.Errorf("caller's deadline: err %v calls %d", err, calls.Load())
	}
	if d := time.Since(started); d > time.Second {
		t.Errorf("the caller's deadline was not kept: %s", d)
	}
}

func TestBadAnswers(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":   "<html>",
		"no choices": `{"choices":[]}`,
		"empty":      `{"choices":[{"message":{"content":"  "}}]}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		if _, err := client(srv.URL, nil).Complete(t.Context(), Request{}); err == nil {
			t.Errorf("%s: no error", name)
		}
		srv.Close()
	}
	if _, err := client("http://127.0.0.1:1", nil).Complete(t.Context(), Request{}); err == nil {
		t.Error("unreachable: no error")
	}
}

// The logs say how a call went, never what it sent or got, nor the key.
func TestLogsHoldNoText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ANSWER-TEXT"}}]}`)
	}))
	defer srv.Close()
	var logs bytes.Buffer
	c := client(srv.URL, func(c *Config) {
		c.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	if _, err := c.Complete(t.Context(), Request{System: "SYSTEM-TEXT", User: "USER-TEXT"}); err != nil {
		t.Fatal(err)
	}
	out := logs.String()
	for _, s := range []string{"SYSTEM-TEXT", "USER-TEXT", "ANSWER-TEXT", "sk-test-key"} {
		if strings.Contains(out, s) {
			t.Errorf("the log holds %q: %s", s, out)
		}
	}
	if !strings.Contains(out, "latency_ms") {
		t.Errorf("no timing logged: %s", out)
	}
}

func contextWithTimeout(t *testing.T, d time.Duration) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(t.Context(), d)
}
