package telegram

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"wmp/internal/auth"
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

func TestEndToEndTelegramLinkFlowAndErrorLogging(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	store := &stubStore{enforceTokenState: true, nowFn: func() time.Time { return now }}
	service := NewService(store, "@wmp_test_bot")
	service.SetClock(func() time.Time { return now })
	messenger := &recordingMessenger{}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	handler := NewHandler(service, messenger, "secret-token-for-end-to-end-test-1234", logger)

	principal := &auth.Principal{OrgID: "org-1", UserID: "user-1"}
	withAuth := func(req *http.Request) *http.Request {
		return req.WithContext(auth.ContextWithPrincipal(req.Context(), principal))
	}

	// 1. Initially unlinked: GET /me/telegram -> {linked: false}
	rec := httptest.NewRecorder()
	handler.LinkStatus(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/me/telegram", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("initial LinkStatus status = %d", rec.Code)
	}
	var st LinkStatus
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil || st.Linked {
		t.Fatalf("expected initial linked=false, got %+v err=%v", st, err)
	}

	// 2. POST /me/telegram/link -> returns linkUrl and expiresInSeconds
	rec = httptest.NewRecorder()
	handler.StartLink(rec, withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/me/telegram/link", nil)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("StartLink status = %d", rec.Code)
	}
	var linkRes LinkResponse
	if err := json.NewDecoder(rec.Body).Decode(&linkRes); err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(linkRes.LinkURL)
	if err != nil {
		t.Fatal(err)
	}
	token := parsed.Query().Get("start")
	if parsed.Host != "t.me" || parsed.Path != "/wmp_test_bot" || token == "" || linkRes.ExpiresIn != 600 {
		t.Fatalf("unexpected link response: %+v", linkRes)
	}

	// 3. Webhook with wrong secret logs verification error and returns 401
	badRec := webhookRequest(handler, "wrong-secret", `{"message":{"from":{"id":10},"chat":{"id":20,"type":"private"},"text":"/start `+token+`"}}`)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong secret status = %d, want 401", badRec.Code)
	}
	if !strings.Contains(logBuf.String(), "telegram_webhook_verification_failed") {
		t.Fatalf("expected webhook verification error logged, got %q", logBuf.String())
	}

	// 4. Webhook /start <token> validates token, persists chat/handle, marks token used, and replies
	okRec := webhookRequest(handler, "secret-token-for-end-to-end-test-1234",
		`{"message":{"from":{"id":101,"username":"abebe_k"},"chat":{"id":202,"type":"private"},"text":"/start `+token+`"}}`)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid webhook status = %d", okRec.Code)
	}
	if messenger.chatID != 202 || !strings.Contains(messenger.text, "linked") {
		t.Fatalf("expected confirmation reply, got chat=%d text=%q", messenger.chatID, messenger.text)
	}
	if store.tokenHash != "" {
		t.Fatal("expected link token to be marked used (cleared)")
	}

	// 5. GET /me/telegram immediately returns {linked: true}
	rec = httptest.NewRecorder()
	handler.LinkStatus(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/me/telegram", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("linked LinkStatus status = %d", rec.Code)
	}
	st = LinkStatus{}
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil || !st.Linked || st.Username == nil || *st.Username != "@abebe_k" {
		t.Fatalf("expected linked=true with @abebe_k, got %+v err=%v", st, err)
	}

	// 5b. GET /admin/integrations/telegram/links reflects the active link
	rec = httptest.NewRecorder()
	handler.ListLinks(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/admin/integrations/telegram/links", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("ListLinks status = %d", rec.Code)
	}
	var linksResp struct {
		Links []LinkedMember `json:"links"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&linksResp); err != nil || len(linksResp.Links) != 1 || linksResp.Links[0].TelegramChatID != 202 {
		t.Fatalf("expected 1 active link with chatId 202, got %+v err=%v", linksResp, err)
	}

	// 6. Reusing the same token from another chat is rejected as invalid/already used
	messenger.text = ""
	replayRec := webhookRequest(handler, "secret-token-for-end-to-end-test-1234",
		`{"message":{"from":{"id":999,"username":"other"},"chat":{"id":888,"type":"private"},"text":"/start `+token+`"}}`)
	if replayRec.Code != http.StatusOK {
		t.Fatalf("replay webhook status = %d", replayRec.Code)
	}
	if !strings.Contains(messenger.text, "invalid, expired, or already used") {
		t.Fatalf("expected invalid/used reply on replay, got %q", messenger.text)
	}

	// 7. DELETE /me/telegram unlinks and GET /me/telegram returns {linked: false}
	rec = httptest.NewRecorder()
	handler.Unlink(rec, withAuth(httptest.NewRequest(http.MethodDelete, "/api/v1/me/telegram", nil)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("Unlink status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.LinkStatus(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/me/telegram", nil)))
	st = LinkStatus{}
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil || st.Linked {
		t.Fatalf("expected linked=false after unlink, got %+v err=%v", st, err)
	}

	// 8. Expired token is rejected
	expiredTok := "expired-link-token-with-at-least-32-characters"
	h := sha256.Sum256([]byte(expiredTok))
	_ = store.StartLink(context.Background(), "org-1", "user-1", hex.EncodeToString(h[:]), now.Add(-1*time.Minute))
	messenger.text = ""
	expRec := webhookRequest(handler, "secret-token-for-end-to-end-test-1234",
		`{"message":{"from":{"id":101,"username":"abebe_k"},"chat":{"id":202,"type":"private"},"text":"/start `+expiredTok+`"}}`)
	if expRec.Code != http.StatusOK {
		t.Fatalf("expired webhook status = %d", expRec.Code)
	}
	if !strings.Contains(messenger.text, "invalid, expired, or already used") {
		t.Fatalf("expected expired token rejection, got %q", messenger.text)
	}
}
