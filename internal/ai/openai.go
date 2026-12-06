package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// openAICompat speaks the OpenAI chat-completions API. It covers OpenAI,
// vLLM, LM Studio, Groq, OpenRouter, LiteLLM, Azure-style gateways, and
// Ollama via its /v1 compatibility surface. Only the minimal, widely
// supported parameter set is sent — "OpenAI-compatible" is not identical
// across providers (see round-01 gotchas).
type openAICompat struct {
	name      string // "openai-compatible" | "ollama"
	baseURL   string // normalized, includes the /v1-style path
	apiKey    string
	ollama    bool // enables the /api/tags models fallback for doctor
	sessionID string
	transport *transport
}

func newOpenAICompat(name, baseURL, apiKey string, timeout time.Duration, retries int, sessionID string) *openAICompat {
	base := strings.TrimRight(baseURL, "/")
	return &openAICompat{
		name:      name,
		baseURL:   base,
		apiKey:    apiKey,
		sessionID: sessionID,
		ollama:    name == "ollama",
		transport: newTransport(name, timeout, retries, apiKey),
	}
}

func (o *openAICompat) Name() string { return o.name }

// ListModels implements modelLister for `llm doctor`.
func (o *openAICompat) ListModels(ctx context.Context) ([]string, error) {
	ids, err := o.listModelsV1(ctx)
	if err == nil || !o.ollama {
		return ids, err
	}
	// Older Ollama versions don't serve /v1/models — fall back to the
	// native tags API on the server root.
	root := strings.TrimSuffix(o.baseURL, "/v1")
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := o.transport.doJSON(ctx, http.MethodGet, root+"/api/tags", nil, nil, &tags); err != nil {
		return nil, err
	}
	for _, m := range tags.Models {
		ids = append(ids, m.Name)
	}
	return ids, nil
}

func (o *openAICompat) listModelsV1(ctx context.Context) ([]string, error) {
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := o.transport.doJSON(ctx, http.MethodGet, o.baseURL+"/models", o.headers(), nil, &out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

func (o *openAICompat) headers() http.Header {
	h := http.Header{}
	if o.apiKey != "" {
		h.Set("Authorization", "Bearer "+o.apiKey)
	}
	if o.sessionID != "" {
		h.Set("x-opencode-session", o.sessionID)
	}
	return h
}

// --- wire types (OpenAI chat.completions shape) ---

type oaiMessage struct {
	Role       string        `json:"role"`
	Content    string        `json:"content,omitempty"`
	ToolCalls  []oaiToolCall `json:"tool_calls,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
	Name       string        `json:"name,omitempty"`
}

type oaiToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaiTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Parameters  any    `json:"parameters"`
	} `json:"function"`
}

type oaiRequest struct {
	Model       string       `json:"model"`
	Messages    []oaiMessage `json:"messages"`
	Tools       []oaiTool    `json:"tools,omitempty"`
	MaxTokens   int          `json:"max_tokens,omitempty"`
	Temperature *float64     `json:"temperature,omitempty"`
}

type oaiResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   json.RawMessage `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

func (o *openAICompat) Complete(ctx context.Context, req Request) (Response, error) {
	payload := oaiRequest{
		Model:       req.Model,
		Messages:    toOAIMessages(req.Messages),
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
	}
	for _, t := range req.Tools {
		var tool oaiTool
		tool.Type = "function"
		tool.Function.Name = t.Name
		tool.Function.Description = t.Description
		tool.Function.Parameters = t.Parameters
		payload.Tools = append(payload.Tools, tool)
	}

	var out oaiResponse
	if err := o.transport.doJSON(ctx, http.MethodPost, o.baseURL+"/chat/completions", o.headers(), payload, &out); err != nil {
		return Response{}, err
	}
	if len(out.Choices) == 0 {
		return Response{}, &APIError{Provider: o.name, Op: "chat.completions",
			Message: "response contained no choices"}
	}
	choice := out.Choices[0]
	resp := Response{
		Content:      oaiContentString(choice.Message.Content),
		FinishReason: choice.FinishReason,
		Model:        out.Model,
		Usage: Usage{
			PromptTokens:     out.Usage.PromptTokens,
			CompletionTokens: out.Usage.CompletionTokens,
			TotalTokens:      out.Usage.TotalTokens,
		},
	}
	for _, tc := range choice.Message.ToolCalls {
		resp.ToolCalls = append(resp.ToolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}
	return resp, nil
}

func toOAIMessages(msgs []Message) []oaiMessage {
	out := make([]oaiMessage, 0, len(msgs))
	for _, m := range msgs {
		om := oaiMessage{Role: string(m.Role), Content: m.Content, Name: m.Name}
		switch m.Role {
		case RoleTool:
			om.ToolCallID = m.ToolCallID
		case RoleAssistant:
			for _, tc := range m.ToolCalls {
				var call oaiToolCall
				call.ID = tc.ID
				call.Type = "function"
				call.Function.Name = tc.Name
				call.Function.Arguments = tc.Arguments
				om.ToolCalls = append(om.ToolCalls, call)
			}
		}
		out = append(out, om)
	}
	return out
}

// oaiContentString tolerates content as either a plain string or an array
// of typed parts (some compatible servers emit the latter).
func oaiContentString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Type == "text" || p.Type == "" {
				b.WriteString(p.Text)
			}
		}
		return b.String()
	}
	return ""
}

var _ Provider = (*openAICompat)(nil)
