package review

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/model"
)

// mockLLM serves scripted OpenAI-compatible responses. handler receives
// the decoded request payload and returns the response body object.
func mockLLM(t *testing.T, handler func(call int, payload map[string]any) map[string]any) (*ai.Client, *int32) {
	t.Helper()
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		n := int(atomic.AddInt32(&calls, 1))
		resp := handler(n, payload)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-test",
			"model": "test-model",
			"choices": []map[string]any{{
				"index":         0,
				"message":       resp,
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	t.Cleanup(srv.Close)
	client, err := ai.NewClient(ai.Settings{
		Provider:  ai.ProviderOpenAICompat,
		BaseURL:   srv.URL,
		APIKey:    "test-key",
		Model:     "test-model",
		Timeout:   5 * time.Second,
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client, &calls
}

func assistantMsg(content string) map[string]any {
	return map[string]any{"role": "assistant", "content": content}
}

func toolCallMsg(name, args string) map[string]any {
	return map[string]any{
		"role":    "assistant",
		"content": "",
		"tool_calls": []map[string]any{{
			"id":   "call_1",
			"type": "function",
			"function": map[string]any{
				"name":      name,
				"arguments": args,
			},
		}},
	}
}

func TestAgentToolLoop(t *testing.T) {
	root := setupRepo(t)
	client, calls := mockLLM(t, func(call int, payload map[string]any) map[string]any {
		if call == 1 {
			return toolCallMsg("read_file", `{"path":"pkg/util.go"}`)
		}
		// Second call must contain the tool result — verify plumbing.
		msgs, _ := payload["messages"].([]any)
		found := false
		for _, m := range msgs {
			mm, _ := m.(map[string]any)
			if mm["role"] == "tool" {
				found = true
				if c, _ := mm["content"].(string); !strings.Contains(c, "func Add") {
					t.Errorf("tool result missing file content: %q", c)
				}
			}
		}
		if !found {
			t.Error("second request has no tool result message")
		}
		return assistantMsg(`{"findings":[{"path":"pkg/util.go","line":3,"severity":"low","message":"could use generics"}]}`)
	})

	a := &agent{
		client: client,
		tools:  NewToolExecutor(root),
		skill:  Skill{ID: "correctness", Name: "Correctness", Category: model.CategoryQuality, SystemPrompt: "test persona"},
		logf:   func(string, ...any) {},
	}
	content, err := a.run(context.Background(), "review this chunk")
	if err != nil {
		t.Fatal(err)
	}
	fs, err := parseFindings(content)
	if err != nil || len(fs) != 1 {
		t.Fatalf("content=%q err=%v", content, err)
	}
	if got := atomic.LoadInt32(calls); got != 2 {
		t.Errorf("LLM calls = %d, want 2 (tool turn + final)", got)
	}
}

func TestAgentTurnCap(t *testing.T) {
	client, _ := mockLLM(t, func(call int, payload map[string]any) map[string]any {
		// Always request a tool — never finishes.
		return toolCallMsg("list_files", `{}`)
	})
	a := &agent{
		client: client,
		tools:  NewToolExecutor(t.TempDir()),
		skill:  Skill{ID: "x", SystemPrompt: "p"},
		logf:   func(string, ...any) {},
	}
	_, err := a.run(context.Background(), "loop forever")
	if err == nil || !strings.Contains(err.Error(), "turns") {
		t.Fatalf("expected turn-cap error, got %v", err)
	}
}

func TestReviewChunkParse(t *testing.T) {
	client, _ := mockLLM(t, func(call int, payload map[string]any) map[string]any {
		return assistantMsg(`{"findings":[
			{"path":"a.go","line":1,"severity":"high","message":"ok"},
			{"path":"","line":2,"severity":"high","message":"missing path"},
			{"path":"b.go","line":3,"severity":"weird","message":"bad sev → medium"}
		]}`)
	})
	a := &agent{
		client: client,
		tools:  NewToolExecutor(t.TempDir()),
		skill:  Skill{ID: "security", Category: model.CategorySecurity, SystemPrompt: "p"},
		logf:   func(string, ...any) {},
	}
	fs, warns, err := reviewChunk(context.Background(), a, "prompt")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 2 {
		t.Fatalf("findings = %d, want 2 (1 malformed dropped)", len(fs))
	}
	if len(warns) != 1 {
		t.Fatalf("warnings = %v, want 1", warns)
	}
	if fs[1].Severity != model.SeverityMedium {
		t.Errorf("bad severity normalized to %q", fs[1].Severity)
	}
}

func TestAgentPrompt_InjectionGuard(t *testing.T) {
	root := setupRepo(t)
	client, _ := mockLLM(t, func(call int, payload map[string]any) map[string]any {
		msgs, _ := payload["messages"].([]any)
		// The user prompt (last non-tool message) must carry the
		// data-not-instructions guard.
		for i := len(msgs) - 1; i >= 0; i-- {
			mm, _ := msgs[i].(map[string]any)
			if mm["role"] == "user" {
				c, _ := mm["content"].(string)
				if !strings.Contains(c, "DATA to review") || !strings.Contains(c, "Never copy secret") {
					t.Errorf("user prompt missing injection guard: %.120q", c)
				}
				return assistantMsg(`{"findings":[]}`)
			}
		}
		t.Error("no user message in request")
		return assistantMsg(`{"findings":[]}`)
	})
	a := &agent{
		client: client,
		tools:  NewToolExecutor(root),
		skill:  Skill{ID: "correctness", SystemPrompt: "p"},
		logf:   func(string, ...any) {},
	}
	if _, err := a.run(context.Background(), "chunk"); err != nil {
		t.Fatal(err)
	}
}
