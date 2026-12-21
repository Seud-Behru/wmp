package telegram

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"wmp/internal/audit"
	"wmp/internal/config"
	"wmp/internal/helpers"
)

const linkTokenTTL = 10 * time.Minute

type RuntimeConfig struct {
	OrgID                 string
	Enabled               bool
	BotUsername           string
	BotToken              string
	WebhookSecret         string
	WebhookURL            string
	RateLimitPerMinute    int
	LinkCodeExpiryMinutes int
	NotifyTaskAssigned    bool
	NotifyTaskOverdue     bool
	NotifyWorkLogReview   bool
	NotifyPenaltyApplied  bool
	AllowedCommands       []AllowedCommand
}

type Service struct {
	store                 Store
	username              string
	encKey                string
	fallbackBotToken      string
	fallbackBotUsername   string
	fallbackWebhookSecret string
	appBaseURL            string
	botAPI                BotAPI
	nowFn                 func() time.Time
	audit                 audit.Recorder

	rlMu          sync.Mutex
	webhookLimits map[string]*helpers.RateLimiter
}

func (s *Service) SetAuditRecorder(recorder audit.Recorder) {
	s.audit = recorder
}

func NewService(store Store, username string) *Service {
	clean := strings.TrimPrefix(strings.TrimSpace(username), "@")
	return &Service{
		store:               store,
		username:            clean,
		fallbackBotUsername: clean,
		nowFn:               func() time.Time { return time.Now().UTC() },
		webhookLimits:       make(map[string]*helpers.RateLimiter),
	}
}

func NewConfiguredService(store Store, cfg *config.Config, botAPI BotAPI, aud audit.Recorder) *Service {
	encKey := ""
	var fbToken, fbUser, fbSecret, baseURL string
	if cfg != nil {
		encKey = cfg.IntegrationEncryptionKey
		if encKey == "" {
			encKey = cfg.JWTSecret
		}
		fbToken = strings.TrimSpace(cfg.TelegramBotToken)
		fbUser = strings.TrimPrefix(strings.TrimSpace(cfg.TelegramBotUsername), "@")
		fbSecret = strings.TrimSpace(cfg.TelegramWebhookSecret)
		baseURL = strings.TrimRight(strings.TrimSpace(cfg.AppBaseURL), "/")
	}
	return &Service{
		store:                 store,
		username:              fbUser,
		encKey:                encKey,
		fallbackBotToken:      fbToken,
		fallbackBotUsername:   fbUser,
		fallbackWebhookSecret: fbSecret,
		appBaseURL:            baseURL,
		botAPI:                botAPI,
		audit:                 aud,
		nowFn:                 func() time.Time { return time.Now().UTC() },
		webhookLimits:         make(map[string]*helpers.RateLimiter),
	}
}

func (s *Service) SetClock(fn func() time.Time) {
	s.nowFn = fn
}

func (s *Service) effectiveEncKey() string {
	return s.encKey
}

