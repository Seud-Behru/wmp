package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestClientSendsChatMessageWithoutLeakingBotTokenOnTransportError(t *testing.T) {
	const token = "123456:private-bot-token"
	client := NewClient(token, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.Path != "/bot"+token+"/sendMessage" {
			t.Fatalf("unexpected Telegram request: %s %s", req.Method, req.URL.Path)
		}
		var payload sendMessageRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.ChatID != 456 || payload.Text != "Task assigned" {
			t.Fatalf("unexpected Telegram payload: %+v", payload)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			Header:     make(http.Header),
		}, nil
	})})
	if err := client.SendText(context.Background(), 456, "Task assigned"); err != nil {
		t.Fatal(err)
	}

	client = NewClient(token, &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("request failed for bot" + token)
	})})
	err := client.SendText(context.Background(), 456, "Task assigned")
	if err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("expected redacted transport error, got %v", err)
	}
}
