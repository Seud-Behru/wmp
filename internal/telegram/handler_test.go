package telegram

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type recordingMessenger struct {
	chatID int64
	text   string
}

func (m *recordingMessenger) SendText(_ context.Context, chatID int64, text string) error {
	m.chatID = chatID
	m.text = text
	return nil
}

func webhookRequest(handler *Handler, secret, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/telegram/webhook", strings.NewReader(body))
	req.Header.Set("X-Telegram-Bot-Api-Secret-Token", secret)
	rec := httptest.NewRecorder()
	handler.Webhook(rec, req)
	return rec
}

func TestWebhookRequiresSecretAndLinksOnlyPrivateChat(t *testing.T) {
	store := &stubStore{complete: true}
	service := NewService(store, "wmp_notification_bot")
	messenger := &recordingMessenger{}
	handler := NewHandler(service, messenger, "a-webhook-secret-long-enough-for-tests", nil)
	body := `{"message":{"from":{"id":123},"chat":{"id":456,"type":"private"},"text":"/start a-valid-link-token-with-at-least-32-characters"}}`

	if got := webhookRequest(handler, "wrong-secret", body).Code; got != http.StatusUnauthorized {
		t.Fatalf("wrong webhook secret status = %d", got)
	}
	if store.tokenHash != "" {
		t.Fatal("unauthorized webhook must not process the link token")
	}

	if got := webhookRequest(handler, "a-webhook-secret-long-enough-for-tests", body).Code; got != http.StatusOK {
		t.Fatalf("valid webhook status = %d", got)
	}
	if store.completeID != 123 || store.completeChatID != 456 || messenger.chatID != 456 {
		t.Fatalf("private chat was not linked and acknowledged: store=%+v messenger=%+v", store, messenger)
	}

	store.tokenHash = ""
	groupBody := `{"message":{"from":{"id":123},"chat":{"id":-456,"type":"group"},"text":"/start a-valid-link-token-with-at-least-32-characters"}}`
	if got := webhookRequest(handler, "a-webhook-secret-long-enough-for-tests", groupBody).Code; got != http.StatusOK {
		t.Fatalf("group webhook status = %d", got)
	}
	if store.tokenHash != "" {
		t.Fatal("group messages must not consume account-link tokens")
	}
}

func TestWebhookDisabledReturns503AndCapturesUsername(t *testing.T) {
	store := &stubStore{complete: true}
	service := NewConfiguredService(store, nil, nil, nil)
	messenger := &recordingMessenger{}
	handler := NewHandler(service, messenger, "", nil)

	body := `{"message":{"from":{"id":789,"username":"abebe_k"},"chat":{"id":456,"type":"private"},"text":"/start a-valid-link-token-with-at-least-32-characters"}}`
	if got := webhookRequest(handler, "any-secret", body).Code; got != http.StatusServiceUnavailable {
		t.Fatalf("disabled webhook status = %d, want 503", got)
	}

	store.cfg = &TelegramConfigRecord{
		OrgID:              "org-1",
		Enabled:            true,
		BotUsername:        "@SimbatechWMPBot",
		RateLimitPerMinute: 30,
		AllowedCommands:    DefaultAllowedCommands(),
	}
	// Configure plaintext fallback secret on service to match test
	service.fallbackWebhookSecret = "dynamic-secret-token"
	service.fallbackBotToken = "123456:test-token"

	if got := webhookRequest(handler, "wrong-secret", body).Code; got != http.StatusUnauthorized {
		t.Fatalf("wrong dynamic secret status = %d, want 401", got)
	}
	if got := webhookRequest(handler, "dynamic-secret-token", body).Code; got != http.StatusOK {
		t.Fatalf("valid dynamic secret status = %d, want 200", got)
	}
	if store.completeUser != "abebe_k" {
		t.Fatalf("expected telegram username captured, got %q", store.completeUser)
	}
}
