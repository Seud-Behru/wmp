package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/audit"
	"wmp/internal/config"
	"wmp/internal/mailer"
	"wmp/internal/notifications"
	"wmp/internal/penalties"
	"wmp/internal/rbac"
	"wmp/internal/telegram"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("worker_config_load_failed", "error", err)
		os.Exit(1)
	}
	logger = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.SlogLevel()}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("worker_db_pool_failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if err := pool.Ping(pingCtx); err != nil {
		cancel()
		logger.Error("worker_db_ping_failed", "error", err)
		os.Exit(1)
	}
	cancel()

	transport := mailer.New(cfg)
	asyncMailer := mailer.NewAsyncMailer(transport, logger, 128)
	defer asyncMailer.Close()

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)

	notifStore := notifications.NewPostgresStore(pool)
	notifSvc := notifications.NewService(notifStore, aud)
	telegramClient := telegram.NewClient(cfg.TelegramBotToken, nil)
	telegramSvc := telegram.NewConfiguredService(telegram.NewPostgresStore(pool), cfg, telegramClient, aud)
	tgProvider := telegramSettingsAdapter{svc: telegramSvc}
	notifSvc.SetTelegramSettingsProvider(tgProvider)
	bridge := notifications.NewEventBridge(notifSvc)

	penSvc := penalties.NewService(penalties.NewPostgresStore(pool), rbacSvc, aud)
	penSvc.SetNotificationHook(bridge)
	penalties.StartNightlyScheduler(ctx, penSvc, logger)

	hostname, _ := os.Hostname()
	worker := notifications.NewWorker("worker-"+hostname, notifStore, notifSvc, asyncMailer, logger)
	worker.SetDynamicTelegram(telegramClient, tgProvider)
	worker.Start(ctx)

	logger.Info("wmp_worker_started", "env", cfg.Env)
	<-ctx.Done()
	logger.Info("wmp_worker_stopping")
}

type telegramSettingsAdapter struct {
	svc *telegram.Service
}

func (a telegramSettingsAdapter) GetOrgTelegramSettings(ctx context.Context, orgID string) (notifications.TelegramOrgSettings, error) {
	rt, err := a.svc.ResolveRuntime(ctx, orgID)
	if err != nil {
		return notifications.TelegramOrgSettings{}, err
	}
	return notifications.TelegramOrgSettings{
		Enabled:              rt.Enabled,
		BotToken:             rt.BotToken,
		NotifyTaskAssigned:   rt.NotifyTaskAssigned,
		NotifyTaskOverdue:    rt.NotifyTaskOverdue,
		NotifyWorkLogReview:  rt.NotifyWorkLogReview,
		NotifyPenaltyApplied: rt.NotifyPenaltyApplied,
	}, nil
}
