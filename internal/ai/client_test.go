package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testOpenAIBackend(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, cannedOpenAIResponse())
	}))
}

func TestNewClientRequiresKeyForHostedProviders(t *testing.T) {
	// Ensure ambient env keys don't leak into the test.
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")

	// No env set — openai-compatible must fail fast with actionable error.
	_, err := NewClient(Settings{Provider: ProviderOpenAICompat, BaseURL: "http://127.0.0.1:1"})
	if err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") {
		t.Fatalf("err = %v, want missing-key error naming OPENAI_API_KEY", err)
	}

	// Anthropic likewise.
	_, err = NewClient(Settings{Provider: ProviderAnthropicCompat, BaseURL: "http://127.0.0.1:1"})
	if err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("err = %v, want missing-key error naming ANTHROPIC_API_KEY", err)
	}
}

func TestNewClientOllamaNeedsNoKey(t *testing.T) {
	c, err := NewClient(Settings{Provider: ProviderOllama, BaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatalf("ollama client: %v", err)
	}
	if c.Provider().Name() != ProviderOllama {
		t.Errorf("provider name = %q", c.Provider().Name())
	}
}

func TestNewClientInvalidProvider(t *testing.T) {
	if _, err := NewClient(Settings{Provider: "bogus"}); err == nil {
		t.Fatal("expected provider validation error")
	}
}

func TestClientModelForAgentOverride(t *testing.T) {
	c, err := NewClient(Settings{
		Provider:    ProviderOllama,
		BaseURL:     "http://127.0.0.1:1",
		Model:       "shared-model",
		AgentModels: map[string]string{"review": "review-model", "triage": "triage-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ModelFor("review"); got != "review-model" {
		t.Errorf("review model = %q", got)
	}
	if got := c.ModelFor("triage"); got != "triage-model" {
		t.Errorf("triage model = %q", got)
	}
	if got := c.ModelFor("fix"); got != "shared-model" {
		t.Errorf("unknown agent falls back to shared = %q", got)
	}
}

func TestClientCompleteFillsDefaults(t *testing.T) {
	var gotModel, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel, _ = body["model"].(string)
		writeJSON(w, 200, cannedOpenAIResponse())
	}))
	t.Cleanup(srv.Close)

	temp := 0.5
	c, err := NewClient(Settings{
		Provider:    ProviderOllama,
		BaseURL:     srv.URL + "/v1",
		Model:       "default-model",
		AgentModels: map[string]string{"review": "agent-model"},
		MaxTokens:   256,
		Temperature: &temp,
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Complete(context.Background(), Request{
		Agent:    "review",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if gotModel != "agent-model" {
		t.Errorf("sent model = %q, want per-agent override", gotModel)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q", gotPath)
	}
	if resp.Content != "hello world" {
		t.Errorf("content = %q", resp.Content)
	}
}

func TestClientCompleteRequiresModel(t *testing.T) {
	c, err := NewClient(Settings{Provider: ProviderOllama, BaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Complete(context.Background(), Request{
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	})
	if err == nil || !strings.Contains(err.Error(), "model") {
		t.Fatalf("err = %v, want model-required error", err)
	}
}

func TestCallBudgetEnforced(t *testing.T) {
	srv := testOpenAIBackend(t)
	t.Cleanup(srv.Close)

	c, err := NewClient(Settings{
		Provider: ProviderOllama,
		BaseURL:  srv.URL + "/v1",
		Model:    "m",
		MaxCalls: 1,
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}
	if _, err := c.Complete(context.Background(), req); err != nil {
		t.Fatalf("first call: %v", err)
	}
	_, err = c.Complete(context.Background(), req)
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("second call err = %v, want ErrBudgetExceeded", err)
	}
	calls, _ := c.Meter().Stats()
	if calls != 1 {
		t.Errorf("meter calls = %d, want 1", calls)
	}
}

func TestTokenBudgetEnforced(t *testing.T) {
	srv := testOpenAIBackend(t)
	t.Cleanup(srv.Close)

	c, err := NewClient(Settings{
		Provider:    ProviderOllama,
		BaseURL:     srv.URL + "/v1",
		Model:       "m",
		TokenBudget: 10, // canned response reports 18 total — first call busts it
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}
	if _, err := c.Complete(context.Background(), req); err != nil {
		t.Fatalf("first call should succeed: %v", err)
	}
	_, err = c.Complete(context.Background(), req)
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("second call err = %v, want ErrBudgetExceeded", err)
	}
	_, tokens := c.Meter().Stats()
	if tokens != 18 {
		t.Errorf("tokens = %d, want 18 (reported usage)", tokens)
	}
}

func TestUsageLogStructured(t *testing.T) {
	srv := testOpenAIBackend(t)
	t.Cleanup(srv.Close)

	var buf bytes.Buffer
	c, err := NewClient(Settings{
		Provider: ProviderOllama,
		BaseURL:  srv.URL + "/v1",
		Model:    "m",
		Timeout:  5 * time.Second,
		UsageLog: &buf,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Complete(context.Background(), Request{
		Agent:    "review",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(buf.String())
	if line == "" {
		t.Fatal("no usage record written")
	}
	var rec CallRecord
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("usage line not JSON: %v\n%s", err, line)
	}
	if rec.Agent != "review" || rec.Provider != ProviderOllama {
		t.Errorf("record = %+v", rec)
	}
	// served model comes from the response when the provider reports it
	if rec.Model != "test-model" {
		t.Errorf("model = %q, want served model test-model", rec.Model)
	}
	if rec.TotalTokens != 18 {
		t.Errorf("total tokens = %d, want 18", rec.TotalTokens)
	}
	if rec.PromptTokens != 11 || rec.CompletionTokens != 7 {
		t.Errorf("token split = %+v", rec)
	}
}

func TestUsageEstimateWhenProviderSilent(t *testing.T) {
	// Provider returns no usage block → meter estimates so budgets bite.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"model":   "m",
			"choices": []map[string]any{{"message": map[string]any{"content": "ok"}, "finish_reason": "stop"}},
		})
	}))
	t.Cleanup(srv.Close)

	var buf bytes.Buffer
	c, err := NewClient(Settings{
		Provider: ProviderOllama, BaseURL: srv.URL + "/v1", Model: "m",
		Timeout: 5 * time.Second, UsageLog: &buf,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Complete(context.Background(), Request{
		Messages: []Message{{Role: RoleUser, Content: "a fairly long prompt to estimate"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var rec CallRecord
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.TotalTokens <= 0 {
		t.Errorf("estimated total = %d, want > 0", rec.TotalTokens)
	}
	if rec.EstPromptTokens <= 0 {
		t.Errorf("est_prompt_tokens = %d", rec.EstPromptTokens)
	}
}

func TestAPIKeyEnvResolution(t *testing.T) {
	t.Setenv("MY_TEST_KEY", "secret-value")
	s := Settings{Provider: ProviderOpenAICompat, BaseURL: "http://127.0.0.1:1", APIKeyEnv: "MY_TEST_KEY"}
	if got := s.apiKey(); got != "secret-value" {
		t.Errorf("apiKey = %q", got)
	}
	// explicit key wins over env
	s.APIKey = "explicit"
	if got := s.apiKey(); got != "explicit" {
		t.Errorf("explicit apiKey = %q", got)
	}
	// provider default env
	t.Setenv("OPENAI_API_KEY", "default-env-key")
	s2 := Settings{Provider: ProviderOpenAICompat, BaseURL: "http://127.0.0.1:1"}
	if got := s2.apiKey(); got != "default-env-key" {
		t.Errorf("default env apiKey = %q", got)
	}
}

func TestSettingsDefaultsApplied(t *testing.T) {
	s := Settings{Provider: ProviderOllama}
	n, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if n.BaseURL != "http://localhost:11434/v1" {
		t.Errorf("ollama base = %q", n.BaseURL)
	}
	s2 := Settings{Provider: ProviderOpenAICompat}
	n2, _ := s2.normalize()
	if n2.BaseURL != "https://api.openai.com/v1" {
		t.Errorf("openai base = %q", n2.BaseURL)
	}
	s3 := Settings{Provider: ProviderAnthropicCompat}
	n3, _ := s3.normalize()
	if n3.BaseURL != "https://api.anthropic.com" {
		t.Errorf("anthropic base = %q", n3.BaseURL)
	}
}
