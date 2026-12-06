package ai

import (
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Canonical provider ids accepted in Settings.Provider.
const (
	ProviderOpenAICompat    = "openai-compatible"
	ProviderAnthropicCompat = "anthropic-compatible"
	ProviderOllama          = "ollama"
)

// defaultBaseURLs are used when Settings.BaseURL is empty.
var defaultBaseURLs = map[string]string{
	ProviderOpenAICompat:    "https://api.openai.com/v1",
	ProviderAnthropicCompat: "https://api.anthropic.com",
	ProviderOllama:          "http://localhost:11434/v1",
}

// defaultKeyEnvs are the env vars consulted when Settings.APIKeyEnv is
// empty. Ollama needs no key.
var defaultKeyEnvs = map[string]string{
	ProviderOpenAICompat:    "OPENAI_API_KEY",
	ProviderAnthropicCompat: "ANTHROPIC_API_KEY",
}

// Settings is the resolved AI-layer configuration. APIKey is secret —
// it is never logged; describe settings via Describe() for display.
type Settings struct {
	Provider  string // openai-compatible | anthropic-compatible | ollama
	BaseURL   string // empty = provider default
	APIKeyEnv string // env var NAME holding the key (never the key itself)
	APIKey    string // explicit key — wins over APIKeyEnv; for tests/advanced use

	Model       string            // default model
	AgentModels map[string]string // per-agent overrides: "review" → model, ...

	// SessionID is sent as x-opencode-session (required by OpenCode Go /
	// Console gateways). "auto" resolves to a generated per-run ID in
	// normalize(); empty sends no header.
	SessionID string

	Temperature *float64 // nil = provider default (param omitted)
	MaxTokens   int      // per-call output cap; 0 = provider default
	Timeout     time.Duration
	MaxRetries  int // retries on 429/5xx/transport; 0 = none (config defaults to 2)

	// Cost guardrails — per-scan budgets, 0 = unlimited.
	MaxCalls    int   // total LLM calls
	TokenBudget int64 // total tokens (prompt+completion)

	// UsageLog receives one JSON line per LLM call when non-nil
	// (the CLI wires this to stderr under --verbose).
	UsageLog io.Writer
}

// NeedsKey reports whether the provider requires an API key.
func (s Settings) NeedsKey() bool {
	return s.Provider != ProviderOllama
}

// ModelFor resolves the effective model for an agent: per-agent override
// wins over the shared default.
func (s Settings) ModelFor(agent string) string {
	if m, ok := s.AgentModels[agent]; ok && m != "" {
		return m
	}
	return s.Model
}

// Describe renders a secret-free one-line summary for logs/doctor.
func (s Settings) Describe() string {
	key := "none"
	if s.NeedsKey() {
		if s.APIKey != "" {
			key = "set (explicit)"
		} else if env := s.keyEnvName(); env != "" {
			if os.Getenv(env) != "" {
				key = "set (env " + env + ")"
			} else {
				key = "MISSING env " + env
			}
		}
	}
	return fmt.Sprintf("provider=%s endpoint=%s model=%s key=%s",
		s.Provider, s.resolvedBaseURL(), valueOr(s.Model, "(per-request)"), key)
}

func (s Settings) resolvedBaseURL() string {
	if s.BaseURL != "" {
		return s.BaseURL
	}
	if u, ok := defaultBaseURLs[s.Provider]; ok {
		return u
	}
	return ""
}

func (s Settings) keyEnvName() string {
	if s.APIKeyEnv != "" {
		return s.APIKeyEnv
	}
	return defaultKeyEnvs[s.Provider]
}

func valueOr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

// normalize fills provider defaults and validates. Called by NewClient
// and RunDoctor so both share identical resolution.
func (s Settings) normalize() (Settings, error) {
	s.Provider = strings.ToLower(strings.TrimSpace(s.Provider))
	switch s.Provider {
	case ProviderOpenAICompat, ProviderAnthropicCompat, ProviderOllama:
	default:
		return s, fmt.Errorf("llm provider %q invalid — use %s|%s|%s",
			s.Provider, ProviderOpenAICompat, ProviderAnthropicCompat, ProviderOllama)
	}
	if s.BaseURL == "" {
		s.BaseURL = defaultBaseURLs[s.Provider]
	}
	s.BaseURL = strings.TrimRight(s.BaseURL, "/")
	if s.Timeout <= 0 {
		s.Timeout = 120 * time.Second
	}
	// MaxRetries: 0 means "no retries" — the config layer supplies the
	// default (2); negatives are clamped defensively.
	if s.MaxRetries < 0 {
		s.MaxRetries = 0
	}
	if s.MaxCalls < 0 {
		s.MaxCalls = 0
	}
	if s.TokenBudget < 0 {
		s.TokenBudget = 0
	}
	s.SessionID = strings.TrimSpace(s.SessionID)
	if s.SessionID == "auto" {
		s.SessionID = newSessionID()
	}
	return s, nil
}

// newSessionID generates a stable-per-process session identifier for
// gateways that require x-opencode-session (OpenCode Go/Console).
func newSessionID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("codetective-%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("codetective-%d-%x", time.Now().Unix(), b[:])
}

// apiKey resolves the effective credential: explicit key first, then the
// named env var (Settings.APIKeyEnv or the provider default). The value
// is secret — callers must never log it.
func (s Settings) apiKey() string {
	if s.APIKey != "" {
		return s.APIKey
	}
	env := s.keyEnvName()
	if env == "" {
		return ""
	}
	return os.Getenv(env)
}
