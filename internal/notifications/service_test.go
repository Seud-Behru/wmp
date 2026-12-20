package notifications

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"wmp/internal/helpers"
	"wmp/internal/mailer"
)

type stubNotifStore struct {
	enabled        bool
	telegramLinked bool
	enqueued       []DispatchInput
	enqueuedCh     [][]string
	claimed        []OutboxMessage
	sentIDs        []string
	deferredIDs    []string
	failedIDs      []string
	failedDead     []bool
	prefs          []NotificationPref
	digestOrgIDs   []string
	digestTargets  []DigestCandidate
}

func (s *stubNotifStore) ListMyNotifications(_ context.Context, _, _ string, _ bool, _ helpers.ListParams) ([]NotificationItem, int, int, error) {
	return []NotificationItem{}, 0, 0, nil
}
func (s *stubNotifStore) MarkRead(_ context.Context, _, _, _ string, _ time.Time) (*NotificationItem, error) {
	return nil, ErrNotFound
}
func (s *stubNotifStore) MarkAllRead(_ context.Context, _, _ string, _ time.Time) (int64, error) {
	return 0, nil
}
func (s *stubNotifStore) ListPrefs(_ context.Context, _, _ string) ([]NotificationPref, error) {
	return s.prefs, nil
}
func (s *stubNotifStore) UpsertPref(_ context.Context, orgID, userID string, in UpsertPrefInput, now time.Time) (*NotificationPref, error) {
	return &NotificationPref{
		ID: "p1", OrgID: orgID, UserID: userID, EventType: in.EventType, Channel: in.Channel,
		Enabled: in.Enabled, DigestFrequency: in.DigestFrequency, QuietStart: in.QuietStart, QuietEnd: in.QuietEnd, UpdatedAt: now,
	}, nil
}
func (s *stubNotifStore) IsChannelEnabled(_ context.Context, _, _, _, _ string) (bool, error) {
	return s.enabled, nil
}
func (s *stubNotifStore) HasTelegramLink(_ context.Context, _, _ string) (bool, error) {
	return s.telegramLinked, nil
}
func (s *stubNotifStore) Enqueue(_ context.Context, _ string, in DispatchInput, channels []string, _ bool, _ time.Time) error {
	s.enqueued = append(s.enqueued, in)
	s.enqueuedCh = append(s.enqueuedCh, channels)
	return nil
}
func (s *stubNotifStore) ClaimBatch(_ context.Context, _ string, _ int, _ time.Time) ([]OutboxMessage, error) {
	return s.claimed, nil
}
func (s *stubNotifStore) MarkSent(_ context.Context, id string, _ time.Time) error {
	s.sentIDs = append(s.sentIDs, id)
	return nil
}
func (s *stubNotifStore) MarkDeferred(_ context.Context, id string, _ time.Time, _ time.Time) error {
	s.deferredIDs = append(s.deferredIDs, id)
	return nil
}
func (s *stubNotifStore) MarkFailed(_ context.Context, id string, _ int, _ time.Time, _ string, dead bool, _ time.Time) error {
	s.failedIDs = append(s.failedIDs, id)
	s.failedDead = append(s.failedDead, dead)
	return nil
}
func (s *stubNotifStore) TryAdvisoryLock(_ context.Context, _ string) (bool, error) { return true, nil }
func (s *stubNotifStore) ReleaseAdvisoryLock(_ context.Context, _ string) error     { return nil }
func (s *stubNotifStore) ListOrgsForDigestHour(_ context.Context, _ int) ([]string, error) {
	return s.digestOrgIDs, nil
}
func (s *stubNotifStore) ListDailyDigestTargets(_ context.Context, _, _ string) ([]DigestCandidate, error) {
	return s.digestTargets, nil
}

type failingMailer struct{}

func (failingMailer) Send(_ context.Context, _ mailer.Message) error {
	return errors.New("smtp timeout")
}

type recordingTelegramMessenger struct {
	chatID int64
	text   string
}

func (m *recordingTelegramMessenger) SendText(_ context.Context, chatID int64, text string) error {
	m.chatID = chatID
	m.text = text
	return nil
}

func TestTelegramPreferenceRequiresConfiguredLinkedAccount(t *testing.T) {
	st := &stubNotifStore{}
	svc := NewService(st, nil)
	input := UpsertPrefInput{EventType: EventTaskAssigned, Channel: ChannelTelegram, Enabled: true}

	if _, err := svc.UpsertPref(context.Background(), "org", "user", input, "", ""); err == nil {
		t.Fatal("expected Telegram preference to fail when bot is not configured")
	}
	svc.SetTelegramEnabled(true)
	if _, err := svc.UpsertPref(context.Background(), "org", "user", input, "", ""); err == nil {
		t.Fatal("expected Telegram preference to fail when user is not linked")
	}
	st.telegramLinked = true
	if _, err := svc.UpsertPref(context.Background(), "org", "user", input, "", ""); err != nil {
		t.Fatalf("expected linked Telegram preference to succeed: %v", err)
	}
}

