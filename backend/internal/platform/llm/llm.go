// Package llm is a client of an OpenAI-compatible chat completions API (POST
// {base}/chat/completions), the one interface local Ollama, hosted free tiers and paid
// providers all offer (docs/decisions.md 2026-12-01, SRS 8.2 still open). Standard library
// only. It never logs or returns the prompt or the answer in an error, and never the key.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Defaults.
const (
	DefaultTimeout     = 6 * time.Second
	DefaultMaxTokens   = 700
	DefaultTemperature = 0.2
	// maxResponseBytes caps what is read of an answer.
	maxResponseBytes = 1 << 20
	retryDelay       = 300 * time.Millisecond
)

// Config is the client's settings. APIKey may be empty (a local Ollama needs none).
type Config struct {
	BaseURL     string // such as https://api.groq.com/openai/v1 or http://localhost:11434/v1
	Model       string
	APIKey      string
	Timeout     time.Duration // per attempt
	MaxTokens   int
	Temperature float64
	// JSONMode sends response_format json_object when a request asks for JSON; turn it off
	// for a provider that refuses the field.
	JSONMode   bool
	RetryDelay time.Duration // tests shorten it
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// Client calls the chat completions API.
type Client struct {
	c Config
}

// New returns a Client.
func New(c Config) *Client {
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	if c.MaxTokens <= 0 {
		c.MaxTokens = DefaultMaxTokens
	}
	if c.RetryDelay <= 0 {
		c.RetryDelay = retryDelay
	}
	if c.HTTPClient == nil {
		// No client-wide timeout: each attempt has its own context deadline.
		c.HTTPClient = &http.Client{}
	}
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	return &Client{c: c}
}

// Model is the model name the client asks for.
func (c *Client) Model() string { return c.c.Model }

// Request is one chat: a system and a user message. MaxTokens 0 means the client's.
type Request struct {
	System    string
	User      string
	MaxTokens int
	JSON      bool
}

// Error is a failed call. It says what failed, never what was sent or answered.
type Error struct {
	Status    int  // the HTTP status, 0 when there was no answer
	Timeout   bool // the attempt or the caller's deadline ended
	Retryable bool
	reason    string
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("llm: %s (status %d)", e.reason, e.Status)
	}
	return "llm: " + e.reason
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type string `json:"type"`
}

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []message       `json:"messages"`
	Temperature    float64         `json:"temperature"`
	MaxTokens      int             `json:"max_tokens"`
	Stream         bool            `json:"stream"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

// Complete sends the chat and returns the answer's text. It tries again once after a
// network error, a 429 or a 5xx, when the caller's context leaves time.
func (c *Client) Complete(ctx context.Context, r Request) (string, error) {
	body, err := c.body(r)
	if err != nil {
		return "", err
	}
	var last error
	for attempt := 1; attempt <= 2; attempt++ {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return "", &Error{Timeout: true, reason: "deadline reached before the retry"}
			case <-time.After(c.c.RetryDelay):
			}
		}
		started := time.Now()
		answer, err := c.attempt(ctx, body)
		var e *Error
		status := 0
		if errors.As(err, &e) {
			status = e.Status
		}
		c.c.Logger.DebugContext(ctx, "llm call", slog.Int("attempt", attempt), slog.Int("status", status),
			slog.Int64("latency_ms", time.Since(started).Milliseconds()), slog.Bool("ok", err == nil))
		if err == nil {
			return answer, nil
		}
		last = err
		if e == nil || !e.Retryable || ctx.Err() != nil {
			break
		}
	}
	return "", last
}

func (c *Client) body(r Request) ([]byte, error) {
	maxTokens := r.MaxTokens
	if maxTokens <= 0 {
		maxTokens = c.c.MaxTokens
	}
	req := chatRequest{
		Model:       c.c.Model,
		Messages:    []message{{Role: "system", Content: r.System}, {Role: "user", Content: r.User}},
		Temperature: c.c.Temperature,
		MaxTokens:   maxTokens,
	}
	if r.JSON && c.c.JSONMode {
		req.ResponseFormat = &responseFormat{Type: "json_object"}
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, &Error{reason: "request not encoded"}
	}
	return b, nil
}

func (c *Client) attempt(ctx context.Context, body []byte) (string, error) {
	actx, cancel := context.WithTimeout(ctx, c.c.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(actx, http.MethodPost, c.c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", &Error{reason: "request not built"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.c.APIKey)
	}
	resp, err := c.c.HTTPClient.Do(req)
	if err != nil {
		// The error may quote the URL, never the body or the key; it is not passed on.
		if actx.Err() != nil {
			// A timed-out attempt may succeed again when the caller's deadline allows.
			return "", &Error{Timeout: true, Retryable: ctx.Err() == nil, reason: "no answer in time"}
		}
		return "", &Error{Retryable: true, reason: "provider not reachable"}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return "", &Error{Status: resp.StatusCode, Retryable: retry, reason: "provider refused the request"}
	}
	var out chatResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&out); err != nil {
		if actx.Err() != nil {
			return "", &Error{Timeout: true, Retryable: ctx.Err() == nil, reason: "no answer in time"}
		}
		return "", &Error{Status: resp.StatusCode, reason: "answer not readable"}
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		return "", &Error{Status: resp.StatusCode, reason: "empty answer"}
	}
	return out.Choices[0].Message.Content, nil
}
