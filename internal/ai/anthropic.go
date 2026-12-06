package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// anthropicAPIVersion is pinned — the messages API is versioned and a
// silent default change would break request shapes.
const anthropicAPIVersion = "2023-06-01"

// anthropicDefaultMaxTokens is the fallback when neither request nor
// settings specify a cap — Anthropic requires max_tokens explicitly.
const anthropicDefaultMaxTokens = 4096

// anthropicCompat speaks the Anthropic messages API (api.anthropic.com
// and compatible proxies). baseURL is the API root — "/v1" is appended
// here, and stripped first if the user already included it.
type anthropicCompat struct {
	baseURL   string
	apiKey    string
	sessionID string
	transport *transport
}

func newAnthropicCompat(baseURL, apiKey string, timeout time.Duration, retries int, sessionID string) *anthropicCompat {
	root := strings.TrimRight(baseURL, "/")
	root = strings.TrimSuffix(root, "/v1")
	return &anthropicCompat{
		baseURL:   root,
		apiKey:    apiKey,
		sessionID: sessionID,
		transport: newTransport("anthropic-compatible", timeout, retries, apiKey),
	}
}

func (a *anthropicCompat) Name() string { return "anthropic-compatible" }

// ListModels implements modelLister for `llm doctor`.
func (a *anthropicCompat) ListModels(ctx context.Context) ([]string, error) {
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := a.transport.doJSON(ctx, http.MethodGet, a.baseURL+"/v1/models?limit=1000", a.headers(), nil, &out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

func (a *anthropicCompat) headers() http.Header {
	h := http.Header{}
	h.Set("x-api-key", a.apiKey)
	h.Set("anthropic-version", anthropicAPIVersion)
	if a.sessionID != "" {
		h.Set("x-opencode-session", a.sessionID)
	}
	return h
}

// --- wire types (Anthropic messages shape) ---

type antContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
}

type antMessage struct {
	Role    string            `json:"role"`
	Content []antContentBlock `json:"content"`
}

type antTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema any    `json:"input_schema"`
}

type antRequest struct {
	Model       string       `json:"model"`
	MaxTokens   int          `json:"max_tokens"`
	System      string       `json:"system,omitempty"`
	Messages    []antMessage `json:"messages"`
	Tools       []antTool    `json:"tools,omitempty"`
	Temperature *float64     `json:"temperature,omitempty"`
}

type antResponse struct {
	Model      string `json:"model"`
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type  string          `json:"type"`
		Text  string          `json:"text"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	} `json:"content"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func (a *anthropicCompat) Complete(ctx context.Context, req Request) (Response, error) {
	system, msgs := toAnthropicMessages(req.Messages)
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = anthropicDefaultMaxTokens
	}
	payload := antRequest{
		Model:       req.Model,
		MaxTokens:   maxTokens,
		System:      system,
		Messages:    msgs,
		Temperature: req.Temperature,
	}
	for _, t := range req.Tools {
		payload.Tools = append(payload.Tools, antTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.Parameters,
		})
	}

	var out antResponse
	if err := a.transport.doJSON(ctx, http.MethodPost, a.baseURL+"/v1/messages", a.headers(), payload, &out); err != nil {
		return Response{}, err
	}
	resp := Response{
		FinishReason: out.StopReason,
		Model:        out.Model,
		Usage: Usage{
			PromptTokens:     out.Usage.InputTokens,
			CompletionTokens: out.Usage.OutputTokens,
			TotalTokens:      out.Usage.InputTokens + out.Usage.OutputTokens,
		},
	}
	var text strings.Builder
	for _, block := range out.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "tool_use":
			args := block.Input
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			resp.ToolCalls = append(resp.ToolCalls, ToolCall{
				ID:        block.ID,
				Name:      block.Name,
				Arguments: string(args),
			})
		}
	}
	resp.Content = text.String()
	return resp, nil
}

// toAnthropicMessages splits system messages out (Anthropic takes them as
// a top-level param) and normalizes the rest into alternating user/
// assistant turns with content blocks. Consecutive same-role messages are
// merged and tool results are grouped into user turns, per API rules.
func toAnthropicMessages(msgs []Message) (system string, out []antMessage) {
	var systems []string
	for _, m := range msgs {
		if m.Role == RoleSystem {
			systems = append(systems, m.Content)
		}
	}
	system = strings.Join(systems, "\n\n")

	var pending *antMessage // open user turn collecting tool_result blocks
	flushUser := func() {
		if pending != nil {
			out = append(out, *pending)
			pending = nil
		}
	}
	appendBlock := func(role string, block antContentBlock) {
		if role == "user" {
			if pending == nil {
				pending = &antMessage{Role: "user"}
			}
			pending.Content = append(pending.Content, block)
			return
		}
		flushUser()
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content = append(out[n-1].Content, block)
			return
		}
		out = append(out, antMessage{Role: role, Content: []antContentBlock{block}})
	}

	for _, m := range msgs {
		switch m.Role {
		case RoleSystem:
			// handled above
		case RoleTool:
			appendBlock("user", antContentBlock{
				Type:      "tool_result",
				ToolUseID: m.ToolCallID,
				Content:   m.Content,
			})
		case RoleUser:
			if m.Content != "" {
				appendBlock("user", antContentBlock{Type: "text", Text: m.Content})
			}
		case RoleAssistant:
			if m.Content != "" {
				appendBlock("assistant", antContentBlock{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				appendBlock("assistant", antContentBlock{
					Type:  "tool_use",
					ID:    tc.ID,
					Name:  tc.Name,
					Input: toolInput(tc.Arguments),
				})
			}
		}
	}
	flushUser()
	return system, out
}

// toolInput converts our raw-JSON-string arguments into the object form
// Anthropic expects. Malformed JSON degrades to a wrapper object rather
// than failing the whole request — the report reviewer (round 3) is the
// second filter for bad agent output.
func toolInput(args string) json.RawMessage {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return json.RawMessage("{}")
	}
	if json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	wrapped, _ := json.Marshal(map[string]string{"_invalid_json": trimmed})
	return wrapped
}

var _ Provider = (*anthropicCompat)(nil)
