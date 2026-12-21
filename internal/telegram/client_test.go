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

func TestClientSetWebhookSendsURLAndSecretToken(t *testing.T) {
	const token = "123456:private-bot-token"
	client := NewClient(token, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.Path != "/bot"+token+"/setWebhook" {
			t.Fatalf("unexpected Telegram request: %s %s", req.Method, req.URL.Path)
		}
		var payload setWebhookRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.URL != "https://wmp.example.com/api/v1/telegram/webhook" || payload.SecretToken != "my-secret-token" {
			t.Fatalf("unexpected setWebhook payload: %+v", payload)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`)),
			Header:     make(http.Header),
		}, nil
	})})

	if err := client.SetWebhook(context.Background(), token, "https://wmp.example.com/api/v1/telegram/webhook", "my-secret-token"); err != nil {
		t.Fatalf("SetWebhook failed: %v", err)
	}
	if err := client.SetWebhook(context.Background(), token, "", "my-secret-token"); err == nil {
		t.Fatal("expected error for empty webhook URL")
	}
}

func TestClientGetWebhookInfoParsesResult(t *testing.T) {
	const token = "123456:private-bot-token"
	client := NewClient(token, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.Path != "/bot"+token+"/getWebhookInfo" {
			t.Fatalf("unexpected Telegram request: %s %s", req.Method, req.URL.Path)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"url":"https://wmp-1.onrender.com/api/v1/telegram/webhook","pending_update_count":2,"last_error_message":"Wrong response from the webhook: 401 Unauthorized"}}`)),
			Header:     make(http.Header),
		}, nil
	})})

	info, err := client.GetWebhookInfo(context.Background(), token)
	if err != nil {
		t.Fatalf("GetWebhookInfo failed: %v", err)
	}
	if info.URL != "https://wmp-1.onrender.com/api/v1/telegram/webhook" || info.PendingUpdateCount != 2 || !strings.Contains(info.LastErrorMessage, "401") {
		t.Fatalf("unexpected webhook info: %+v", info)
	}
}
