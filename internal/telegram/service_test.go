package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"testing"
	"time"
)

type stubStore struct {
	tokenHash      string
	expiresAt      time.Time
	complete       bool
	completeID     int64
	completeChatID int64
	isLinked       bool
}

func (s *stubStore) StartLink(_ context.Context, _, _ string, tokenHash string, expiresAt time.Time) error {
	s.tokenHash = tokenHash
	s.expiresAt = expiresAt
	return nil
}

func (s *stubStore) IsLinked(context.Context, string, string) (bool, error) {
	return s.isLinked, nil
}

func (s *stubStore) Unlink(context.Context, string, string) error {
	s.isLinked = false
	return nil
}

func (s *stubStore) CompleteLink(_ context.Context, hash string, userID, chatID int64, _ time.Time) (LinkTarget, bool, error) {
	s.tokenHash = hash
	s.completeID = userID
	s.completeChatID = chatID
	return LinkTarget{OrgID: "test-org", UserID: "test-user"}, s.complete, nil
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

	if err := svc.CompleteLink(context.Background(), token, 123, 456); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(token))
	if store.tokenHash != hex.EncodeToString(hash[:]) || store.completeID != 123 || store.completeChatID != 456 {
		t.Fatalf("unexpected link completion inputs: hash=%q user=%d chat=%d", store.tokenHash, store.completeID, store.completeChatID)
	}
	if err := svc.CompleteLink(context.Background(), "short", 123, 456); err != ErrInvalidLink {
		t.Fatalf("expected short token rejected, got %v", err)
	}
}
