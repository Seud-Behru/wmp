package telegram

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"wmp/internal/config"
)

type stubStore struct {
	tokenHash         string
	expiresAt         time.Time
	complete          bool
	completeID        int64
	completeChatID    int64
	completeUser      string
	isLinked          bool
	cfg               *TelegramConfigRecord
	enforceTokenState bool
	nowFn             func() time.Time
}

func (s *stubStore) StartLink(_ context.Context, _, _ string, tokenHash string, expiresAt time.Time) error {
	s.tokenHash = tokenHash
	s.expiresAt = expiresAt
	return nil
}

func (s *stubStore) IsLinked(context.Context, string, string) (bool, error) {
	return s.isLinked, nil
}

func (s *stubStore) GetLinkStatus(context.Context, string, string) (LinkStatus, error) {
	if s.isLinked && s.completeUser != "" {
		u := normalizeTelegramUsername(s.completeUser)
		return LinkStatus{Linked: true, Username: &u}, nil
	}
	return LinkStatus{Linked: s.isLinked}, nil
}

func (s *stubStore) Unlink(context.Context, string, string) error {
	s.isLinked = false
	s.completeID = 0
	s.completeChatID = 0
	s.completeUser = ""
	s.tokenHash = ""
	s.expiresAt = time.Time{}
	return nil
}

func (s *stubStore) CompleteLink(_ context.Context, hash string, userID, chatID int64, username string, now time.Time) (LinkTarget, bool, error) {
	if s.enforceTokenState {
		if s.tokenHash == "" || s.tokenHash != hash || !s.expiresAt.After(now) {
			return LinkTarget{}, false, ErrInvalidLink
		}
		s.tokenHash = ""
		s.expiresAt = time.Time{}
		s.isLinked = true
		s.completeID = userID
		s.completeChatID = chatID
		s.completeUser = username
		return LinkTarget{OrgID: "org-1", UserID: "user-1"}, true, nil
	}
	s.tokenHash = hash
	s.completeID = userID
	s.completeChatID = chatID
	s.completeUser = username
	return LinkTarget{OrgID: "test-org", UserID: "test-user"}, s.complete, nil
}

func (s *stubStore) GetTelegramConfig(_ context.Context, orgID string) (*TelegramConfigRecord, error) {
	if s.cfg != nil {
		cp := *s.cfg
		return &cp, nil
	}
	return &TelegramConfigRecord{
		OrgID:                 orgID,
		WebhookURL:            DefaultWebhookURL,
		WebhookStatus:         WebhookStatusDisabled,
		RateLimitPerMinute:    DefaultRateLimitPerMinute,
		LinkCodeExpiryMinutes: DefaultLinkCodeExpiryMinute,
		NotifyTaskAssigned:    true,
		NotifyTaskOverdue:     true,
		NotifyWorkLogReview:   true,
		NotifyPenaltyApplied:  true,
		AllowedCommands:       DefaultAllowedCommands(),
	}, nil
}

func (s *stubStore) UpsertTelegramConfig(_ context.Context, orgID, actorID string, rec *TelegramConfigRecord, now time.Time) (*TelegramConfigRecord, error) {
	cp := *rec
	cp.OrgID = orgID
	cp.UpdatedAt = now
	cp.UpdatedBy = &actorID
	s.cfg = &cp
	out := cp
	return &out, nil
}

func (s *stubStore) UpdateWebhookVerification(_ context.Context, _ string, status string, verifiedAt *time.Time, lastErr *string, now time.Time) error {
	if s.cfg == nil {
		return nil
	}
	s.cfg.WebhookStatus = status
	if verifiedAt != nil {
		s.cfg.LastVerifiedAt = verifiedAt
	}
	s.cfg.LastError = lastErr
	s.cfg.UpdatedAt = now
	return nil
}

func (s *stubStore) ListEnabledTelegramConfigs(_ context.Context) ([]TelegramConfigRecord, error) {
	if s.cfg != nil && s.cfg.Enabled {
		return []TelegramConfigRecord{*s.cfg}, nil
	}
	return nil, nil
}

func (s *stubStore) ListOpenTaskSummariesForTelegram(context.Context, string, string, int) ([]string, error) {
	return nil, nil
}

func (s *stubStore) ListLinkedMembers(_ context.Context, _ string) ([]LinkedMember, error) {
	if !s.isLinked {
		return []LinkedMember{}, nil
	}
	uname := normalizeTelegramUsername(s.completeUser)
	return []LinkedMember{{
		UserID:           "user-1",
		FullName:         "Telegram Test",
		Email:            "test@example.com",
		TelegramUsername: &uname,
		TelegramChatID:   s.completeChatID,
	}}, nil
}