func TestWorkerSendsTelegramOutboxMessageToLinkedPrivateChat(t *testing.T) {
	chatID := int64(456)
	st := &stubNotifStore{
		claimed: []OutboxMessage{{
			ID: "telegram-message", Channel: ChannelTelegram, TelegramChatID: &chatID,
			Subject: "Task assigned", Body: "A task was assigned to you.",
		}},
	}
	svc := NewService(st, nil)
	messenger := &recordingTelegramMessenger{}
	worker := NewWorker("telegram-test", st, svc, &mailer.FakeMailer{}, nil)
	worker.SetTelegramMessenger(messenger)

	processed, err := worker.ProcessOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 || messenger.chatID != chatID || messenger.text != "Task assigned\n\nA task was assigned to you." {
		t.Fatalf("unexpected Telegram delivery: processed=%d chat=%d text=%q", processed, messenger.chatID, messenger.text)
	}

	st.claimed = []OutboxMessage{{ID: "long-telegram-message", Channel: ChannelTelegram, TelegramChatID: &chatID, Body: strings.Repeat("a", 4097)}}
	if _, err := worker.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := utf8.RuneCountInString(messenger.text); got != 4096 || !strings.HasSuffix(messenger.text, "...") {
		t.Fatalf("long Telegram message length=%d suffix=%q; want 4096 chars ending in ellipsis", got, messenger.text[len(messenger.text)-3:])
	}
}

func TestComputeBackoffAndQuietHoursTableDriven(t *testing.T) {
	if got := ComputeBackoff(1); got != 30*time.Second {
		t.Fatalf("attempt 1 backoff = %v, want 30s", got)
	}
	if got := ComputeBackoff(3); got != 120*time.Second {
		t.Fatalf("attempt 3 backoff = %v, want 120s", got)
	}
	if got := ComputeBackoff(10); got != time.Hour {
		t.Fatalf("attempt 10 backoff = %v, want 1h cap", got)
	}

	eat := time.FixedZone("EAT", 3*3600)
	qStart, qEnd := "22:00", "07:00"
	inQuiet, resumeAt := IsInQuietHours(time.Date(2026, 12, 9, 23, 30, 0, 0, eat), eat, &qStart, &qEnd)
	if !inQuiet || resumeAt.In(eat).Hour() != 7 {
		t.Fatalf("expected 23:30 EAT in overnight quiet hours resuming at 07:00 EAT, got quiet=%v resume=%v", inQuiet, resumeAt.In(eat))
	}
	inQuiet2, _ := IsInQuietHours(time.Date(2026, 12, 9, 10, 0, 0, 0, eat), eat, &qStart, &qEnd)
	if inQuiet2 {
		t.Fatal("expected 10:00 EAT outside overnight quiet hours")
	}
}

