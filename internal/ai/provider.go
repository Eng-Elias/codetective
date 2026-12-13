package ai

import "context"

// Role identifies who produced a message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is a single chat message in provider-neutral form. Content is
// always plain text; structured payloads (tool calls/results) ride in the
// dedicated fields so adapters can map them to each API's shape.
type Message struct {
	Role    Role
	Content string
	// ToolCalls is set on assistant messages that requested tool calls.
	ToolCalls []ToolCall
	// ToolCallID + Name are set on tool-result messages (RoleTool).
	ToolCallID string
	Name       string
}

// ToolCall is a function invocation requested by the model.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string // raw JSON object string; may be "" or malformed — parse leniently
}

// Tool describes a callable function offered to the model.
type Tool struct {
	Name        string
	Description string
	// Parameters is a JSON Schema object (map[string]any or json.RawMessage).
	Parameters any
}

// Request is one completion call. Zero-value fields are filled from the
// client's Settings before dispatch (Model per-agent, MaxTokens,
// Temperature).
type Request struct {
	// Agent is metadata ("review", "triage", ...) used for per-agent model
	// resolution and usage logging — it is never sent to the provider.
	Agent       string
	Model       string
	Messages    []Message
	Tools       []Tool
	MaxTokens   int      // 0 = client/provider default
	Temperature *float64 // nil = provider default (not sent)
}

// Usage reports token consumption for one call. Providers that don't
// report usage yield zeros; the Meter then estimates from text length.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Response is a normalized completion result.
type Response struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string // provider-native stop reason, e.g. "stop", "tool_use", "length"
	Model        string // model that actually served the request
	Usage        Usage
}

// Provider is a single LLM endpoint adapter. Implementations must be safe
// for concurrent use.
type Provider interface {
	// Name is the canonical provider id ("openai-compatible",
	// "anthropic-compatible", "ollama").
	Name() string
	Complete(ctx context.Context, req Request) (Response, error)
}