func TestStartLinkStoresOnlyHashAndReturnsExpiringDeepLink(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	store := &stubStore{}
	svc := NewService(store, "@wmp_notification_bot")
	svc.SetClock(func() time.Time { return now })

	res, err := svc.StartLink(context.Background(), "org", "user")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(res.LinkURL)
	if err != nil {
		t.Fatal(err)
	}
	token := parsed.Query().Get("start")
	if parsed.Host != "t.me" || parsed.Path != "/wmp_notification_bot" || len(token) != 43 {
		t.Fatalf("unexpected Telegram deep link: %q", res.LinkURL)
	}
	hash := sha256.Sum256([]byte(token))
	if store.tokenHash != hex.EncodeToString(hash[:]) {
		t.Fatal("expected only the SHA-256 token hash to be persisted")
	}
	if store.expiresAt != now.Add(linkTokenTTL) || res.ExpiresIn != 600 {
		t.Fatalf("unexpected expiry: stored=%v response=%d", store.expiresAt, res.ExpiresIn)
	}
}

func TestCompleteLinkValidatesAndHashesToken(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	store := &stubStore{complete: true}
	svc := NewService(store, "wmp_notification_bot")
	svc.SetClock(func() time.Time { return now })
	token := "a-valid-link-token-with-at-least-32-characters"

	if err := svc.CompleteLink(context.Background(), token, 123, 456, "abebe"); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(token))
	if store.tokenHash != hex.EncodeToString(hash[:]) || store.completeID != 123 || store.completeChatID != 456 || store.completeUser != "abebe" {
		t.Fatalf("unexpected link completion inputs: hash=%q user=%d chat=%d", store.tokenHash, store.completeID, store.completeChatID)
	}
	if err := svc.CompleteLink(context.Background(), "short", 123, 456, ""); err != ErrInvalidLink {
		t.Fatalf("expected short token rejected, got %v", err)
	}
}

type fakeBotAPI struct {
	meUser        string
	meErr         error
	lastToken     string
	sentText      string
	webhookURL    string
	webhookSecret string
	webhookCalls  int
	webhookErr    error
	webhookInfo   WebhookInfo
	webhookInfoEr error
}

func (f *fakeBotAPI) SendText(context.Context, int64, string) error { return nil }
func (f *fakeBotAPI) SendTextWithToken(_ context.Context, tok string, _ int64, text string) error {
	f.lastToken = tok
	f.sentText = text
	return nil
}
func (f *fakeBotAPI) GetMe(_ context.Context, tok string) (string, error) {
	f.lastToken = tok
	return f.meUser, f.meErr
}
func (f *fakeBotAPI) SetWebhook(_ context.Context, tok, webhookURL, secretToken string) error {
	f.lastToken = tok
	f.webhookURL = webhookURL
	f.webhookSecret = secretToken
	f.webhookCalls++
	return f.webhookErr
}
func (f *fakeBotAPI) GetWebhookInfo(_ context.Context, tok string) (WebhookInfo, error) {
	f.lastToken = tok
	if f.webhookInfoEr != nil {
		return WebhookInfo{}, f.webhookInfoEr
	}
	info := f.webhookInfo
	if info.URL == "" {
		info.URL = f.webhookURL
	}
	return info, nil
}