func TestNotificationPrefsSecurityLockedAndWorkerRetry(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	userID := "00000000-0000-0000-0000-000000000002"
	eat := time.FixedZone("EAT", 3*3600)

	st := &stubNotifStore{enabled: false}
	svc := NewService(st, nil)
	svc.SetClock(func() time.Time { return time.Date(2026, 12, 9, 23, 0, 0, 0, eat) })

	// Security events cannot be turned off -> 422
	if _, err := svc.UpsertPref(ctx, orgID, userID, UpsertPrefInput{
		EventType: EventSecurityAlert, Channel: ChannelEmail, Enabled: false,
	}, "", ""); err == nil {
		t.Fatal("expected 422 when disabling security alert")
	}

	// Non-security event respects disabled flag
	if err := svc.Notify(ctx, orgID, DispatchInput{
		RecipientUserID: userID, EventType: EventTaskAssigned, Title: "Hi", Body: "Body",
	}); err != nil {
		t.Fatalf("Notify failed: %v", err)
	}
	if len(st.enqueued) != 0 {
		t.Fatalf("expected opted-out non-security event skipped, got %d", len(st.enqueued))
	}

	// Security event ignores opt-out
	if err := svc.Notify(ctx, orgID, DispatchInput{
		RecipientUserID: userID, EventType: EventAuthOTP, Title: "OTP", Body: "Code",
	}); err != nil {
		t.Fatalf("Notify security failed: %v", err)
	}
	if len(st.enqueued) != 1 {
		t.Fatalf("expected security event always enqueued, got %d", len(st.enqueued))
	}

	// Worker handles quiet-hour deferral, email send, and retry -> dead marking
	qStart, qEnd := "22:00", "07:00"
	st.claimed = []OutboxMessage{
		{ID: "m-quiet", Channel: ChannelEmail, RecipientEmail: "a@b.com", IsSecurity: false, QuietStart: &qStart, QuietEnd: &qEnd},
		{ID: "m-sec", Channel: ChannelEmail, RecipientEmail: "a@b.com", Subject: "Alert", Body: "Login", IsSecurity: true, QuietStart: &qStart, QuietEnd: &qEnd},
	}
	fakeMail := &mailer.FakeMailer{}
	w := NewWorker("test-w1", st, svc, fakeMail, nil)
	processed, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("ProcessOnce failed: %v", err)
	}
	if processed != 1 || len(st.deferredIDs) != 1 || len(st.sentIDs) != 1 || len(fakeMail.Messages) != 1 {
		t.Fatalf("unexpected worker outcome: processed=%d deferred=%v sent=%v emails=%d", processed, st.deferredIDs, st.sentIDs, len(fakeMail.Messages))
	}

	// Failing mailer increments attempts and marks DEAD when attempts >= MaxAttempts
	st.claimed = []OutboxMessage{
		{ID: "m-fail", Channel: ChannelEmail, RecipientEmail: "a@b.com", Attempts: 4, MaxAttempts: 5, IsSecurity: true},
	}
	wFail := NewWorker("test-w2", st, svc, failingMailer{}, nil)
	if _, err := wFail.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce fail test: %v", err)
	}
	if len(st.failedDead) != 1 || !st.failedDead[0] {
		t.Fatalf("expected message marked DEAD on final attempt, got %+v", st.failedDead)
	}
}

func TestTelegramChannelIncludedInDefaultAndBridgeNotifications(t *testing.T) {
	ctx := context.Background()
	st := &stubNotifStore{
		enabled:        true,
		telegramLinked: true,
		digestOrgIDs:   []string{"org-1"},
		digestTargets:  []DigestCandidate{{OrgID: "org-1", UserID: "user-1", FullName: "Test User", OpenCount: 2, OverdueCount: 1}},
	}
	svc := NewService(st, nil)
	svc.SetTelegramEnabled(true)
	bridge := NewEventBridge(svc)

	if err := svc.Notify(ctx, "org-1", DispatchInput{
		RecipientUserID: "user-1",
		EventType:       EventTaskAssigned,
		Title:           "Default channels",
		Body:            "Body",
	}); err != nil {
		t.Fatalf("Notify default channels: %v", err)
	}
	if err := bridge.NotifyTaskAssigned(ctx, "org-1", "user-1", "t1", "T-1", "Task 1"); err != nil {
		t.Fatalf("NotifyTaskAssigned: %v", err)
	}
	if err := bridge.NotifyMentionEmail(ctx, "org-1", "user-1", "t1"); err != nil {
		t.Fatalf("NotifyMentionEmail: %v", err)
	}
	if err := bridge.NotifyDueSoon(ctx, "org-1", "user-1", "t1", "T-1", "Task 1", "2026-12-21"); err != nil {
		t.Fatalf("NotifyDueSoon: %v", err)
	}
	if err := bridge.NotifyOverdue(ctx, "org-1", "user-1", "t1", "T-1", "Task 1", "2026-12-19"); err != nil {
		t.Fatalf("NotifyOverdue: %v", err)
	}
	if err := bridge.NotifyPenaltyProposed(ctx, "org-1", "user-1", "p1", 1); err != nil {
		t.Fatalf("NotifyPenaltyProposed: %v", err)
	}
	if err := bridge.NotifyWorkLogReviewed(ctx, "org-1", "user-1", "w1", "APPROVED", ""); err != nil {
		t.Fatalf("NotifyWorkLogReviewed: %v", err)
	}
	if _, err := svc.SendDailyDigests(ctx); err != nil {
		t.Fatalf("SendDailyDigests: %v", err)
	}

	if len(st.enqueuedCh) != 8 {
		t.Fatalf("expected 8 enqueued notifications, got %d", len(st.enqueuedCh))
	}
	for i, chs := range st.enqueuedCh {
		hasTelegram := false
		for _, ch := range chs {
			if ch == ChannelTelegram {
				hasTelegram = true
				break
			}
		}
		if !hasTelegram {
			t.Fatalf("notification %d (%s) missing %q channel: got %v", i, st.enqueued[i].EventType, ChannelTelegram, chs)
		}
	}
}
