package notifications

import (
	"context"
	"fmt"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
)

type TelegramOrgSettings struct {
	Enabled              bool
	BotToken             string
	NotifyTaskAssigned   bool
	NotifyTaskOverdue    bool
	NotifyWorkLogReview  bool
	NotifyPenaltyApplied bool
}

func (s TelegramOrgSettings) AllowsEvent(eventType string) bool {
	if !s.Enabled || s.BotToken == "" {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(eventType)) {
	case EventTaskAssigned:
		return s.NotifyTaskAssigned
	case EventTaskOverdue:
		return s.NotifyTaskOverdue
	case EventWorkLogReviewed:
		return s.NotifyWorkLogReview
	case EventPenaltyProposed, "PENALTY_APPLIED":
		return s.NotifyPenaltyApplied
	default:
		return true
	}
}

type TelegramSettingsProvider interface {
	GetOrgTelegramSettings(ctx context.Context, orgID string) (TelegramOrgSettings, error)
}

type Service struct {
	store            Store
	audit            audit.Recorder
	nowFn            func() time.Time
	loc              *time.Location
	telegramEnabled  bool
	telegramProvider TelegramSettingsProvider
}

func (s *Service) SetTelegramEnabled(enabled bool) {
	s.telegramEnabled = enabled
}

func (s *Service) SetTelegramSettingsProvider(provider TelegramSettingsProvider) {
	s.telegramProvider = provider
}

func (s *Service) isTelegramEnabledForOrg(ctx context.Context, orgID, eventType string) (bool, error) {
	if s.telegramProvider != nil {
		settings, err := s.telegramProvider.GetOrgTelegramSettings(ctx, orgID)
		if err != nil {
			return false, err
		}
		if eventType == "" {
			return settings.Enabled && settings.BotToken != "", nil
		}
		return settings.AllowsEvent(eventType), nil
	}
	return s.telegramEnabled, nil
}

func NewService(store Store, aud audit.Recorder) *Service {
	loc, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	return &Service{
		store: store,
		audit: aud,
		nowFn: func() time.Time { return time.Now().UTC() },
		loc:   loc,
	}
}

func (s *Service) SetClock(fn func() time.Time) {
	s.nowFn = fn
}

func (s *Service) ListMyNotifications(ctx context.Context, orgID, userID string, unreadOnly bool, lp helpers.ListParams) (NotificationsPage, error) {
	items, total, unread, err := s.store.ListMyNotifications(ctx, orgID, userID, unreadOnly, lp)
	if err != nil {
		return NotificationsPage{}, err
	}
	return NotificationsPage{
		Items:       items,
		Total:       total,
		UnreadCount: unread,
		Page:        lp.Page,
		PageSize:    lp.PageSize,
	}, nil
}

func (s *Service) MarkRead(ctx context.Context, orgID, userID, notificationID string) (*NotificationItem, error) {
	return s.store.MarkRead(ctx, orgID, userID, notificationID, s.nowFn())
}

func (s *Service) MarkAllRead(ctx context.Context, orgID, userID string) (int64, error) {
	return s.store.MarkAllRead(ctx, orgID, userID, s.nowFn())
}

func (s *Service) ListPrefs(ctx context.Context, orgID, userID string) ([]NotificationPref, error) {
	return s.store.ListPrefs(ctx, orgID, userID)
}

