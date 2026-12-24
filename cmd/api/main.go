package main

import (
	"context"
	_ "embed"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/ai"
	"wmp/internal/audit"
	"wmp/internal/auth"
	"wmp/internal/collaboration"
	"wmp/internal/config"
	"wmp/internal/dashboards"
	"wmp/internal/evaluations"
	"wmp/internal/imports"
	"wmp/internal/invitations"
	"wmp/internal/mailer"
	"wmp/internal/notifications"
	"wmp/internal/org"
	"wmp/internal/penalties"
	"wmp/internal/projects"
	"wmp/internal/rbac"
	"wmp/internal/tasks"
	"wmp/internal/telegram"
	"wmp/internal/worklogs"
)

// @title                       Work Management Platform (WMP) API
// @version                     0.1.0
// @description                 Backend REST API for WMP (SRS-WMP-001): Registration, Email OTP Verification, Login, Refresh Rotation, and Profile.
// @BasePath                    /api/v1
// @securityDefinitions.apikey  BearerAuth
// @in                          header
// @name                        Authorization
// @description                 Provide "Bearer <access_token>" (or use httpOnly cookies set on sign-in).

//go:embed docs/swagger.yaml
var generatedSwaggerYAML []byte

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("config_load_failed", "error", err)
		os.Exit(1)
	}
	logger = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.SlogLevel()}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		logger.Error("db_config_invalid", "error", err)
		os.Exit(1)
	}
	poolCfg.MaxConns = 25
	poolCfg.MinConns = 2
	poolCfg.MaxConnLifetime = 30 * time.Minute
	poolCfg.MaxConnIdleTime = 5 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		logger.Error("db_pool_init_failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	transport := mailer.New(cfg)
	asyncMailer := mailer.NewAsyncMailer(transport, logger, 128)
	defer asyncMailer.Close()

	aud := &audit.Store{DB: pool, Logger: logger}
	authStore := auth.NewPostgresStore(pool)
	authSvc := auth.NewService(authStore, asyncMailer, aud, cfg)
	if err := authSvc.EnsureInitialAdmin(ctx); err != nil {
		logger.Error("initial_admin_bootstrap_failed", "error", err)
		os.Exit(1)
	}
	authHandler := auth.NewHandler(authSvc, cfg, logger)

	rbacStore := rbac.NewPostgresStore(pool)
	rbacSvc := rbac.NewService(rbacStore, aud)
	rbacHandler := rbac.NewHandler(rbacSvc, logger)

	orgStore := org.NewPostgresStore(pool)
	orgSvc := org.NewService(orgStore, rbacSvc, aud)
	orgHandler := org.NewHandler(orgSvc, logger)

	projStore := projects.NewPostgresStore(pool)
	projSvc := projects.NewService(projStore, rbacSvc, aud)
	projHandler := projects.NewHandler(projSvc, logger)

	taskStore := tasks.NewPostgresStore(pool)
	taskSvc := tasks.NewService(taskStore, rbacSvc, aud)
	orgSvc.SetLateJoinerHook(taskSvc)
	taskHandler := tasks.NewHandler(taskSvc, logger)

	penStore := penalties.NewPostgresStore(pool)
	penSvc := penalties.NewService(penStore, rbacSvc, aud)
	taskSvc.SetPenaltySyncHook(penSvc)
	penalties.StartNightlyScheduler(ctx, penSvc, logger)
	penHandler := penalties.NewHandler(penSvc, logger)

	evalSvc := evaluations.NewService(evaluations.NewPostgresStore(pool), rbacSvc, aud)
	evalHandler := evaluations.NewHandler(evalSvc, logger)

	wlStore := worklogs.NewPostgresStore(pool)
	wlSvc := worklogs.NewService(wlStore, rbacSvc, aud)
	wlHandler := worklogs.NewHandler(wlSvc, logger)

	auditQueryStore := audit.NewQueryStore(pool)
	auditHandler := audit.NewHandler(
		auditQueryStore,
		func(c context.Context) (string, string, bool) {
			p, ok := auth.PrincipalFromContext(c)
			if !ok {
				return "", "", false
			}
			return p.UserID, p.OrgID, true
		},
		auditRBACAdapter{svc: rbacSvc},
		logger,
	)

	collabStore := collaboration.NewPostgresStore(pool)
	collabSvc := collaboration.NewService(collabStore, rbacSvc, aud)
	collabHandler := collaboration.NewHandler(collabSvc, logger)

	dashStore := dashboards.NewPostgresStore(pool, wlSvc)
	dashSvc := dashboards.NewService(dashStore, rbacSvc)
	dashHandler := dashboards.NewHandler(dashSvc, logger)

	notifStore := notifications.NewPostgresStore(pool)
	notifSvc := notifications.NewService(notifStore, aud)
	telegramClient := telegram.NewClient(cfg.TelegramBotToken, nil)
	telegramSvc := telegram.NewConfiguredService(telegram.NewPostgresStore(pool), cfg, telegramClient, aud)
	telegramSvc.SetLogger(logger)
	go func() {
		regCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		telegramSvc.EnsureWebhooksRegistered(regCtx)
	}()
	telegramHandler := telegram.NewHandler(telegramSvc, telegramClient, "", logger)
	tgProvider := telegramSettingsAdapter{svc: telegramSvc}
	notifSvc.SetTelegramSettingsProvider(tgProvider)
	notifBridge := notifications.NewEventBridge(notifSvc)
	taskSvc.SetNotifyHook(notifBridge)
	collabSvc.SetNotifyHook(notifBridge)
	penSvc.SetNotificationHook(notifBridge)
	wlSvc.SetNotifyHook(notifBridge)
	if cfg.WorkerMode == "embedded" || cfg.WorkerMode == "" {
		notifWorker := notifications.NewWorker("api-embedded", notifStore, notifSvc, asyncMailer, logger)
		notifWorker.SetDynamicTelegram(telegramClient, tgProvider)
		notifWorker.Start(ctx)
	}
	notifHandler := notifications.NewHandler(notifSvc, logger)

	impStore := imports.NewPostgresStore(pool)
	impSvc := imports.NewService(impStore, aud)
	impHandler := imports.NewHandler(impSvc, logger)

	invStore := invitations.NewPostgresStore(pool)
	invSvc := invitations.NewService(invStore, authSvc, asyncMailer, aud, cfg, logger)
	invHandler := invitations.NewHandler(invSvc, authHandler, logger)

	aiStore := &ai.Store{DB: pool}
	var aiProvider ai.Provider
	if cfg.AIEnabled {
		aiProvider = ai.NewOpenAICompatProvider(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, logger)
	}
	aiExec := ai.NewToolExecutor(rbacSvc, aiStore, taskSvc, projSvc, wlSvc, dashSvc)
	aiSvc := ai.NewService(aiProvider, aiStore, aiExec, aud, cfg.AIEnabled, cfg.AIModel, logger)
	aiSvc.Tasks = taskSvc
	aiSvc.Comments = collabSvc
	aiSvc.WorkLogs = wlSvc
	aiHandler := ai.NewHandler(aiSvc, logger)

	handler := newRouter(RouterDeps{
		Config:               cfg,
		Logger:               logger,
		Pool:                 pool,
		AuthHandler:          authHandler,
		RBACService:          rbacSvc,
		RBACHandler:          rbacHandler,
		OrgHandler:           orgHandler,
		ProjectsHandler:      projHandler,
		TasksHandler:         taskHandler,
		PenaltiesHandler:     penHandler,
		EvaluationsHandler:   evalHandler,
		WorkLogsHandler:      wlHandler,
		AuditHandler:         auditHandler,
		CollaborationHandler: collabHandler,
		DashboardsHandler:    dashHandler,
		NotificationsHandler: notifHandler,
		TelegramHandler:      telegramHandler,
		ImportsHandler:       impHandler,
		InvitationsHandler:   invHandler,
		AIHandler:            aiHandler,
	})

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      35 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		logger.Info("http_server_listening", "addr", cfg.Addr, "env", cfg.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http_server_error", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logger.Info("http_server_shutting_down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("http_server_shutdown_error", "error", err)
	}
}

type auditRBACAdapter struct {
	svc *rbac.Service
}

func (a auditRBACAdapter) CanReadAudit(ctx context.Context, orgID, userID string) (bool, bool, error) {
	canOrg, err := a.svc.Can(ctx, userID, "read", "audit_log", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
	if err != nil || canOrg {
		return canOrg, canOrg, err
	}
	canDept, err := a.svc.Can(ctx, userID, "read", "audit_log", rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment})
	return false, canDept, err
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