func TestAdminTelegramConfigEncryptionMaskingAndRuntimeResolution(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	store := &stubStore{}
	botAPI := &fakeBotAPI{meUser: "@SimbatechWMPBot"}
	cfg := &config.Config{
		JWTSecret:                "super-secret-jwt-key-at-least-32-chars",
		IntegrationEncryptionKey: "integration-key-32-chars-minimum!",
	}
	svc := NewConfiguredService(store, cfg, botAPI, nil)
	svc.SetClock(func() time.Time { return now })

	// Initially disabled -> StartLink returns ErrDisabled (503)
	if _, err := svc.StartLink(ctx, "org-1", "user-1"); err != ErrDisabled {
		t.Fatalf("expected ErrDisabled when unconfigured, got %v", err)
	}

	// Update config with bot token + webhook secret + custom link expiry
	enabled := true
	botUser := "@SimbatechWMPBot"
	botTok := "123456:ABC-DEF1234ghIkl-zyx57W2v1u123ew11wxyz"
	whSec := "secret-webhook-token-9876"
	expiryMin := 15
	rateLim := 45
	res, err := svc.UpdateAdminConfig(ctx, "org-1", "admin-1", UpdateAdminTelegramConfigInput{
		Enabled:               &enabled,
		BotUsername:           &botUser,
		BotToken:              &botTok,
		WebhookSecret:         &whSec,
		LinkCodeExpiryMinutes: &expiryMin,
		RateLimitPerMinute:    &rateLim,
	}, RequestMeta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatalf("UpdateAdminConfig failed: %v", err)
	}
	if !res.Enabled || !res.HasBotToken || !res.HasWebhookSecret {
		t.Fatalf("unexpected admin config flags: %+v", res)
	}
	if res.BotTokenMasked != "1234••••wxyz" || res.WebhookSecretMasked != "secr••••9876" {
		t.Fatalf("unexpected masks: bot=%q secret=%q", res.BotTokenMasked, res.WebhookSecretMasked)
	}
	if strings.Contains(store.cfg.BotTokenEnc, botTok) || strings.Contains(store.cfg.WebhookSecretEnc, whSec) {
		t.Fatal("secrets must be encrypted at rest, never stored in plaintext")
	}
	if res.WebhookStatus != WebhookStatusUnverified {
		t.Fatalf("expected UNVERIFIED after token change, got %s", res.WebhookStatus)
	}

	// Verify updates webhookStatus -> VERIFIED
	verified, err := svc.VerifyAdminConfig(ctx, "org-1", "admin-1", RequestMeta{})
	if err != nil {
		t.Fatalf("VerifyAdminConfig failed: %v", err)
	}
	if verified.WebhookStatus != WebhookStatusVerified || verified.LastVerifiedAt == nil {
		t.Fatalf("expected VERIFIED status with timestamp, got %+v", verified)
	}

	// Updating without re-sending botToken preserves existing encrypted token
	newRate := 60
	res2, err := svc.UpdateAdminConfig(ctx, "org-1", "admin-1", UpdateAdminTelegramConfigInput{
		RateLimitPerMinute: &newRate,
	}, RequestMeta{})
	if err != nil {
		t.Fatalf("partial UpdateAdminConfig failed: %v", err)
	}
	if !res2.HasBotToken || res2.BotTokenMasked != "1234••••wxyz" || res2.RateLimitPerMinute != 60 {
		t.Fatalf("expected existing token preserved, got %+v", res2)
	}

	// StartLink uses custom 15 minute expiry
	link, err := svc.StartLink(ctx, "org-1", "user-1")
	if err != nil {
		t.Fatalf("StartLink failed after config enabled: %v", err)
	}
	if link.ExpiresIn != 900 || !strings.HasPrefix(link.LinkURL, "https://t.me/SimbatechWMPBot?start=") {
		t.Fatalf("unexpected link response: %+v", link)
	}
}