func (s *Service) UpsertPref(ctx context.Context, orgID, userID string, in UpsertPrefInput, ip, reqID string) (*NotificationPref, error) {
	in.EventType = strings.ToUpper(strings.TrimSpace(in.EventType))
	if in.EventType == "" {
		return nil, NewValidationError("eventType is required.")
	}
	in.Channel = strings.ToLower(strings.TrimSpace(in.Channel))
	if in.Channel != ChannelInApp && in.Channel != ChannelEmail && in.Channel != ChannelTelegram {
		return nil, NewValidationError("channel must be in_app, email, or telegram.")
	}
	if in.Channel == ChannelTelegram && in.Enabled {
		tgEnabled, err := s.isTelegramEnabledForOrg(ctx, orgID, "")
		if err != nil {
			return nil, err
		}
		if !tgEnabled {
			return nil, NewValidationError("Telegram notifications are not configured.")
		}
		linked, err := s.store.HasTelegramLink(ctx, orgID, userID)
		if err != nil {
			return nil, err
		}
		if !linked {
			return nil, NewValidationError("Link your Telegram account before enabling Telegram notifications.")
		}
	}
	if IsSecurityEvent(in.EventType) && !in.Enabled {
		return nil, NewValidationError("Security notifications cannot be disabled.")
	}
	if in.DigestFrequency == "" {
		in.DigestFrequency = DigestNone
	}
	in.DigestFrequency = strings.ToUpper(strings.TrimSpace(in.DigestFrequency))
	if in.DigestFrequency != DigestNone && in.DigestFrequency != DigestDaily && in.DigestFrequency != DigestWeekly {
		return nil, NewValidationError("digestFrequency must be NONE, DAILY, or WEEKLY.")
	}

	if (in.QuietStart != nil && *in.QuietStart != "") != (in.QuietEnd != nil && *in.QuietEnd != "") {
		return nil, NewValidationError("Both quietStart and quietEnd must be provided together (HH:MM).")
	}
	if in.QuietStart != nil && *in.QuietStart != "" {
		if _, err := time.Parse("15:04", *in.QuietStart); err != nil {
			return nil, NewValidationError("quietStart must be in HH:MM format.")
		}
		if _, err := time.Parse("15:04", *in.QuietEnd); err != nil {
			return nil, NewValidationError("quietEnd must be in HH:MM format.")
		}
	}

	pref, err := s.store.UpsertPref(ctx, orgID, userID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	if s.audit != nil {
		_ = s.audit.Record(ctx, audit.Entry{
			OrgID:     &orgID,
			UserID:    &userID,
			Channel:   "web",
			Action:    "notifications.pref_updated",
			Entity:    "notification_pref",
			EntityID:  &pref.ID,
			After:     pref,
			IP:        ip,
			RequestID: reqID,
		})
	}
	return pref, nil
}

// Notify enqueues in-app + outbound channel messages according to user preferences (BR-12).
// Security events ignore opt-out preferences and always deliver.
func (s *Service) Notify(ctx context.Context, orgID string, in DispatchInput) error {
	if orgID == "" || in.RecipientUserID == "" {
		return nil
	}
	in.EventType = strings.ToUpper(strings.TrimSpace(in.EventType))
	if in.EventType == "" {
		in.EventType = "GENERAL"
	}
	isSec := IsSecurityEvent(in.EventType)

	channels := in.Channels
	if len(channels) == 0 {
		channels = []string{ChannelInApp, ChannelEmail, ChannelTelegram}
	}

	activeChannels := make([]string, 0, len(channels))
	for _, ch := range channels {
		ch = strings.ToLower(strings.TrimSpace(ch))
		if ch != ChannelInApp && ch != ChannelEmail && ch != ChannelTelegram {
			continue
		}
		if ch == ChannelTelegram {
			tgEnabled, err := s.isTelegramEnabledForOrg(ctx, orgID, in.EventType)
			if err != nil {
				return err
			}
			if !tgEnabled {
				continue
			}
			linked, err := s.store.HasTelegramLink(ctx, orgID, in.RecipientUserID)
			if err != nil {
				return err
			}
			if !linked {
				continue
			}
		}
		if isSec {
			activeChannels = append(activeChannels, ch)
			continue
		}
		enabled, err := s.store.IsChannelEnabled(ctx, orgID, in.RecipientUserID, in.EventType, ch)
		if err != nil {
			return err
		}
		if enabled {
			activeChannels = append(activeChannels, ch)
		}
	}
	if len(activeChannels) == 0 {
		return nil
	}
	return s.store.Enqueue(ctx, orgID, in, activeChannels, isSec, s.nowFn())
}

// SendDailyDigests enqueues 08:00 Africa/Addis_Ababa (or configured org digest_hour_eat) digests without confidential totals.
func (s *Service) SendDailyDigests(ctx context.Context) (int, error) {
	localNow := s.nowFn().In(s.loc)
	orgIDs, err := s.store.ListOrgsForDigestHour(ctx, localNow.Hour())
	if err != nil {
		return 0, err
	}
	todayStr := localNow.Format("2006-01-02")
	sent := 0
	for _, orgID := range orgIDs {
		targets, err := s.store.ListDailyDigestTargets(ctx, orgID, todayStr)
		if err != nil {
			return sent, err
		}
		for _, t := range targets {
			body := fmt.Sprintf("Hello %s, you currently have %d open task(s) and %d overdue task(s).", t.FullName, t.OpenCount, t.OverdueCount)
			err := s.Notify(ctx, orgID, DispatchInput{
				RecipientUserID: t.UserID,
				EventType:       EventDailyDigest,
				Channels:        []string{ChannelEmail, ChannelTelegram},
				Title:           "WMP Daily Work Digest",
				Body:            body,
				EntityType:      "digest",
				EntityID:        todayStr,
				DedupeKey:       "DIGEST:" + todayStr,
			})
			if err != nil {
				return sent, err
			}
			sent++
		}
	}
	return sent, nil
}

// --- Pure Business Helpers ---

// ComputeBackoff returns bounded exponential retry delays for transient channel delivery errors.
func ComputeBackoff(attempts int) time.Duration {
	if attempts <= 0 {
		return 30 * time.Second
	}
	sec := 30 * (1 << (attempts - 1))
	if sec > 3600 {
		sec = 3600
	}
	return time.Duration(sec) * time.Second
}

// IsInQuietHours returns true when now falls inside [quietStart, quietEnd) in loc, plus the next resume instant.
func IsInQuietHours(now time.Time, loc *time.Location, quietStart, quietEnd *string) (bool, time.Time) {
	if quietStart == nil || quietEnd == nil || *quietStart == "" || *quietEnd == "" {
		return false, time.Time{}
	}
	if loc == nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	st, err1 := time.Parse("15:04", *quietStart)
	et, err2 := time.Parse("15:04", *quietEnd)
	if err1 != nil || err2 != nil {
		return false, time.Time{}
	}

	localNow := now.In(loc)
	curMins := localNow.Hour()*60 + localNow.Minute()
	startMins := st.Hour()*60 + st.Minute()
	endMins := et.Hour()*60 + et.Minute()

	if startMins == endMins {
		return false, time.Time{}
	}

	dayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	if startMins < endMins {
		if curMins >= startMins && curMins < endMins {
			return true, dayStart.Add(time.Duration(endMins) * time.Minute).UTC()
		}
		return false, time.Time{}
	}

	// Overnight window (e.g. 22:00 -> 07:00)
	if curMins >= startMins {
		return true, dayStart.AddDate(0, 0, 1).Add(time.Duration(endMins) * time.Minute).UTC()
	}
	if curMins < endMins {
		return true, dayStart.Add(time.Duration(endMins) * time.Minute).UTC()
	}
	return false, time.Time{}
}
