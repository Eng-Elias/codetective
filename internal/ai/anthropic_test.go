package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type antCapture struct {
	path    string
	apiKey  string
	version string
	payload map[string]any
}

func anthropicServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *antCapture) {
	t.Helper()
	got := &antCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path = r.URL.Path
		got.apiKey = r.Header.Get("x-api-key")
		got.version = r.Header.Get("anthropic-version")
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&got.payload)
		}
		respond(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func cannedAnthropicResponse() map[string]any {
	return map[string]any{
		"id":          "msg_test",
		"model":       "claude-sonnet-4-5",
		"stop_reason": "end_turn",
		"content": []map[string]any{
			{"type": "text", "text": "looks good"},
		},
		"usage": map[string]any{"input_tokens": 20, "output_tokens": 9},
	}
}

func TestAnthropicCompleteRequestShape(t *testing.T) {
	srv, got := anthropicServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, cannedAnthropicResponse())
	})

	p := newAnthropicCompat(srv.URL, "sk-ant-test-key", 5*time.Second, 0, "")
	temp := 0.0
	resp, err := p.Complete(context.Background(), Request{
		Model: "claude-sonnet-4-5",
		Messages: []Message{
			{Role: RoleSystem, Content: "sys prompt one"},
			{Role: RoleSystem, Content: "sys prompt two"},
			{Role: RoleUser, Content: "review this"},
		},
		MaxTokens:   1024,
		Temperature: &temp,
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	if got.path != "/v1/messages" {
		t.Errorf("path = %q, want /v1/messages", got.path)
	}
	if got.apiKey != "sk-ant-test-key" {
		t.Errorf("x-api-key = %q", got.apiKey)
	}
	if got.version != anthropicAPIVersion {
		t.Errorf("anthropic-version = %q", got.version)
	}
	if got.payload["model"] != "claude-sonnet-4-5" {
		t.Errorf("model = %v", got.payload["model"])
	}
	if got.payload["max_tokens"].(float64) != 1024 {
		t.Errorf("max_tokens = %v", got.payload["max_tokens"])
	}
	if got.payload["system"] != "sys prompt one\n\nsys prompt two" {
		t.Errorf("system = %q", got.payload["system"])
	}
	msgs, _ := got.payload["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages len = %d, want 1 (system extracted)", len(msgs))
	}
	first, _ := msgs[0].(map[string]any)
	if first["role"] != "user" {
		t.Errorf("role = %v", first["role"])
	}

	if resp.Content != "looks good" {
		t.Errorf("content = %q", resp.Content)
	}
	if resp.Model != "claude-sonnet-4-5" {
		t.Errorf("model = %q", resp.Model)
	}
	if resp.Usage.PromptTokens != 20 || resp.Usage.CompletionTokens != 9 || resp.Usage.TotalTokens != 29 {
		t.Errorf("usage = %+v", resp.Usage)
	}
	if resp.FinishReason != "end_turn" {
		t.Errorf("finish = %q", resp.FinishReason)
	}
}

