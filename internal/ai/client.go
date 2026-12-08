package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"
)

// Client is the provider-agnostic entry point used by the review agent,
// report reviewer, and fix generator. It resolves per-agent models,
// applies call defaults, and meters every call against the per-scan
// budgets.
type Client struct {
	provider Provider
	settings Settings
	meter    *Meter
}

// NewClient validates settings, resolves the API key from env, and builds
// the provider adapter + usage meter.
func NewClient(s Settings) (*Client, error) {
	s, err := s.normalize()
	if err != nil {
		return nil, err
	}
	key := s.apiKey()
	if s.NeedsKey() && key == "" {
		env := s.keyEnvName()
		return nil, fmt.Errorf("llm api key missing: set env %s (or llm.api_key_env to name a different variable)", env)
	}

	return &Client{
		provider: buildProvider(s, key),
		settings: s,
		meter: &Meter{
			maxCalls:  s.MaxCalls,
			maxTokens: s.TokenBudget,
			logw:      s.UsageLog,
			provider:  s.Provider,
		},
	}, nil
}

// buildProvider constructs the adapter for normalized settings.
// Shared by NewClient and RunDoctor so resolution is identical.
func buildProvider(s Settings, key string) Provider {
	switch s.Provider {
	case ProviderAnthropicCompat:
		return newAnthropicCompat(s.BaseURL, key, s.Timeout, s.MaxRetries, s.SessionID)
	case ProviderOllama:
		return newOpenAICompat(ProviderOllama, s.BaseURL, key, s.Timeout, s.MaxRetries, s.SessionID)
	default:
		return newOpenAICompat(ProviderOpenAICompat, s.BaseURL, key, s.Timeout, s.MaxRetries, s.SessionID)
	}
}

// Provider exposes the underlying adapter (mainly for tests/doctor).
func (c *Client) Provider() Provider { return c.provider }

// Settings returns a copy of the resolved settings.
func (c *Client) Settings() Settings { return c.settings }

// ModelFor resolves the effective model for an agent: per-agent override
// wins over the shared default.
func (c *Client) ModelFor(agent string) string {
	return c.settings.ModelFor(agent)
}

// Meter returns usage statistics gathered so far.
func (c *Client) Meter() *Meter { return c.meter }

// Complete performs one chat completion: fills request defaults, enforces
// budgets, dispatches, and records usage.
func (c *Client) Complete(ctx context.Context, req Request) (Response, error) {
	if req.Model == "" {
		req.Model = c.ModelFor(req.Agent)
	}
	if req.Model == "" {
		return Response{}, fmt.Errorf("llm model not configured: set llm.model or agents.<agent>.model")
	}
	if req.MaxTokens == 0 {
		req.MaxTokens = c.settings.MaxTokens
	}
	if req.Temperature == nil {
		req.Temperature = c.settings.Temperature
	}

	if err := c.meter.beforeCall(); err != nil {
		return Response{}, err
	}
	start := time.Now()
	resp, err := c.provider.Complete(ctx, req)
	c.meter.afterCall(callRecord{
		Agent:     req.Agent,
		Model:     firstNonEmpty(resp.Model, req.Model),
		Provider:  c.provider.Name(),
		Duration:  time.Since(start),
		Usage:     resp.Usage,
		ReqTokens: estimateTokens(req),
		RespRunes: len(resp.Content),
		ToolCalls: len(resp.ToolCalls),
		Err:       errString(err),
	})
	return resp, err
}

func estimateTokens(req Request) int {
	n := 0
	for _, m := range req.Messages {
		n += len(m.Content) + len(m.Name)
		for _, tc := range m.ToolCalls {
			n += len(tc.Arguments) + len(tc.Name)
		}
	}
	for _, t := range req.Tools {
		n += len(t.Name) + len(t.Description)
	}
	// ~4 chars/token, rounded up — deliberately crude; providers that
	// report usage overwrite this with exact counts.
	return (n + 3) / 4
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return RedactSecrets(err.Error())
}

func firstNonEmpty(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

// --- usage meter ---

// CallRecord is one structured usage-log entry (JSON line on UsageLog).
type CallRecord struct {
	Timestamp        string `json:"ts"`
	Agent            string `json:"agent,omitempty"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	TotalTokens      int    `json:"total_tokens"`
	EstPromptTokens  int    `json:"est_prompt_tokens,omitempty"`
	DurationMs       int64  `json:"duration_ms"`
	ToolCalls        int    `json:"tool_calls,omitempty"`
	Error            string `json:"error,omitempty"`
}

// Meter enforces per-scan LLM budgets and emits structured usage records.
// It is safe for concurrent use.
type Meter struct {
	mu        sync.Mutex
	maxCalls  int
	maxTokens int64
	calls     int
	tokens    int64
	logw      io.Writer
	provider  string
}

// beforeCall reserves one call slot when budgets allow. The increment
// happens here (not in afterCall) so concurrent Complete calls can't
// both slip past the cap — reservation is atomic with the check.
func (m *Meter) beforeCall() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.maxCalls > 0 && m.calls >= m.maxCalls {
		return fmt.Errorf("%w: call cap %d reached", ErrBudgetExceeded, m.maxCalls)
	}
	if m.maxTokens > 0 && m.tokens >= m.maxTokens {
		return fmt.Errorf("%w: token budget %d reached", ErrBudgetExceeded, m.maxTokens)
	}
	m.calls++
	return nil
}

// afterCall accounts one attempt (success or failure) and writes the
// usage record. Failed calls still count toward the call cap — they cost
// real tokens/time — but only reported usage adds to the token total;
// when the provider reports nothing we fall back to the estimate.
func (m *Meter) afterCall(rec callRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prompt, completion, total := rec.Usage.PromptTokens, rec.Usage.CompletionTokens, rec.Usage.TotalTokens
	if total == 0 {
		// Provider didn't report usage — estimate so budgets still bite.
		prompt = rec.ReqTokens
		completion = rec.RespRunes / 4
		total = prompt + completion
	}
	m.tokens += int64(total)

	if m.logw == nil {
		return
	}
	out := CallRecord{
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
		Agent:            rec.Agent,
		Provider:         firstNonEmpty(rec.Provider, m.provider),
		Model:            rec.Model,
		PromptTokens:     prompt,
		CompletionTokens: completion,
		TotalTokens:      total,
		EstPromptTokens:  rec.ReqTokens,
		DurationMs:       rec.Duration.Milliseconds(),
		ToolCalls:        rec.ToolCalls,
		Error:            rec.Err,
	}
	line, err := json.Marshal(out)
	if err != nil {
		return
	}
	m.logw.Write(append(line, '\n'))
}

type callRecord struct {
	Agent     string
	Model     string
	Provider  string
	Duration  time.Duration
	Usage     Usage
	ReqTokens int
	RespRunes int
	ToolCalls int
	Err       string
}

// Stats returns accumulated call/token counts.
func (m *Meter) Stats() (calls int, tokens int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls, m.tokens
}
