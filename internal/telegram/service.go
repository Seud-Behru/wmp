package telegram

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"wmp/internal/audit"
)

const linkTokenTTL = 10 * time.Minute

type Service struct {
	store    Store
	username string
	nowFn    func() time.Time
	audit    audit.Recorder
}

func (s *Service) SetAuditRecorder(recorder audit.Recorder) {
	s.audit = recorder
}

func NewService(store Store, username string) *Service {
	return &Service{
		store:    store,
		username: strings.TrimPrefix(strings.TrimSpace(username), "@"),
		nowFn:    func() time.Time { return time.Now().UTC() },
	}
}

func (s *Service) SetClock(fn func() time.Time) {
	s.nowFn = fn
}

func (s *Service) StartLink(ctx context.Context, orgID, userID string) (LinkResponse, error) {
	randomToken := make([]byte, 32)
	if _, err := rand.Read(randomToken); err != nil {
		return LinkResponse{}, fmt.Errorf("generate Telegram link token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(randomToken)
	hash := sha256.Sum256([]byte(token))
	expiresAt := s.nowFn().Add(linkTokenTTL)
	if err := s.store.StartLink(ctx, orgID, userID, hex.EncodeToString(hash[:]), expiresAt); err != nil {
		return LinkResponse{}, err
	}
	s.recordAudit(ctx, orgID, userID, "web", "telegram.link_started")
	return LinkResponse{
		LinkURL:   "https://t.me/" + s.username + "?start=" + token,
		ExpiresIn: int(linkTokenTTL.Seconds()),
	}, nil
}

func (s *Service) LinkStatus(ctx context.Context, orgID, userID string) (LinkStatus, error) {
	linked, err := s.store.IsLinked(ctx, orgID, userID)
	if err != nil {
		return LinkStatus{}, err
	}
	return LinkStatus{Linked: linked}, nil
}

func (s *Service) Unlink(ctx context.Context, orgID, userID string) error {
	if err := s.store.Unlink(ctx, orgID, userID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, userID, "web", "telegram.account_unlinked")
	return nil
}

func (s *Service) CompleteLink(ctx context.Context, token string, telegramUserID, chatID int64) error {
	if len(token) < 32 || len(token) > 64 || telegramUserID <= 0 || chatID <= 0 {
		return ErrInvalidLink
	}
	hash := sha256.Sum256([]byte(token))
	target, newlyLinked, err := s.store.CompleteLink(ctx, hex.EncodeToString(hash[:]), telegramUserID, chatID, s.nowFn())
	if err != nil {
		return err
	}
	if newlyLinked {
		s.recordAudit(ctx, target.OrgID, target.UserID, "telegram", "telegram.account_linked")
	}
	return nil
}

func (s *Service) recordAudit(ctx context.Context, orgID, userID, channel, action string) {
	if s.audit == nil {
		return
	}
	state := map[string]bool{"linkRequested": true}
	if action == "telegram.account_linked" {
		state = map[string]bool{"telegramLinked": true}
	} else if action == "telegram.account_unlinked" {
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