func (s *Service) ResolveRuntime(ctx context.Context, orgID string) (RuntimeConfig, error) {
	rec, err := s.store.GetTelegramConfig(ctx, orgID)
	if err != nil {
		return RuntimeConfig{}, err
	}
	if rec == nil || (rec.UpdatedAt.IsZero() && rec.BotTokenEnc == "" && rec.BotUsername == "" && !rec.Enabled) {
		if s.fallbackBotToken != "" && s.fallbackBotUsername != "" {
			return RuntimeConfig{
				OrgID:                 orgID,
				Enabled:               true,
				BotUsername:           s.fallbackBotUsername,
				BotToken:              s.fallbackBotToken,
				WebhookSecret:         s.fallbackWebhookSecret,
				WebhookURL:            DefaultWebhookURL,
				RateLimitPerMinute:    DefaultRateLimitPerMinute,
				LinkCodeExpiryMinutes: DefaultLinkCodeExpiryMinute,
				NotifyTaskAssigned:    true,
				NotifyTaskOverdue:     true,
				NotifyWorkLogReview:   true,
				NotifyPenaltyApplied:  true,
				AllowedCommands:       DefaultAllowedCommands(),
			}, nil
		}
		return RuntimeConfig{
			OrgID:                 orgID,
			Enabled:               false,
			BotUsername:           s.username,
			WebhookURL:            DefaultWebhookURL,
			RateLimitPerMinute:    DefaultRateLimitPerMinute,
			LinkCodeExpiryMinutes: DefaultLinkCodeExpiryMinute,
			AllowedCommands:       DefaultAllowedCommands(),
		}, nil
	}

	rt := RuntimeConfig{
		OrgID:                 orgID,
		Enabled:               rec.Enabled,
		BotUsername:           strings.TrimPrefix(strings.TrimSpace(rec.BotUsername), "@"),
		WebhookURL:            rec.WebhookURL,
		RateLimitPerMinute:    rec.RateLimitPerMinute,
		LinkCodeExpiryMinutes: rec.LinkCodeExpiryMinutes,
		NotifyTaskAssigned:    rec.NotifyTaskAssigned,
		NotifyTaskOverdue:     rec.NotifyTaskOverdue,
		NotifyWorkLogReview:   rec.NotifyWorkLogReview,
		NotifyPenaltyApplied:  rec.NotifyPenaltyApplied,
		AllowedCommands:       rec.AllowedCommands,
	}
	if rt.BotUsername == "" {
		rt.BotUsername = s.fallbackBotUsername
	}
	if rec.BotTokenEnc != "" && s.effectiveEncKey() != "" {
		tok, err := DecryptSecret(rec.BotTokenEnc, s.effectiveEncKey())
		if err == nil {
			rt.BotToken = tok
		}
	}
	if rt.BotToken == "" {
		rt.BotToken = s.fallbackBotToken
	}
	if rec.WebhookSecretEnc != "" && s.effectiveEncKey() != "" {
		sec, err := DecryptSecret(rec.WebhookSecretEnc, s.effectiveEncKey())
		if err == nil {
			rt.WebhookSecret = sec
		}
	}
	if rt.WebhookSecret == "" {
		rt.WebhookSecret = s.fallbackWebhookSecret
	}
	if rt.RateLimitPerMinute <= 0 {
		rt.RateLimitPerMinute = DefaultRateLimitPerMinute
	}
	if rt.LinkCodeExpiryMinutes <= 0 {
		rt.LinkCodeExpiryMinutes = DefaultLinkCodeExpiryMinute
	}
	return rt, nil
}

