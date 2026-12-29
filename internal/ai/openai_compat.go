package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
)

const maxProviderResponseBytes = 2 << 20 // 2 MiB

// OpenAICompatProvider calls any OpenAI-compatible /chat/completions endpoint over net/http.
type OpenAICompatProvider struct {
	BaseURL      string
	APIKey       string
	DefaultModel string
	Client       *http.Client
	Logger       *slog.Logger
}

// NewOpenAICompatProvider builds an OpenAI-compatible chat-completions provider.
func NewOpenAICompatProvider(baseURL, apiKey, defaultModel string, logger *slog.Logger) *OpenAICompatProvider {
	cleanBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	cleanBase = strings.TrimSuffix(cleanBase, "/chat/completions")
	return &OpenAICompatProvider{
		BaseURL:      cleanBase,
		APIKey:       strings.TrimSpace(apiKey),
		DefaultModel: strings.TrimSpace(defaultModel),
		Client:       &http.Client{Timeout: DefaultTimeout},
		Logger:       logger,
	}
}

func (p *OpenAICompatProvider) Name() string {
	return "openai_compatible"
}

type openAIChatRequest struct {
	Model       string          `json:"model"`
	Messages    []openAIMessage `json:"messages"`
	Tools       []openAITool    `json:"tools,omitempty"`
	ToolChoice  string          `json:"tool_choice,omitempty"`
	Temperature *float64        `json:"temperature,omitempty"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAITool struct {
	Type     string             `json:"type"`
	Function openAIToolFunction `json:"function"`
}

type openAIToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type openAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
}

type openAIChatResponse struct {
	Choices []struct {
		Message      openAIMessage `json:"message"`
		FinishReason string        `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

// Chat sends a chat-completions request with optional tool definitions and a hard 30s timeout.
func (p *OpenAICompatProvider) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if p.BaseURL == "" || p.APIKey == "" {
		return ChatResponse{}, ErrProviderMisconfigured
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.DefaultModel
	}
	if model == "" {
		return ChatResponse{}, ErrProviderMisconfigured
	}

	callCtx, cancel := withMaxTimeout(ctx, DefaultTimeout)
	defer cancel()

	payload := openAIChatRequest{
		Model:       model,
		Messages:    make([]openAIMessage, 0, len(req.Messages)),
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
	}
	for _, m := range req.Messages {
		om := openAIMessage{
			Role:       m.Role,
			Content:    m.Content,
			ToolCallID: m.ToolCallID,
		}
		for _, tc := range m.ToolCalls {
			otc := openAIToolCall{
				ID:           tc.ID,
				Type:         "function",
				ExtraContent: tc.ExtraContent,
			}
			otc.Function.Name = tc.Name
			otc.Function.Arguments = string(tc.Arguments)
			om.ToolCalls = append(om.ToolCalls, otc)
		}
		payload.Messages = append(payload.Messages, om)
	}
	if len(req.Tools) > 0 {
		payload.ToolChoice = "auto"
		for _, t := range req.Tools {
			payload.Tools = append(payload.Tools, openAITool{
				Type: "function",
				Function: openAIToolFunction{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  sanitizeToolSchema(t.Parameters),
				},
			})
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return ChatResponse{}, fmt.Errorf("marshal ai request: %w", err)
	}

	endpoint := p.BaseURL + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ChatResponse{}, fmt.Errorf("build ai request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.APIKey)

	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: DefaultTimeout}
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return ChatResponse{}, ErrProviderTimeout
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return ChatResponse{}, ErrProviderTimeout
		}
		if p.Logger != nil {
			p.Logger.Warn("ai_provider_request_failed", "provider", p.Name())
		}
		return ChatResponse{}, ErrProviderUnavailable
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderResponseBytes))
	if err != nil {
		return ChatResponse{}, ErrProviderUnavailable
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if p.Logger != nil {
			p.Logger.Warn("ai_provider_http_error",
				"provider", p.Name(),
				"status", resp.StatusCode,
				"detail", extractProviderErrorDetail(respBody, p.APIKey),
			)
		}
		return ChatResponse{}, fmt.Errorf("%w: status %d", ErrProviderUnavailable, resp.StatusCode)
	}

	var parsed openAIChatResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return ChatResponse{}, fmt.Errorf("decode ai response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return ChatResponse{}, fmt.Errorf("%w: empty choices", ErrProviderUnavailable)
	}

	choice := parsed.Choices[0]
	out := ChatResponse{
		Content:      choice.Message.Content,
		FinishReason: choice.FinishReason,
		Usage: TokenUsage{
			PromptTokens:     parsed.Usage.PromptTokens,
			CompletionTokens: parsed.Usage.CompletionTokens,
			TotalTokens:      parsed.Usage.TotalTokens,
		},
	}
	if out.Usage.TotalTokens == 0 && (out.Usage.PromptTokens > 0 || out.Usage.CompletionTokens > 0) {
		out.Usage.TotalTokens = out.Usage.PromptTokens + out.Usage.CompletionTokens
	}
	for _, tc := range choice.Message.ToolCalls {
		args := json.RawMessage(strings.TrimSpace(tc.Function.Arguments))
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		out.ToolCalls = append(out.ToolCalls, ToolCall{
			ID:           tc.ID,
			Name:         tc.Function.Name,
			Arguments:    args,
			ExtraContent: tc.ExtraContent,
		})
	}
	return out, nil
}

// sanitizeToolSchema strips JSON Schema keywords rejected by some OpenAI-compatible
// endpoints (e.g. Gemini rejects additionalProperties/format/pattern) while local
// Validate() still enforces them strictly.
func sanitizeToolSchema(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		switch k {
		case "additionalProperties", "format", "pattern", "minLength", "maxLength", "minimum", "maximum":
			continue
		case "properties":
			if props, ok := v.(map[string]any); ok {
				cleanProps := make(map[string]any, len(props))
				for pk, pv := range props {
					if pm, ok := pv.(map[string]any); ok {
						cleanProps[pk] = sanitizeToolSchema(pm)
					} else {
						cleanProps[pk] = pv
					}
				}
				out[k] = cleanProps
				continue
			}
		}
		out[k] = v
	}
	return out
}

func extractProviderErrorDetail(body []byte, apiKey string) string {
	type errorEnvelope struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	msg := ""
	var errEnv errorEnvelope
	if json.Unmarshal(body, &errEnv) == nil {
		msg = errEnv.Error.Message
		if msg == "" {
			msg = errEnv.Message
		}
	}
	if msg == "" {
		var errArr []errorEnvelope
		if json.Unmarshal(body, &errArr) == nil && len(errArr) > 0 {
			msg = errArr[0].Error.Message
			if msg == "" {
				msg = errArr[0].Message
			}
		}
	}
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	if apiKey != "" {
		msg = strings.ReplaceAll(msg, apiKey, "[REDACTED]")
	}
	msg = RedactPII(msg)
	if len(msg) > 240 {
		msg = msg[:240]
	}
	return msg
}
