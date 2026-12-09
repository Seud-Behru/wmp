package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/audit"
	"wmp/internal/config"
	"wmp/internal/mailer"
	"wmp/internal/notifications"
	"wmp/internal/penalties"
	"wmp/internal/rbac"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("worker_config_load_failed", "error", err)
		os.Exit(1)
	}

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

	smtpMailer := &mailer.SMTPMailer{
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		User:     cfg.SMTPUser,
		Password: cfg.SMTPPassword,
		From:     cfg.SMTPFrom,
		UseTLS:   cfg.SMTPUseTLS,
	}

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)

	notifStore := notifications.NewPostgresStore(pool)
	notifSvc := notifications.NewService(notifStore, aud)
	bridge := notifications.NewEventBridge(notifSvc)

	penSvc := penalties.NewService(penalties.NewPostgresStore(pool), rbacSvc, aud)
	penSvc.SetNotificationHook(bridge)
	penalties.StartNightlyScheduler(ctx, penSvc, logger)

	hostname, _ := os.Hostname()
	worker := notifications.NewWorker("worker-"+hostname, notifStore, notifSvc, smtpMailer, logger)
	worker.Start(ctx)

	logger.Info("wmp_worker_started", "env", cfg.Env)
	<-ctx.Done()
	logger.Info("wmp_worker_stopping")
}
