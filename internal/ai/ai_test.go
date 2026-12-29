package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOpenAICompatProviderChatAndToolCalls(t *testing.T) {
	var seenAuth string
	var seenPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices": [{
				"message": {
					"role": "assistant",
					"content": "",
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {"name": "get_task", "arguments": "{\"key\":\"WMP-1\"}"}
					}]
				},
				"finish_reason": "tool_calls"
			}],
			"usage": {"prompt_tokens": 120, "completion_tokens": 15, "total_tokens": 135}
		}`))
	}))
	defer srv.Close()

	p := NewOpenAICompatProvider(srv.URL, "sk-test-secret", "gpt-4o-mini", nil)
	resp, err := p.Chat(context.Background(), ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "Show WMP-1"}},
		Tools: []ToolDefinition{{
			Name:       "get_task",
			Parameters: map[string]any{"type": "object"},
		}},
	})
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	if seenPath != "/chat/completions" {
		t.Fatalf("expected /chat/completions, got %s", seenPath)
	}
	if seenAuth != "Bearer sk-test-secret" {
		t.Fatalf("unexpected auth header: %s", seenAuth)
	}
	if resp.Usage.TotalTokens != 135 || resp.Usage.PromptTokens != 120 || resp.Usage.CompletionTokens != 15 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "get_task" {
		t.Fatalf("unexpected tool calls: %+v", resp.ToolCalls)
	}
	var args map[string]string
	if err := json.Unmarshal(resp.ToolCalls[0].Arguments, &args); err != nil || args["key"] != "WMP-1" {
		t.Fatalf("unexpected tool call args: %s", string(resp.ToolCalls[0].Arguments))
	}
}

func TestOpenAICompatProviderPreservesThoughtSignature(t *testing.T) {
	const rawExtraContent = `{"google":{"thought_signature":"sig_opaque_abc123"}}`
	var callNum int
	var secondReq openAIChatRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callNum++
		w.Header().Set("Content-Type", "application/json")
		if callNum == 1 {
			_, _ = w.Write([]byte(`{
				"choices": [{
					"message": {
						"role": "assistant",
						"content": "",
						"tool_calls": [{
							"id": "call_sig_1",
							"type": "function",
							"function": {"name": "list_my_tasks", "arguments": "{}"},
							"extra_content": ` + rawExtraContent + `
						}]
					},
					"finish_reason": "tool_calls"
				}]
			}`))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&secondReq); err != nil {
			t.Errorf("decode second request: %v", err)
		}
		_, _ = w.Write([]byte(`{
			"choices": [{
				"message": {"role": "assistant", "content": "AI-generated: Done."},
				"finish_reason": "stop"
			}]
		}`))
	}))
	defer srv.Close()

	p := NewOpenAICompatProvider(srv.URL, "sk-test-secret", "gemini-2.5-flash", nil)
	messages := []Message{{Role: RoleUser, Content: "List my tasks"}}
	resp1, err := p.Chat(context.Background(), ChatRequest{
		Messages: messages,
		Tools: []ToolDefinition{{
			Name:       "list_my_tasks",
			Parameters: map[string]any{"type": "object"},
		}},
	})
	if err != nil {
		t.Fatalf("first Chat failed: %v", err)
	}
	if len(resp1.ToolCalls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(resp1.ToolCalls))
	}
	if string(resp1.ToolCalls[0].ExtraContent) != rawExtraContent {
		t.Fatalf("expected extra_content %s, got %s", rawExtraContent, string(resp1.ToolCalls[0].ExtraContent))
	}

	messages = append(messages,
		Message{Role: RoleAssistant, Content: resp1.Content, ToolCalls: resp1.ToolCalls},
		Message{Role: RoleTool, ToolCallID: resp1.ToolCalls[0].ID, Content: "<DATA>{}</DATA>"},
	)
	resp2, err := p.Chat(context.Background(), ChatRequest{Messages: messages})
	if err != nil {
		t.Fatalf("second Chat failed: %v", err)
	}
	if resp2.Content != "AI-generated: Done." {
		t.Fatalf("unexpected second response: %q", resp2.Content)
	}
	if len(secondReq.Messages) < 2 || len(secondReq.Messages[1].ToolCalls) != 1 {
		t.Fatalf("expected assistant tool call in second request, got %+v", secondReq.Messages)
	}
	gotExtra := string(secondReq.Messages[1].ToolCalls[0].ExtraContent)
	if gotExtra != rawExtraContent {
		t.Fatalf("expected second request extra_content %s, got %s", rawExtraContent, gotExtra)
	}
}

func TestExtractProviderErrorDetailArrayAndRedaction(t *testing.T) {
	body := []byte(`[{"error":{"code":400,"message":"Bad request for key sk-leak-123 and user alice@example.com"}}]`)
	got := extractProviderErrorDetail(body, "sk-leak-123")
	if strings.Contains(got, "sk-leak-123") {
		t.Fatalf("API key leaked: %s", got)
	}
	if strings.Contains(got, "alice@example.com") {
		t.Fatalf("email PII leaked: %s", got)
	}
	if !strings.Contains(got, "Bad request for key [REDACTED]") {
		t.Fatalf("unexpected extracted detail: %s", got)
	}
}

func TestOpenAICompatProviderTimeoutAndNoKeyLeak(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	p := NewOpenAICompatProvider(srv.URL, "sk-super-secret-value", "gpt-4o-mini", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	_, err := p.Chat(ctx, ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "hello"}},
	})
	if !errors.Is(err, ErrProviderTimeout) {
		t.Fatalf("expected ErrProviderTimeout, got %v", err)
	}
	if strings.Contains(err.Error(), "sk-super-secret-value") {
		t.Fatalf("error leaked API key: %v", err)
	}
}

func TestFakeProviderAndBudgetChecks(t *testing.T) {
	fp := &FakeProvider{
		Responses: []FakeResponse{{
			Response: ChatResponse{
				Content:      "AI-generated: done",
				FinishReason: "stop",
				Usage:        TokenUsage{PromptTokens: 10, CompletionTokens: 20, TotalTokens: 30},
			},
		}},
	}
	resp, err := fp.Chat(context.Background(), ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("FakeProvider failed: %v", err)
	}
	if resp.Content != "AI-generated: done" || fp.CallCount() != 1 {
		t.Fatalf("unexpected fake response/count: %+v, %d", resp, fp.CallCount())
	}

	stub := &stubUsageReader{daily: 5, monthly: 100}
	settings := Settings{PerUserDailyRequests: 5, MonthlyTokenBudget: 1000}
	if err := CheckBudget(context.Background(), stub, "org1", "user1", settings); !errors.Is(err, ErrDailyLimitExceeded) {
		t.Fatalf("expected ErrDailyLimitExceeded, got %v", err)
	}

	stub = &stubUsageReader{daily: 1, monthly: 1000}
	if err := CheckBudget(context.Background(), stub, "org1", "user1", settings); !errors.Is(err, ErrMonthlyBudgetExceeded) {
		t.Fatalf("expected ErrMonthlyBudgetExceeded, got %v", err)
	}

	stub = &stubUsageReader{daily: 1, monthly: 999}
	if err := CheckBudget(context.Background(), stub, "org1", "user1", settings); err != nil {
		t.Fatalf("expected budget check to pass, got %v", err)
	}
}

type stubUsageReader struct {
	daily   int
	monthly int64
}

func (s *stubUsageReader) UsageSummary(_ context.Context, _, _ string) (int, int64, error) {
	return s.daily, s.monthly, nil
}
