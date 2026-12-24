package ai

import (
	"context"
	"sync"
)

// FakeResponse defines one scripted response or error for FakeProvider.
type FakeResponse struct {
	Response ChatResponse
	Err      error
}

// FakeProvider is a deterministic, scriptable Provider for unit and integration tests.
type FakeProvider struct {
	mu        sync.Mutex
	Responses []FakeResponse
	Handler   func(ctx context.Context, req ChatRequest) (ChatResponse, error)
	Calls     []ChatRequest
	idx       int
}

func (f *FakeProvider) Name() string {
	return "fake"
}

// Chat records the request and returns the next scripted response (or invokes Handler).
func (f *FakeProvider) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return ChatResponse{}, err
	}
	f.mu.Lock()
	f.Calls = append(f.Calls, req)
	handler := f.Handler
	var scripted *FakeResponse
	if f.idx < len(f.Responses) {
		r := f.Responses[f.idx]
		scripted = &r
		f.idx++
	}
	f.mu.Unlock()

	if handler != nil {
		return handler(ctx, req)
	}
	if scripted != nil {
		return scripted.Response, scripted.Err
	}
	return ChatResponse{
		Content:      "AI-generated: ok",
		FinishReason: "stop",
		Usage: TokenUsage{
			PromptTokens:     10,
			CompletionTokens: 5,
			TotalTokens:      15,
		},
	}, nil
}

// CallCount returns the number of Chat invocations recorded so far.
func (f *FakeProvider) CallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.Calls)
}

// LastCall returns a copy of the most recent ChatRequest, if any.
func (f *FakeProvider) LastCall() (ChatRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.Calls) == 0 {
		return ChatRequest{}, false
	}
	return f.Calls[len(f.Calls)-1], true
}
