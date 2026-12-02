package config

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Writing assistant defaults (AI-7, AI-8; docs/decisions.md 2026-12-01).
const (
	DefaultAssistantTimeout          = 6 * time.Second
	MaxAssistantTimeout              = 6 * time.Second
	DefaultAssistantMaxOutputTokens  = 700
	MaxAssistantMaxOutputTokens      = 4000
	DefaultAssistantTemperature      = 0.2
	DefaultAssistantDailyLimit       = 30
	DefaultAssistantDraftInputTokens = 6000
	MinAssistantDraftInputTokens     = 500
	MaxAssistantDraftInputTokens     = 100_000
)

// Assistant is the writing assistant's language model: any OpenAI-compatible chat API.
// Enabled is false when ASSISTANT_BASE_URL is empty; then the assistant answers
// assistant_unavailable and nothing else changes (NFR-10.2).
type Assistant struct {
	Enabled          bool
	BaseURL          string
	Model            string
	APIKey           string
	ProviderName     string
	Timeout          time.Duration // per attempt; one retry, both within 13 s (AI-7.1)
	MaxOutputTokens  int
	Temperature      float64
	JSONMode         bool
	DailyLimit       int
	DraftInputTokens int
}

// loadAssistant reads the ASSISTANT_* settings. The key is never repeated in an error, nor
// the base URL (it could hold credentials).
func loadAssistant(cfg *Config, getenv func(string) string, production bool) []error {
	var errs []error
	a := Assistant{
		BaseURL:      strings.TrimRight(strings.TrimSpace(getenv("ASSISTANT_BASE_URL")), "/"),
		Model:        strings.TrimSpace(getenv("ASSISTANT_MODEL")),
		APIKey:       strings.TrimSpace(getenv("ASSISTANT_API_KEY")),
		ProviderName: strings.TrimSpace(getenv("ASSISTANT_PROVIDER_NAME")),
	}
	a.Enabled = a.BaseURL != ""
	if a.Enabled {
		u, err := url.Parse(a.BaseURL)
		switch {
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil:
			errs = append(errs, errors.New("ASSISTANT_BASE_URL must be an http:// or https:// address without credentials or a query, such as https://api.groq.com/openai/v1"))
		case production && u.Scheme != "https" && !isLocalHost(u.Hostname()):
			errs = append(errs, errors.New("ASSISTANT_BASE_URL must use https:// when APP_ENV=production, unless the model runs on this machine"))
		}
		if a.Model == "" || len(a.Model) > 200 || strings.ContainsAny(a.Model, " \t\r\n") {
			errs = append(errs, errors.New("ASSISTANT_MODEL must name the model (1 to 200 characters, no spaces) when ASSISTANT_BASE_URL is set"))
		}
		if a.ProviderName == "" || len([]rune(a.ProviderName)) > 100 {
			errs = append(errs, errors.New("ASSISTANT_PROVIDER_NAME must name who runs the model (1 to 100 characters) when ASSISTANT_BASE_URL is set: users are told who receives their text (AI-8.3)"))
		}
	}
	if strings.ContainsAny(a.APIKey, " \t\r\n") {
		errs = append(errs, errors.New("ASSISTANT_API_KEY must be the key alone, without spaces"))
	}
	var err error
	if a.Timeout, err = parseDuration("ASSISTANT_TIMEOUT", getenv("ASSISTANT_TIMEOUT"), DefaultAssistantTimeout); err != nil {
		errs = append(errs, err)
	} else if a.Timeout > MaxAssistantTimeout {
		errs = append(errs, fmt.Errorf("ASSISTANT_TIMEOUT must be at most %s: two attempts must fit in the 15 s of AI-7.1", MaxAssistantTimeout))
	}
	if a.MaxOutputTokens, err = parsePositive("ASSISTANT_MAX_OUTPUT_TOKENS", getenv("ASSISTANT_MAX_OUTPUT_TOKENS"), DefaultAssistantMaxOutputTokens); err != nil {
		errs = append(errs, err)
	} else if a.MaxOutputTokens > MaxAssistantMaxOutputTokens {
		errs = append(errs, fmt.Errorf("ASSISTANT_MAX_OUTPUT_TOKENS must be at most %d", MaxAssistantMaxOutputTokens))
	}
	if a.Temperature, err = parseFloat("ASSISTANT_TEMPERATURE", getenv("ASSISTANT_TEMPERATURE"), DefaultAssistantTemperature); err != nil {
		errs = append(errs, err)
	} else if a.Temperature < 0 || a.Temperature > 2 {
		errs = append(errs, errors.New("ASSISTANT_TEMPERATURE must be from 0 to 2"))
	}
	a.JSONMode = true
	if raw := strings.TrimSpace(getenv("ASSISTANT_JSON_MODE")); raw != "" {
		if a.JSONMode, err = strconv.ParseBool(raw); err != nil || (raw != "true" && raw != "false") {
			errs = append(errs, fmt.Errorf("ASSISTANT_JSON_MODE must be true or false, got %q", raw))
		}
	}
	if a.DailyLimit, err = parsePositive("ASSISTANT_DAILY_LIMIT", getenv("ASSISTANT_DAILY_LIMIT"), DefaultAssistantDailyLimit); err != nil {
		errs = append(errs, err)
	}
	if a.DraftInputTokens, err = parsePositive("ASSISTANT_DRAFT_INPUT_TOKENS", getenv("ASSISTANT_DRAFT_INPUT_TOKENS"), DefaultAssistantDraftInputTokens); err != nil {
		errs = append(errs, err)
	} else if a.DraftInputTokens < MinAssistantDraftInputTokens || a.DraftInputTokens > MaxAssistantDraftInputTokens {
		errs = append(errs, fmt.Errorf("ASSISTANT_DRAFT_INPUT_TOKENS must be from %d to %d", MinAssistantDraftInputTokens, MaxAssistantDraftInputTokens))
	}
	cfg.Assistant = a
	return errs
}
