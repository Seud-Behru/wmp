package notifications

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	"wmp/internal/mailer"
)

// ChannelSender abstracts outbound channel adapters (email, telegram in Phase 2, etc.).
type ChannelSender interface {
	SendMessage(ctx context.Context, msg OutboxMessage) error
}

type emailSender struct {
	mailer mailer.Mailer
}

func (e emailSender) SendMessage(ctx context.Context, msg OutboxMessage) error {
	if e.mailer == nil || msg.RecipientEmail == "" {
		return nil
	}
	return e.mailer.Send(ctx, mailer.Message{
		To:       msg.RecipientEmail,
		Subject:  msg.Subject,
		TextBody: msg.Body,
	})
}

type TelegramMessenger interface {
	SendText(ctx context.Context, chatID int64, text string) error
}

type DynamicTelegramMessenger interface {
	SendTextWithToken(ctx context.Context, token string, chatID int64, text string) error
}

type telegramSender struct {
	messenger        TelegramMessenger
	dynamicMessenger DynamicTelegramMessenger
	provider         TelegramSettingsProvider
}

func (s telegramSender) SendMessage(ctx context.Context, msg OutboxMessage) error {
	if msg.TelegramChatID == nil {
		return fmt.Errorf("Telegram recipient has no linked private chat")
	}
	text := msg.Subject
	if msg.Body != "" {
		text += "\n\n" + msg.Body
	}
	if utf8.RuneCountInString(text) > 4096 {
		runes := []rune(text)
		text = string(runes[:4093]) + "..."
	}
	if s.provider != nil && s.dynamicMessenger != nil {
		settings, err := s.provider.GetOrgTelegramSettings(ctx, msg.OrgID)
		if err != nil {
			return err
		}
		if !settings.AllowsEvent(msg.EventType) {
			return fmt.Errorf("telegram integration disabled for this organization or event")
		}
		return s.dynamicMessenger.SendTextWithToken(ctx, settings.BotToken, *msg.TelegramChatID, text)
	}
	if s.messenger == nil {
		return fmt.Errorf("telegram sender is not configured")
	}
	return s.messenger.SendText(ctx, *msg.TelegramChatID, text)
}

// Worker drains the transactional outbox with PostgreSQL row locks, quiet hours, retries, and graceful shutdown.
type Worker struct {
	workerID     string
	store        Store
	svc          *Service
	senders      map[string]ChannelSender
	logger       *slog.Logger
	pollInterval time.Duration
	batchSize    int
	stopOnce     sync.Once
}

func NewWorker(workerID string, store Store, svc *Service, mail mailer.Mailer, logger *slog.Logger) *Worker {
	if workerID == "" {
		workerID = fmt.Sprintf("wmp-worker-%d", time.Now().UnixNano())
	}
	return &Worker{
		workerID: workerID,
		store:    store,
		svc:      svc,
		senders: map[string]ChannelSender{
			ChannelEmail:    emailSender{mailer: mail},
			ChannelTelegram: telegramSender{},
		},
		logger:       logger,
		pollInterval: 3 * time.Second,
		batchSize:    25,
	}
}

func (w *Worker) SetTelegramMessenger(messenger TelegramMessenger) {
	cur, _ := w.senders[ChannelTelegram].(telegramSender)
	cur.messenger = messenger
	w.senders[ChannelTelegram] = cur
}

func (w *Worker) SetDynamicTelegram(messenger DynamicTelegramMessenger, provider TelegramSettingsProvider) {
	cur, _ := w.senders[ChannelTelegram].(telegramSender)
	cur.dynamicMessenger = messenger
	cur.provider = provider
	w.senders[ChannelTelegram] = cur
}

func (w *Worker) Start(ctx context.Context) {
	go func() {
		pollTicker := time.NewTicker(w.pollInterval)
		digestTicker := time.NewTicker(30 * time.Minute)
		defer pollTicker.Stop()
		defer digestTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-pollTicker.C:
				runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				_, err := w.ProcessOnce(runCtx)
				cancel()
				if err != nil && w.logger != nil && ctx.Err() == nil {
					w.logger.Warn("outbox_worker_poll_error", "worker_id", w.workerID, "error", err)
				}
			case <-digestTicker.C:
				w.runDigestWithLock(ctx)
			}
		}
	}()
}

// ProcessOnce claims one batch of due outbox messages safely and dispatches them.
func (w *Worker) ProcessOnce(ctx context.Context) (int, error) {
	now := w.svc.nowFn()
	msgs, err := w.store.ClaimBatch(ctx, w.workerID, w.batchSize, now)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, msg := range msgs {
		if !msg.IsSecurity {
			loc := w.svc.loc
			if msg.OrgTimezone != "" {
				if l, err := time.LoadLocation(msg.OrgTimezone); err == nil {
					loc = l
				}
			}
			if quiet, resumeAt := IsInQuietHours(now, loc, msg.QuietStart, msg.QuietEnd); quiet {
				_ = w.store.MarkDeferred(ctx, msg.ID, resumeAt, now)
				continue
			}
		}

		sender, ok := w.senders[msg.Channel]
		if !ok {
			_ = w.store.MarkSent(ctx, msg.ID, now)
			processed++
			continue
		}

		if err := sender.SendMessage(ctx, msg); err != nil {
			attempts := msg.Attempts + 1
			dead := attempts >= msg.MaxAttempts
			nextAt := now.Add(ComputeBackoff(attempts))
			_ = w.store.MarkFailed(ctx, msg.ID, attempts, nextAt, err.Error(), dead, now)
			if w.logger != nil {
				w.logger.Warn("outbox_delivery_failed", "outbox_id", msg.ID, "channel", msg.Channel, "attempts", attempts, "dead", dead)
			}
			continue
		}

		if err := w.store.MarkSent(ctx, msg.ID, now); err == nil {
			processed++
		}
	}
	return processed, nil
}

func (w *Worker) runDigestWithLock(ctx context.Context) {
	lockCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	locked, err := w.store.TryAdvisoryLock(lockCtx, "wmp_daily_digest_lock")
	if err != nil || !locked {
		return
	}
	defer func() { _ = w.store.ReleaseAdvisoryLock(context.Background(), "wmp_daily_digest_lock") }()
	if _, err := w.svc.SendDailyDigests(lockCtx); err != nil && w.logger != nil {
		w.logger.Warn("daily_digest_run_failed", "error", err)
	}
}