func TestWebhookRegistrationWithExplicitURLAndStartupAndErrorLogging(t *testing.T) {
	ctx := context.Background()
	store := &stubStore{}
	botAPI := &fakeBotAPI{meUser: "@SimbatechWMPBot"}
	cfg := &config.Config{
		AppBaseURL:               "http://localhost:8080",
		JWTSecret:                "super-secret-jwt-key-at-least-32-chars",
		IntegrationEncryptionKey: "integration-key-32-chars-minimum!",
	}
	var logBuf bytes.Buffer
	svc := NewConfiguredService(store, cfg, botAPI, nil)
	svc.SetLogger(slog.New(slog.NewTextHandler(&logBuf, nil)))

	enabled := true
	botUser := "@SimbatechWMPBot"
	botTok := "123456:ABC-DEF1234ghIkl-zyx57W2v1u123ew11wxyz"
	whSec := "secret-webhook-token-9876"
	whURL := "https://wmp.example.com/api/v1/telegram/webhook"
	_, err := svc.UpdateAdminConfig(ctx, "org-1", "admin-1", UpdateAdminTelegramConfigInput{
		Enabled:       &enabled,
		BotUsername:   &botUser,
		BotToken:      &botTok,
		WebhookSecret: &whSec,
		WebhookURL:    &whURL,
	}, RequestMeta{})
	if err != nil {
		t.Fatalf("UpdateAdminConfig failed: %v", err)
	}
	if botAPI.webhookCalls != 1 || botAPI.webhookURL != whURL || botAPI.webhookSecret != whSec {
		t.Fatalf("expected UpdateAdminConfig to call SetWebhook(%q, %q), got calls=%d url=%q secret=%q", whURL, whSec, botAPI.webhookCalls, botAPI.webhookURL, botAPI.webhookSecret)
	}

	// Even when AppBaseURL is http://localhost:8080, explicit https:// webhookUrl must be registered with webhookSecret.
	verified, err := svc.VerifyAdminConfig(ctx, "org-1", "admin-1", RequestMeta{})
	if err != nil {
		t.Fatalf("VerifyAdminConfig failed: %v", err)
	}
	if verified.WebhookStatus != WebhookStatusVerified {
		t.Fatalf("expected VERIFIED, got %s", verified.WebhookStatus)
	}
	if botAPI.webhookCalls != 2 || botAPI.webhookURL != whURL || botAPI.webhookSecret != whSec {
		t.Fatalf("expected SetWebhook(%q, %q), got calls=%d url=%q secret=%q", whURL, whSec, botAPI.webhookCalls, botAPI.webhookURL, botAPI.webhookSecret)
	}

	// Relative webhookUrl with X-Forwarded-Proto=https PublicBaseURL also registers full https:// URL
	relURL := DefaultWebhookURL
	botAPI.webhookCalls = 0
	_, err = svc.UpdateAdminConfig(ctx, "org-1", "admin-1", UpdateAdminTelegramConfigInput{
		WebhookURL: &relURL,
	}, RequestMeta{PublicBaseURL: "https://wmp-1.onrender.com"})
	if err != nil {
		t.Fatalf("UpdateAdminConfig with PublicBaseURL failed: %v", err)
	}
	if botAPI.webhookCalls != 1 || botAPI.webhookURL != "https://wmp-1.onrender.com/api/v1/telegram/webhook" || botAPI.webhookSecret != whSec {
		t.Fatalf("expected SetWebhook with PublicBaseURL, got calls=%d url=%q secret=%q", botAPI.webhookCalls, botAPI.webhookURL, botAPI.webhookSecret)
	}

	// SetWebhook failure must set ERROR status and log clearly.
	logBuf.Reset()
	botAPI.webhookErr = errors.New("telegram: bad webhook url")
	failed, err := svc.VerifyAdminConfig(ctx, "org-1", "admin-1", RequestMeta{PublicBaseURL: "https://wmp-1.onrender.com"})
	if err != nil {
		t.Fatalf("VerifyAdminConfig error = %v", err)
	}
	if failed.WebhookStatus != WebhookStatusError || failed.LastError == nil {
		t.Fatalf("expected ERROR status with LastError, got %+v", failed)
	}
	if !strings.Contains(logBuf.String(), "telegram_webhook_registration_failed") {
		t.Fatalf("expected webhook registration failure logged, got %q", logBuf.String())
	}

	// GetWebhookInfo reporting a pending delivery error marks ERROR and surfaces LastError
	botAPI.webhookErr = nil
	botAPI.webhookInfo = WebhookInfo{
		URL:              "https://wmp-1.onrender.com/api/v1/telegram/webhook",
		LastErrorMessage: "Wrong response from the webhook: 401 Unauthorized",
	}
	logBuf.Reset()
	deliveryFailed, err := svc.VerifyAdminConfig(ctx, "org-1", "admin-1", RequestMeta{PublicBaseURL: "https://wmp-1.onrender.com"})
	if err != nil {
		t.Fatalf("VerifyAdminConfig error = %v", err)
	}
	if deliveryFailed.WebhookStatus != WebhookStatusError || deliveryFailed.LastError == nil || !strings.Contains(*deliveryFailed.LastError, "401 Unauthorized") {
		t.Fatalf("expected ERROR status with 401 delivery error, got %+v", deliveryFailed)
	}
	if !strings.Contains(logBuf.String(), "telegram_webhook_delivery_error") {
		t.Fatalf("expected telegram_webhook_delivery_error logged, got %q", logBuf.String())
	}

	// Historical LastErrorDate before SetWebhook with 0 pending updates should not block verification
	botAPI.webhookInfo = WebhookInfo{
		URL:                "https://wmp-1.onrender.com/api/v1/telegram/webhook",
		PendingUpdateCount: 0,
		LastErrorDate:      time.Now().UTC().Add(-10 * time.Minute).Unix(),
		LastErrorMessage:   "Wrong response from the webhook: 401 Unauthorized",
	}
	staleCleared, err := svc.VerifyAdminConfig(ctx, "org-1", "admin-1", RequestMeta{PublicBaseURL: "https://wmp-1.onrender.com"})
	if err != nil {
		t.Fatalf("VerifyAdminConfig error = %v", err)
	}
	if staleCleared.WebhookStatus != WebhookStatusVerified || staleCleared.LastError != nil {
		t.Fatalf("expected VERIFIED when historical error predates SetWebhook, got %+v", staleCleared)
	}

	// Startup EnsureWebhooksRegistered registers fallback env config when AppBaseURL is https://
	botAPI2 := &fakeBotAPI{}
	cfg2 := &config.Config{
		AppBaseURL:            "https://api.example.com",
		TelegramBotToken:      "123456:env-bot-token",
		TelegramBotUsername:   "env_wmp_bot",
		TelegramWebhookSecret: "env-webhook-secret-at-least-32-chars",
	}
	svc2 := NewConfiguredService(&stubStore{}, cfg2, botAPI2, nil)
	svc2.EnsureWebhooksRegistered(ctx)
	if botAPI2.webhookCalls != 1 || botAPI2.webhookURL != "https://api.example.com/api/v1/telegram/webhook" || botAPI2.webhookSecret != cfg2.TelegramWebhookSecret {
		t.Fatalf("unexpected startup webhook registration: calls=%d url=%q secret=%q", botAPI2.webhookCalls, botAPI2.webhookURL, botAPI2.webhookSecret)
	}
}