func TestAnthropicMaxTokensRequiredFallback(t *testing.T) {
	srv, got := anthropicServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, cannedAnthropicResponse())
	})
	p := newAnthropicCompat(srv.URL, "k", 5*time.Second, 0, "")
	_, err := p.Complete(context.Background(), Request{
		Model:    "claude-sonnet-4-5",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got.payload["max_tokens"].(float64) != anthropicDefaultMaxTokens {
		t.Errorf("max_tokens = %v, want fallback %d", got.payload["max_tokens"], anthropicDefaultMaxTokens)
	}
}

func TestAnthropicToolUseRoundTrip(t *testing.T) {
	srv, got := anthropicServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"model":       "claude-sonnet-4-5",
			"stop_reason": "tool_use",
			"content": []map[string]any{
				{"type": "text", "text": "checking"},
				{"type": "tool_use", "id": "toolu_1", "name": "grep",
					"input": map[string]any{"pattern": "TODO"}},
			},
			"usage": map[string]any{"input_tokens": 5, "output_tokens": 3},
		})
	})
	p := newAnthropicCompat(srv.URL, "k", 5*time.Second, 0, "")
	resp, err := p.Complete(context.Background(), Request{
		Model: "claude-sonnet-4-5",
		Messages: []Message{
			{Role: RoleUser, Content: "find TODOs"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{
				{ID: "toolu_1", Name: "grep", Arguments: `{"pattern":"TODO"}`},
			}},
			{Role: RoleTool, ToolCallID: "toolu_1", Name: "grep", Content: "main.go:12 TODO"},
		},
		Tools: []Tool{{Name: "grep", Description: "search", Parameters: map[string]any{"type": "object"}}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Content != "checking" {
		t.Errorf("content = %q", resp.Content)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "grep" {
		t.Fatalf("tool calls = %+v", resp.ToolCalls)
	}
	if resp.ToolCalls[0].Arguments != `{"pattern":"TODO"}` {
		t.Errorf("args = %q", resp.ToolCalls[0].Arguments)
	}

	// Request side: assistant tool_use + tool_result blocks in user turn
	msgs, _ := got.payload["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages = %d, want user/assistant/user(tool_result)", len(msgs))
	}
	assistant, _ := msgs[1].(map[string]any)
	blocks, _ := assistant["content"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("assistant blocks = %v", assistant["content"])
	}
	b0, _ := blocks[0].(map[string]any)
	if b0["type"] != "tool_use" || b0["id"] != "toolu_1" {
		t.Errorf("assistant block = %v", b0)
	}
	// input must be an object, not a string
	if _, isStr := b0["input"].(string); isStr {
		t.Error("tool_use input should be an object")
	}
	toolTurn, _ := msgs[2].(map[string]any)
	if toolTurn["role"] != "user" {
		t.Errorf("tool result role = %v", toolTurn["role"])
	}
	tblocks, _ := toolTurn["content"].([]any)
	tb0, _ := tblocks[0].(map[string]any)
	if tb0["type"] != "tool_result" || tb0["tool_use_id"] != "toolu_1" {
		t.Errorf("tool_result block = %v", tb0)
	}

	tools, _ := got.payload["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %v", got.payload["tools"])
	}
	tool0, _ := tools[0].(map[string]any)
	if tool0["name"] != "grep" || tool0["input_schema"] == nil {
		t.Errorf("tool = %v", tool0)
	}
}

func TestAnthropicConsecutiveRolesMerge(t *testing.T) {
	srv, got := anthropicServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, cannedAnthropicResponse())
	})
	p := newAnthropicCompat(srv.URL, "k", 5*time.Second, 0, "")
	_, err := p.Complete(context.Background(), Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: "first"},
			{Role: RoleUser, Content: "second"}, // consecutive user — must merge
			{Role: RoleAssistant, Content: "reply"},
			{Role: RoleAssistant, Content: "more"}, // consecutive assistant — must merge
		},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	msgs, _ := got.payload["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want 2 merged turns: %v", len(msgs), msgs)
	}
	u0, _ := msgs[0].(map[string]any)
	if len(u0["content"].([]any)) != 2 {
		t.Errorf("user blocks = %v", u0["content"])
	}
	a0, _ := msgs[1].(map[string]any)
	if len(a0["content"].([]any)) != 2 {
		t.Errorf("assistant blocks = %v", a0["content"])
	}
}

func TestAnthropicListModels(t *testing.T) {
	srv, got := anthropicServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			writeJSON(w, 200, map[string]any{"data": []map[string]any{
				{"id": "claude-sonnet-4-5"}, {"id": "claude-haiku-4-5"},
			}})
			return
		}
		writeJSON(w, 200, cannedAnthropicResponse())
	})
	p := newAnthropicCompat(srv.URL+"/v1", "k", 5*time.Second, 0, "")
	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if got.path != "/v1/models" {
		t.Errorf("path = %q", got.path)
	}
	if len(models) != 2 || models[0] != "claude-sonnet-4-5" {
		t.Errorf("models = %v", models)
	}
}

func TestAnthropicBaseURLV1Normalized(t *testing.T) {
	// User configures .../v1 — adapter must not produce /v1/v1/messages.
	srv, got := anthropicServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, cannedAnthropicResponse())
	})
	p := newAnthropicCompat(srv.URL+"/v1", "k", 5*time.Second, 0, "")
	_, err := p.Complete(context.Background(), Request{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got.path != "/v1/messages" {
		t.Errorf("path = %q — double /v1 bug?", got.path)
	}
}
