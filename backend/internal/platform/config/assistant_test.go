package config

import (
	"strings"
	"testing"
	"time"
)

const testAssistantKey = "gsk-test-assistant-key-0123456789" //nolint:gosec // test value, not a credential

// The writing assistant's settings (AI-7, AI-8, NFR-10.2).
func TestLoadAssistant(t *testing.T) {
	dev := map[string]string{"DATABASE_URL": testDBURL, "REDIS_URL": testRedisURL}

	t.Run("not configured: off, defaults", func(t *testing.T) {
		cfg, err := Load(env(dev))
		if err != nil {
			t.Fatal(err)
		}
		a := cfg.Assistant
		if a.Enabled || a.Timeout != DefaultAssistantTimeout || a.MaxOutputTokens != 700 || a.Temperature != 0.2 ||
			!a.JSONMode || a.DailyLimit != 30 || a.DraftInputTokens != 6000 {
			t.Errorf("assistant = %+v", a)
		}
	})
	t.Run("configured", func(t *testing.T) {
		cfg, err := Load(env(with(dev, "ASSISTANT_BASE_URL", " https://api.groq.com/openai/v1/ ", "ASSISTANT_MODEL", "llama-3.3-70b-versatile",
			"ASSISTANT_API_KEY", testAssistantKey, "ASSISTANT_PROVIDER_NAME", "Groq", "ASSISTANT_TIMEOUT", "5s",
			"ASSISTANT_JSON_MODE", "false", "ASSISTANT_TEMPERATURE", "0", "ASSISTANT_DAILY_LIMIT", "10")))
		if err != nil {
			t.Fatal(err)
		}
		a := cfg.Assistant
		if !a.Enabled || a.BaseURL != "https://api.groq.com/openai/v1" || a.Model != "llama-3.3-70b-versatile" ||
			a.APIKey != testAssistantKey || a.ProviderName != "Groq" || a.Timeout != 5*time.Second || a.JSONMode ||
			a.Temperature != 0 || a.DailyLimit != 10 {
			t.Errorf("assistant = %+v", a)
		}
	})
	t.Run("local Ollama in production without a key", func(t *testing.T) {
		if _, err := Load(env(with(prodMail, "ASSISTANT_BASE_URL", "http://localhost:11434/v1", "ASSISTANT_MODEL", "qwen2.5:7b",
			"ASSISTANT_PROVIDER_NAME", "this server (Ollama)"))); err != nil {
			t.Error(err)
		}
	})

	ok := with(dev, "ASSISTANT_BASE_URL", "https://api.example.com/v1", "ASSISTANT_MODEL", "m", "ASSISTANT_PROVIDER_NAME", "Example")
	refusals := []struct {
		name string
		vars map[string]string
		want string
	}{
		{"no model", with(ok, "ASSISTANT_MODEL", ""), "ASSISTANT_MODEL must"},
		{"no provider name", with(ok, "ASSISTANT_PROVIDER_NAME", ""), "ASSISTANT_PROVIDER_NAME must"},
		{"not a URL", with(ok, "ASSISTANT_BASE_URL", "api.example.com"), "ASSISTANT_BASE_URL must"},
		{"credentials in the URL", with(ok, "ASSISTANT_BASE_URL", "https://user:"+testAssistantKey+"@api.example.com/v1"), "ASSISTANT_BASE_URL must"},
		{"key in the query", with(ok, "ASSISTANT_BASE_URL", "https://api.example.com/v1?key="+testAssistantKey), "ASSISTANT_BASE_URL must"},
		{"http in production", with(prodMail, "ASSISTANT_BASE_URL", "http://api.example.com/v1", "ASSISTANT_MODEL", "m", "ASSISTANT_PROVIDER_NAME", "E"), "must use https://"},
		{"key with a space", with(ok, "ASSISTANT_API_KEY", "a b"), "ASSISTANT_API_KEY must"},
		{"timeout too long", with(ok, "ASSISTANT_TIMEOUT", "7s"), "ASSISTANT_TIMEOUT must be at most"},
		{"temperature", with(ok, "ASSISTANT_TEMPERATURE", "3"), "ASSISTANT_TEMPERATURE must"},
		{"output tokens", with(ok, "ASSISTANT_MAX_OUTPUT_TOKENS", "5000"), "ASSISTANT_MAX_OUTPUT_TOKENS must"},
		{"draft budget", with(ok, "ASSISTANT_DRAFT_INPUT_TOKENS", "10"), "ASSISTANT_DRAFT_INPUT_TOKENS must"},
		{"json mode", with(ok, "ASSISTANT_JSON_MODE", "yes"), "ASSISTANT_JSON_MODE must"},
		{"daily limit", with(ok, "ASSISTANT_DAILY_LIMIT", "0"), "ASSISTANT_DAILY_LIMIT must"},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(tt.vars))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
			if err != nil && strings.Contains(err.Error(), testAssistantKey) {
				t.Errorf("error repeats the key: %v", err)
			}
		})
	}
}