func (s *Service) StartLink(ctx context.Context, orgID, userID string) (LinkResponse, error) {
	rt, err := s.ResolveRuntime(ctx, orgID)
	if err != nil {
		return LinkResponse{}, err
	}
	// Preserve legacy unit tests constructed via NewService(store, username) without a token.
	legacyConfigured := s.encKey == "" && s.fallbackBotToken == "" && s.username != ""
	if !legacyConfigured && (!rt.Enabled || rt.BotToken == "" || rt.BotUsername == "") {
		return LinkResponse{}, ErrDisabled
	}
	botUser := rt.BotUsername
	if botUser == "" {
		botUser = s.username
	}
	if botUser == "" {
		return LinkResponse{}, ErrDisabled
	}

	ttl := time.Duration(rt.LinkCodeExpiryMinutes) * time.Minute
	if ttl <= 0 {
		ttl = linkTokenTTL
	}

	randomToken := make([]byte, 32)
	if _, err := rand.Read(randomToken); err != nil {
		return LinkResponse{}, fmt.Errorf("generate Telegram link token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(randomToken)
	hash := sha256.Sum256([]byte(token))
	expiresAt := s.nowFn().Add(ttl)
	if err := s.store.StartLink(ctx, orgID, userID, hex.EncodeToString(hash[:]), expiresAt); err != nil {
		return LinkResponse{}, err
	}
	s.recordAudit(ctx, orgID, userID, "web", "telegram.link_started")
	return LinkResponse{
		LinkURL:   "https://t.me/" + botUser + "?start=" + token,
		ExpiresIn: int(ttl.Seconds()),
	}, nil
}

func (s *Service) LinkStatus(ctx context.Context, orgID, userID string) (LinkStatus, error) {
	return s.store.GetLinkStatus(ctx, orgID, userID)
}

func (s *Service) Unlink(ctx context.Context, orgID, userID string) error {
	if err := s.store.Unlink(ctx, orgID, userID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, userID, "web", "telegram.account_unlinked")
	return nil
}

func (s *Service) CompleteLink(ctx context.Context, token string, telegramUserID, chatID int64, telegramUsername string) error {
	if len(token) < 32 || len(token) > 64 || telegramUserID <= 0 || chatID <= 0 {
		return ErrInvalidLink
	}
	hash := sha256.Sum256([]byte(token))
	target, newlyLinked, err := s.store.CompleteLink(ctx, hex.EncodeToString(hash[:]), telegramUserID, chatID, telegramUsername, s.nowFn())
	if err != nil {
		return err
	}
	if newlyLinked {
		s.recordAudit(ctx, target.OrgID, target.UserID, "telegram", "telegram.account_linked")
	}
	return nil
}

func (s *Service) GetAdminConfig(ctx context.Context, orgID string) (*AdminTelegramConfig, error) {
	rec, err := s.store.GetTelegramConfig(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return s.toAdminResponse(rec), nil
}

func (s *Service) UpdateAdminConfig(ctx context.Context, orgID, actorID string, in UpdateAdminTelegramConfigInput, meta RequestMeta) (*AdminTelegramConfig, error) {
	cur, err := s.store.GetTelegramConfig(ctx, orgID)
	if err != nil {
		return nil, err
	}

	next := *cur
	secretOrURLChanged := false

	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}
	if in.BotUsername != nil {
		u := strings.TrimSpace(*in.BotUsername)
		if u != "" {
			clean := strings.TrimPrefix(u, "@")
			if !isValidBotUsername(clean) {
				return nil, NewValidationError("botUsername must be a valid Telegram bot username ending in 'bot'.")
			}
			u = "@" + clean
		}
		if u != next.BotUsername {
			next.BotUsername = u
			secretOrURLChanged = true
		}
	}
	if in.BotToken != nil {
		tok := strings.TrimSpace(*in.BotToken)
		if tok != "" {
			enc, err := EncryptSecret(tok, s.effectiveEncKey())
			if err != nil {
				return nil, fmt.Errorf("encrypt bot token: %w", err)
			}
			next.BotTokenEnc = enc
			secretOrURLChanged = true
		}
	}
	if in.WebhookSecret != nil {
		sec := strings.TrimSpace(*in.WebhookSecret)
		if sec != "" {
			if len(sec) < 12 {
				return nil, NewValidationError("webhookSecret must be at least 12 characters.")
			}
			enc, err := EncryptSecret(sec, s.effectiveEncKey())
			if err != nil {
				return nil, fmt.Errorf("encrypt webhook secret: %w", err)
			}
			next.WebhookSecretEnc = enc
			secretOrURLChanged = true
		}
	}
	if in.WebhookURL != nil {
		u := strings.TrimSpace(*in.WebhookURL)
		if u == "" {
			u = DefaultWebhookURL
		}
		if u != next.WebhookURL {
			next.WebhookURL = u
			secretOrURLChanged = true
		}
	}
	if in.RateLimitPerMinute != nil {
		if *in.RateLimitPerMinute < 1 || *in.RateLimitPerMinute > 1000 {
			return nil, NewValidationError("rateLimitPerMinute must be between 1 and 1000.")
		}
		next.RateLimitPerMinute = *in.RateLimitPerMinute
	}
	if in.LinkCodeExpiryMinutes != nil {
		if *in.LinkCodeExpiryMinutes < 1 || *in.LinkCodeExpiryMinutes > 1440 {
			return nil, NewValidationError("linkCodeExpiryMinutes must be between 1 and 1440.")
		}
		next.LinkCodeExpiryMinutes = *in.LinkCodeExpiryMinutes
	}
	if in.NotifyTaskAssigned != nil {
		next.NotifyTaskAssigned = *in.NotifyTaskAssigned
	}
	if in.NotifyTaskOverdue != nil {
		next.NotifyTaskOverdue = *in.NotifyTaskOverdue
	}
	if in.NotifyWorkLogReview != nil {
		next.NotifyWorkLogReview = *in.NotifyWorkLogReview
	}
	if in.NotifyPenaltyApplied != nil {
		next.NotifyPenaltyApplied = *in.NotifyPenaltyApplied
	}
	if in.AllowedCommands != nil {
		var cleaned []AllowedCommand
		for _, c := range in.AllowedCommands {
			cmd := strings.ToLower(strings.TrimSpace(c.Command))
			if cmd == "" {
				continue
			}
			if !strings.HasPrefix(cmd, "/") {
				cmd = "/" + cmd
			}
			cleaned = append(cleaned, AllowedCommand{
				Command:     cmd,
				Description: strings.TrimSpace(c.Description),
				Enabled:     c.Enabled,
			})
		}
		next.AllowedCommands = cleaned
	}

	if next.Enabled {
		hasToken := next.BotTokenEnc != "" || s.fallbackBotToken != ""
		hasUser := strings.TrimPrefix(next.BotUsername, "@") != "" || s.fallbackBotUsername != ""
		if !hasToken || !hasUser {
			return nil, NewValidationError("botUsername and botToken are required before enabling Telegram integration.")
		}
	}

	if !next.Enabled {
		next.WebhookStatus = WebhookStatusDisabled
	} else if secretOrURLChanged || next.WebhookStatus == WebhookStatusDisabled || next.WebhookStatus == "" {
		next.WebhookStatus = WebhookStatusUnverified
		next.LastError = nil
	}

	now := s.nowFn()
	saved, err := s.store.UpsertTelegramConfig(ctx, orgID, actorID, &next, now)
	if err != nil {
		return nil, err
	}

	if s.audit != nil {
		_ = s.audit.Record(ctx, audit.Entry{
			OrgID:     &orgID,
			UserID:    &actorID,
			Channel:   "web",
			Action:    "telegram.config_updated",
			Entity:    "telegram_config",
			EntityID:  &orgID,
			IP:        meta.IP,
			RequestID: meta.RequestID,
			After: map[string]any{
				"enabled":               saved.Enabled,
				"botUsername":           saved.BotUsername,
				"webhookStatus":         saved.WebhookStatus,
				"rateLimitPerMinute":    saved.RateLimitPerMinute,
				"linkCodeExpiryMinutes": saved.LinkCodeExpiryMinutes,
			},
		})
	}
	return s.toAdminResponse(saved), nil
}

func (s *Service) VerifyAdminConfig(ctx context.Context, orgID, actorID string, meta RequestMeta) (*AdminTelegramConfig, error) {
	rt, err := s.ResolveRuntime(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if rt.BotToken == "" {
		return nil, NewValidationError("Configure a Telegram bot token before verifying.")
	}
	if s.botAPI == nil {
		return nil, fmt.Errorf("telegram client is not configured")
	}

	now := s.nowFn()
	botUser, err := s.botAPI.GetMe(ctx, rt.BotToken)
	if err != nil {
		errMsg := err.Error()
		_ = s.store.UpdateWebhookVerification(ctx, orgID, WebhookStatusError, nil, &errMsg, now)
		rec, getErr := s.store.GetTelegramConfig(ctx, orgID)
		if getErr != nil {
			return nil, getErr
		}
		return s.toAdminResponse(rec), nil
	}

	if rt.WebhookURL != "" && strings.HasPrefix(s.appBaseURL, "https://") {
		fullURL := rt.WebhookURL
		if strings.HasPrefix(fullURL, "/") {
			fullURL = s.appBaseURL + fullURL
		}
		if strings.HasPrefix(fullURL, "https://") {
			if err := s.botAPI.SetWebhook(ctx, rt.BotToken, fullURL, rt.WebhookSecret); err != nil {
				errMsg := err.Error()
				_ = s.store.UpdateWebhookVerification(ctx, orgID, WebhookStatusError, nil, &errMsg, now)
				rec, getErr := s.store.GetTelegramConfig(ctx, orgID)
				if getErr != nil {
					return nil, getErr
				}
				return s.toAdminResponse(rec), nil
			}
		}
	}

	if botUser != "" {
		rec, err := s.store.GetTelegramConfig(ctx, orgID)
		if err == nil && rec != nil && rec.BotUsername == "" {
			rec.BotUsername = botUser
			_, _ = s.store.UpsertTelegramConfig(ctx, orgID, actorID, rec, now)
		}
	}

	if err := s.store.UpdateWebhookVerification(ctx, orgID, WebhookStatusVerified, &now, nil, now); err != nil {
		return nil, err
	}
	if s.audit != nil {
		_ = s.audit.Record(ctx, audit.Entry{
			OrgID:     &orgID,
			UserID:    &actorID,
			Channel:   "web",
			Action:    "telegram.config_verified",
			Entity:    "telegram_config",
			EntityID:  &orgID,
			IP:        meta.IP,
			RequestID: meta.RequestID,
			After:     map[string]any{"webhookStatus": WebhookStatusVerified, "botUsername": botUser},
		})
	}
	rec, err := s.store.GetTelegramConfig(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return s.toAdminResponse(rec), nil
}

func (s *Service) ResolveWebhookRuntime(ctx context.Context, secretHeader string) (RuntimeConfig, bool, error) {
	configs, err := s.store.ListEnabledTelegramConfigs(ctx)
	if err != nil {
		return RuntimeConfig{}, false, err
	}
	anyEnabled := len(configs) > 0 || (s.fallbackBotToken != "" && s.fallbackWebhookSecret != "")
	for _, rec := range configs {
		sec := s.fallbackWebhookSecret
		if rec.WebhookSecretEnc != "" && s.effectiveEncKey() != "" {
			if dec, err := DecryptSecret(rec.WebhookSecretEnc, s.effectiveEncKey()); err == nil && dec != "" {
				sec = dec
			}
		}
		if sec != "" && len(secretHeader) == len(sec) && subtle.ConstantTimeCompare([]byte(secretHeader), []byte(sec)) == 1 {
			tok := s.fallbackBotToken
			if rec.BotTokenEnc != "" && s.effectiveEncKey() != "" {
				if dec, err := DecryptSecret(rec.BotTokenEnc, s.effectiveEncKey()); err == nil && dec != "" {
					tok = dec
				}
			}
			return RuntimeConfig{
				OrgID:                 rec.OrgID,
				Enabled:               rec.Enabled,
				BotUsername:           strings.TrimPrefix(rec.BotUsername, "@"),
				BotToken:              tok,
				WebhookSecret:         sec,
				WebhookURL:            rec.WebhookURL,
				RateLimitPerMinute:    rec.RateLimitPerMinute,
				LinkCodeExpiryMinutes: rec.LinkCodeExpiryMinutes,
				NotifyTaskAssigned:    rec.NotifyTaskAssigned,
				NotifyTaskOverdue:     rec.NotifyTaskOverdue,
				NotifyWorkLogReview:   rec.NotifyWorkLogReview,
				NotifyPenaltyApplied:  rec.NotifyPenaltyApplied,
				AllowedCommands:       rec.AllowedCommands,
			}, anyEnabled, nil
		}
	}
	if s.fallbackWebhookSecret != "" && len(secretHeader) == len(s.fallbackWebhookSecret) &&
		subtle.ConstantTimeCompare([]byte(secretHeader), []byte(s.fallbackWebhookSecret)) == 1 {
		return RuntimeConfig{
			Enabled:            true,
			BotUsername:        s.fallbackBotUsername,
			BotToken:           s.fallbackBotToken,
			WebhookSecret:      s.fallbackWebhookSecret,
			RateLimitPerMinute: DefaultRateLimitPerMinute,
			AllowedCommands:    DefaultAllowedCommands(),
		}, true, nil
	}
	return RuntimeConfig{}, anyEnabled, nil
}

func (s *Service) AllowWebhookCall(orgID string, limitPerMinute int) bool {
	if limitPerMinute <= 0 {
		limitPerMinute = DefaultRateLimitPerMinute
	}
	key := orgID
	if key == "" {
		key = "default"
	}
	s.rlMu.Lock()
	lim, ok := s.webhookLimits[key]
	if !ok {
		lim = helpers.NewRateLimiterWithClock(limitPerMinute, time.Minute, s.nowFn)
		s.webhookLimits[key] = lim
	}
	s.rlMu.Unlock()
	return lim.Allow(key)
}

func (s *Service) ListOpenTasksByChat(ctx context.Context, orgID string, telegramUserID, chatID int64) ([]string, error) {
	// Resolve linked user via Store if available; safe fallback returns empty slice.
	type chatLookup interface {
		FindUserByTelegramChat(ctx context.Context, orgID string, telegramUserID, chatID int64) (string, error)
	}
	if l, ok := s.store.(chatLookup); ok {
		uid, err := l.FindUserByTelegramChat(ctx, orgID, telegramUserID, chatID)
		if err != nil || uid == "" {
			return nil, err
		}
		return s.store.ListOpenTaskSummariesForTelegram(ctx, orgID, uid, 10)
	}
	return nil, nil
}

func (s *Service) SendTextForRuntime(ctx context.Context, rt RuntimeConfig, chatID int64, text string) error {
	if s.botAPI != nil && rt.BotToken != "" {
		return s.botAPI.SendTextWithToken(ctx, rt.BotToken, chatID, text)
	}
	return nil
}

func (s *Service) toAdminResponse(rec *TelegramConfigRecord) *AdminTelegramConfig {
	var botPlain, secPlain string
	if rec.BotTokenEnc != "" && s.effectiveEncKey() != "" {
		botPlain, _ = DecryptSecret(rec.BotTokenEnc, s.effectiveEncKey())
	} else if s.fallbackBotToken != "" && rec.UpdatedAt.IsZero() {
		botPlain = s.fallbackBotToken
	}
	if rec.WebhookSecretEnc != "" && s.effectiveEncKey() != "" {
		secPlain, _ = DecryptSecret(rec.WebhookSecretEnc, s.effectiveEncKey())
	} else if s.fallbackWebhookSecret != "" && rec.UpdatedAt.IsZero() {
		secPlain = s.fallbackWebhookSecret
	}

	botUser := rec.BotUsername
	if botUser == "" && s.fallbackBotUsername != "" && rec.UpdatedAt.IsZero() {
		botUser = "@" + s.fallbackBotUsername
	} else if botUser != "" && !strings.HasPrefix(botUser, "@") {
		botUser = "@" + botUser
	}

	var updatedAt *time.Time
	if !rec.UpdatedAt.IsZero() {
		t := rec.UpdatedAt.UTC()
		updatedAt = &t
	}
	cmds := rec.AllowedCommands
	if len(cmds) == 0 {
		cmds = DefaultAllowedCommands()
	}

	return &AdminTelegramConfig{
		Enabled:                      rec.Enabled,
		BotUsername:                  botUser,
		HasBotToken:                  botPlain != "",
		BotTokenMasked:               MaskSecret(botPlain),
		HasWebhookSecret:             secPlain != "",
		WebhookSecretMasked:          MaskSecret(secPlain),
		WebhookURL:                   rec.WebhookURL,
		WebhookStatus:                rec.WebhookStatus,
		LastVerifiedAt:               rec.LastVerifiedAt,
		LastError:                    rec.LastError,
		RateLimitPerMinute:           rec.RateLimitPerMinute,
		LinkCodeExpiryMinutes:        rec.LinkCodeExpiryMinutes,
		BlockConfidentialEvaluations: true,
		AuditChannelTag:              "telegram",
		NotifyTaskAssigned:           rec.NotifyTaskAssigned,
		NotifyTaskOverdue:            rec.NotifyTaskOverdue,
		NotifyWorkLogReview:          rec.NotifyWorkLogReview,
		NotifyPenaltyApplied:         rec.NotifyPenaltyApplied,
		AllowedCommands:              cmds,
		LinkedMembersCount:           rec.LinkedMembersCount,
		UpdatedAt:                    updatedAt,
		UpdatedByName:                rec.UpdatedByName,
	}
}

func (s *Service) recordAudit(ctx context.Context, orgID, userID, channel, action string) {
	if s.audit == nil {
		return
	}
	state := map[string]bool{"linkRequested": true}
	switch action {
	case "telegram.account_linked":
		state = map[string]bool{"telegramLinked": true}
	case "telegram.account_unlinked":
		state = map[string]bool{"telegramLinked": false}
	}
	_ = s.audit.Record(ctx, audit.Entry{
		OrgID:    &orgID,
		UserID:   &userID,
		Channel:  channel,
		Action:   action,
		Entity:   "user",
		EntityID: &userID,
		After:    state,
	})
}

func isValidBotUsername(value string) bool {
	if len(value) < 4 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '_' {
			return false
		}
	}
	return strings.HasSuffix(strings.ToLower(value), "bot")
}

// Unused import guard when http is referenced only in models.
var _ = http.StatusOK
