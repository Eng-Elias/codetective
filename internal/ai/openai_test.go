package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// openAIServer returns a mock that records the last chat request and
// replies with a canned completion.
func openAIServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *struct {
	path    string
	auth    string
	session string
	payload map[string]any
}) {
	t.Helper()
	var got struct {
		path    string
		auth    string
		session string
		payload map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path = r.URL.Path
		got.auth = r.Header.Get("Authorization")
		got.session = r.Header.Get("x-opencode-session")
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&got.payload)
		}
		respond(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func cannedOpenAIResponse() map[string]any {
	return map[string]any{
		"id":    "chatcmpl-test",
		"model": "test-model",
		"choices": []map[string]any{{
			"index": 0,
			"message": map[string]any{
				"role":    "assistant",
				"content": "hello world",
			},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens":     11,
			"completion_tokens": 7,
			"total_tokens":      18,
		},
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestOpenAICompleteRequestShape(t *testing.T) {
	srv, got := openAIServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, cannedOpenAIResponse())
	})

	p := newOpenAICompat("openai-compatible", srv.URL+"/v1", "sk-test-secret-key-123", 5*time.Second, 0, "")
	temp := 0.0
	resp, err := p.Complete(context.Background(), Request{
		Model: "gpt-5-mini",
		Messages: []Message{
			{Role: RoleSystem, Content: "you are a reviewer"},
			{Role: RoleUser, Content: "review this"},
		},
		MaxTokens:   512,
		Temperature: &temp,
		Tools: []Tool{{
			Name:        "read_file",
			Description: "read a file",
			Parameters:  map[string]any{"type": "object"},
		}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	if got.path != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", got.path)
	}
	if got.auth != "Bearer sk-test-secret-key-123" {
		t.Errorf("auth = %q", got.auth)
	}
	if got.payload["model"] != "gpt-5-mini" {
		t.Errorf("model = %v", got.payload["model"])
	}
	if got.payload["max_tokens"].(float64) != 512 {
		t.Errorf("max_tokens = %v", got.payload["max_tokens"])
	}
	if got.payload["temperature"].(float64) != 0 {
		t.Errorf("temperature = %v", got.payload["temperature"])
	}
	msgs, _ := got.payload["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages len = %d, want 2", len(msgs))
	}
	tools, _ := got.payload["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools len = %d, want 1", len(tools))
	}

	if resp.Content != "hello world" {
		t.Errorf("content = %q", resp.Content)
	}
	if resp.Model != "test-model" {
		t.Errorf("model = %q", resp.Model)
	}
	if resp.Usage.TotalTokens != 18 || resp.Usage.PromptTokens != 11 {
		t.Errorf("usage = %+v", resp.Usage)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("finish = %q", resp.FinishReason)
	}
}

func TestOpenAICompleteToolCalls(t *testing.T) {
	srv, _ := openAIServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"model": "m",
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":    "assistant",
					"content": "",
					"tool_calls": []map[string]any{{
						"id":   "call_1",
						"type": "function",
						"function": map[string]any{
							"name":      "grep",
							"arguments": `{"pattern":"TODO"}`,
						},
					}},
				},
				"finish_reason": "tool_calls",
			}},
			"usage": map[string]any{"total_tokens": 5},
		})
	})
	p := newOpenAICompat("openai-compatible", srv.URL+"/v1", "", 5*time.Second, 0, "")
	resp, err := p.Complete(context.Background(), Request{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "find TODOs"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(resp.ToolCalls))
	}
	tc := resp.ToolCalls[0]
	if tc.ID != "call_1" || tc.Name != "grep" || tc.Arguments != `{"pattern":"TODO"}` {
		t.Errorf("tool call = %+v", tc)
	}
}

func TestOpenAIMessagesMapping(t *testing.T) {
	srv, got := openAIServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, cannedOpenAIResponse())
	})
	p := newOpenAICompat("openai-compatible", srv.URL+"/v1", "", 5*time.Second, 0, "")
	_, err := p.Complete(context.Background(), Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: "do it"},
			{Role: RoleAssistant, Content: "calling tool", ToolCalls: []ToolCall{
				{ID: "c1", Name: "read_file", Arguments: `{"path":"a.go"}`},
			}},
			{Role: RoleTool, ToolCallID: "c1", Name: "read_file", Content: "file body"},
		},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	msgs, _ := got.payload["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages = %d, want 3", len(msgs))
	}
	assistant, _ := msgs[1].(map[string]any)
	calls, _ := assistant["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("assistant tool_calls = %v", assistant["tool_calls"])
	}
	toolMsg, _ := msgs[2].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "c1" {
		t.Errorf("tool message = %v", toolMsg)
	}
}

func TestOpenAIMinimalParamsOmitted(t *testing.T) {
	srv, got := openAIServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, cannedOpenAIResponse())
	})
	p := newOpenAICompat("openai-compatible", srv.URL+"/v1", "", 5*time.Second, 0, "")
	_, err := p.Complete(context.Background(), Request{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if _, ok := got.payload["max_tokens"]; ok {
		t.Error("max_tokens should be omitted when 0")
	}
	if _, ok := got.payload["temperature"]; ok {
		t.Error("temperature should be omitted when nil")
	}
	if _, ok := got.payload["tools"]; ok {
		t.Error("tools should be omitted when empty")
	}
}

func TestOpenAIContentPartsArray(t *testing.T) {
	srv, _ := openAIServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"model": "m",
			"choices": []map[string]any{{
				"message": map[string]any{
					"role": "assistant",
					"content": []map[string]any{
						{"type": "text", "text": "part one "},
						{"type": "text", "text": "part two"},
					},
				},
				"finish_reason": "stop",
			}},
		})
	})
	p := newOpenAICompat("openai-compatible", srv.URL+"/v1", "", 5*time.Second, 0, "")
	resp, err := p.Complete(context.Background(), Request{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Content != "part one part two" {
		t.Errorf("content = %q", resp.Content)
	}
}

func TestOpenAIListModels(t *testing.T) {
	srv, got := openAIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			writeJSON(w, 200, map[string]any{"data": []map[string]any{{"id": "gpt-5-mini"}, {"id": "gpt-5"}}})
			return
		}
		writeJSON(w, 200, cannedOpenAIResponse())
	})
	p := newOpenAICompat("openai-compatible", srv.URL+"/v1", "k", 5*time.Second, 0, "")
	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if got.path != "/v1/models" {
		t.Errorf("path = %q", got.path)
	}
	if len(models) != 2 || models[0] != "gpt-5-mini" {
		t.Errorf("models = %v", models)
	}
}

func TestOllamaListModelsFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			writeJSON(w, 404, map[string]any{"error": "not found"})
		case "/api/tags":
			writeJSON(w, 200, map[string]any{"models": []map[string]any{
				{"name": "qwen3-coder:30b"}, {"name": "llama3.2"},
			}})
		default:
			writeJSON(w, 200, cannedOpenAIResponse())
		}
	}))
	t.Cleanup(srv.Close)

	p := newOpenAICompat("ollama", srv.URL+"/v1", "", 5*time.Second, 0, "")
	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 2 || models[0] != "qwen3-coder:30b" {
		t.Errorf("models = %v", models)
	}
}

func TestOpenAISessionHeader(t *testing.T) {
	srv, got := openAIServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, cannedOpenAIResponse())
	})
	p := newOpenAICompat("openai-compatible", srv.URL+"/v1", "k", 5*time.Second, 0, "ses_test_123")
	_, err := p.Complete(context.Background(), Request{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got.session != "ses_test_123" {
		t.Fatalf("x-opencode-session = %q", got.session)
	}
}

