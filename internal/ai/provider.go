package ai

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const (
	// DefaultTimeout is the hard per-call timeout for AI provider requests.
	DefaultTimeout = 30 * time.Second

	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

var (
	ErrProviderTimeout       = errors.New("ai provider request timed out")
	ErrProviderUnavailable   = errors.New("ai provider unavailable")
	ErrProviderMisconfigured = errors.New("ai provider misconfigured")
)

// ToolDefinition describes a callable tool in JSON Schema format.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall represents a tool invocation requested by the model.
type ToolCall struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Arguments    json.RawMessage `json:"arguments"`
	ExtraContent json.RawMessage `json:"extraContent,omitempty"`
}

// Message represents one turn in a chat completion conversation.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// TokenUsage holds provider-reported token counts for billing and budget enforcement.
type TokenUsage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	TotalTokens      int `json:"totalTokens"`
}

// ChatRequest is the provider-neutral input to Provider.Chat.
type ChatRequest struct {
	Model       string           `json:"model,omitempty"`
	Messages    []Message        `json:"messages"`
	Tools       []ToolDefinition `json:"tools,omitempty"`
	Temperature *float64         `json:"temperature,omitempty"`
	MaxTokens   int              `json:"maxTokens,omitempty"`
}

// ChatResponse is the provider-neutral output from Provider.Chat.
type ChatResponse struct {
	Content      string     `json:"content"`
	ToolCalls    []ToolCall `json:"toolCalls,omitempty"`
	Usage        TokenUsage `json:"usage"`
	FinishReason string     `json:"finishReason,omitempty"`
}

// Provider abstracts LLM chat-completions backends (OpenAI-compatible, fake, etc.).
type Provider interface {
	Name() string
	Chat(ctx context.Context, req ChatRequest) (ChatResponse, error)
}

func withMaxTimeout(ctx context.Context, max time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= max {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, max)
}
