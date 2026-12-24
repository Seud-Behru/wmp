package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadFromEnvFailsFast(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("JWT_SECRET", "")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("expected error for missing DATABASE_URL, got %v", err)
	}

	t.Setenv("DATABASE_URL", "postgres://wmp:simba-tech@127.0.0.1:5433/wmp")
	t.Setenv("JWT_SECRET", "")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "JWT_SECRET") {
		t.Fatalf("expected error for missing JWT_SECRET, got %v", err)
	}

	t.Setenv("JWT_SECRET", "too-short")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "32 characters") {
		t.Fatalf("expected error for short JWT_SECRET, got %v", err)
	}

	t.Setenv("JWT_SECRET", "this-is-a-secure-secret-at-least-32-chars")
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_PORT", "")
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}
	if cfg.SMTPHost != "127.0.0.1" || cfg.SMTPPort != 1025 {
		t.Fatalf("expected Mailpit defaults, got %s:%d", cfg.SMTPHost, cfg.SMTPPort)
	}
}

func TestLoadFromEnvBrevoRequiresAPIKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://wmp:simba-tech@127.0.0.1:5433/wmp")
	t.Setenv("JWT_SECRET", "this-is-a-secure-secret-at-least-32-chars")
	t.Setenv("MAIL_PROVIDER", "brevo")
	t.Setenv("MAIL_API_KEY", "")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "MAIL_API_KEY") {
		t.Fatalf("expected MAIL_API_KEY required error, got %v", err)
	}

	t.Setenv("MAIL_API_KEY", "xkeysib-test")
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("expected valid brevo config: %v", err)
	}
	if cfg.MailProvider != "brevo" || cfg.MailAPIKey != "xkeysib-test" {
		t.Fatalf("unexpected mail config: %+v", cfg.MailProvider)
	}
}

func TestLoadFromEnvAppsScriptRequiresFullWebAppURLAndToken(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://wmp:simba-tech@127.0.0.1:5433/wmp")
	t.Setenv("JWT_SECRET", "this-is-a-secure-secret-at-least-32-chars")
	t.Setenv("MAIL_PROVIDER", "appsscript")
	t.Setenv("MAIL_API_KEY", "shared-relay-token")

	for _, invalidURL := range []string{
		"/exec",
		"http://script.google.com/macros/s/test/exec",
		"https://example.com/macros/s/test/exec",
	} {
		t.Setenv("APPS_SCRIPT_URL", invalidURL)
		if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "full Google Apps Script") {
			t.Fatalf("expected invalid Apps Script URL error for %q, got %v", invalidURL, err)
		}
	}

	t.Setenv("MAIL_API_KEY", "")
	t.Setenv("APPS_SCRIPT_URL", "https://script.google.com/macros/s/test-deployment/exec")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "MAIL_API_KEY") {
		t.Fatalf("expected shared token error, got %v", err)
	}

	t.Setenv("MAIL_API_KEY", "shared-relay-token")
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("expected valid Apps Script config, got %v", err)
	}
	if cfg.MailProvider != "appsscript" || cfg.AppsScriptURL != "https://script.google.com/macros/s/test-deployment/exec" {
		t.Fatalf("unexpected Apps Script config: provider=%q url=%q", cfg.MailProvider, cfg.AppsScriptURL)
	}
}

func TestLoadFromEnvTelegramConfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://wmp:simba-tech@127.0.0.1:5433/wmp")
	t.Setenv("JWT_SECRET", "this-is-a-secure-secret-at-least-32-chars")
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	t.Setenv("TELEGRAM_BOT_USERNAME", "")
	t.Setenv("TELEGRAM_WEBHOOK_SECRET", "")
	if _, err := LoadFromEnv(); err != nil {
		t.Fatalf("Telegram should be optional: %v", err)
	}

	t.Setenv("TELEGRAM_BOT_TOKEN", "123456:bot-token")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Fatalf("expected incomplete Telegram config to fail, got %v", err)
	}

	t.Setenv("TELEGRAM_BOT_USERNAME", "@wmp_notification_bot")
	t.Setenv("TELEGRAM_WEBHOOK_SECRET", "secret-with-at-least-32-characters")
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("expected valid Telegram config: %v", err)
	}
	if cfg.TelegramBotUsername != "wmp_notification_bot" {
		t.Fatalf("unexpected Telegram bot username %q", cfg.TelegramBotUsername)
	}

	t.Setenv("TELEGRAM_WEBHOOK_SECRET", "not/valid")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "TELEGRAM_WEBHOOK_SECRET") {
		t.Fatalf("expected invalid webhook secret to fail, got %v", err)
	}
}

func TestLoadFromEnvProductionAndSecretsFile(t *testing.T) {
	dir := t.TempDir()
	jwtPath := filepath.Join(dir, "jwt_secret")
	if err := os.WriteFile(jwtPath, []byte("secret-from-mounted-docker-file-at-least-32-chars\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DATABASE_URL", "postgres://wmp:secret@db:5432/wmp?sslmode=disable")
	t.Setenv("JWT_SECRET", "")
	t.Setenv("JWT_SECRET_FILE", jwtPath)
	t.Setenv("APP_ENV", "production")
	t.Setenv("CORS_ORIGINS", "*")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "CORS_ORIGINS") {
		t.Fatalf("expected production wildcard CORS rejection, got %v", err)
	}

	t.Setenv("CORS_ORIGINS", "https://wmp.example.com")
	t.Setenv("LOG_LEVEL", "warn")
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("expected valid production config: %v", err)
	}
	if cfg.SwaggerEnabled {
		t.Fatalf("expected SwaggerEnabled=false by default in production")
	}
	if !cfg.CookieSecure {
		t.Fatalf("expected CookieSecure=true by default in production")
	}
	if cfg.SlogLevel() != slog.LevelWarn {
		t.Fatalf("expected LevelWarn, got %v", cfg.SlogLevel())
	}
	if !strings.HasPrefix(cfg.JWTSecret, "secret-from-mounted-docker-file") {
		t.Fatalf("expected JWT_SECRET loaded from file")
	}
}

func TestLoadFromEnvAIFailFastOnlyWhenEnabled(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://wmp:simba-tech@127.0.0.1:5433/wmp")
	t.Setenv("JWT_SECRET", "this-is-a-secure-secret-at-least-32-chars")
	t.Setenv("AI_ENABLED", "false")
	t.Setenv("AI_BASE_URL", "")
	t.Setenv("AI_API_KEY", "")
	t.Setenv("AI_MODEL", "")
	if _, err := LoadFromEnv(); err != nil {
		t.Fatalf("expected AI_ENABLED=false not to fail fast, got %v", err)
	}

	t.Setenv("AI_ENABLED", "true")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "AI_BASE_URL") {
		t.Fatalf("expected AI_BASE_URL error when AI_ENABLED=true, got %v", err)
	}

	t.Setenv("AI_BASE_URL", "https://api.example.com/v1")
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "AI_API_KEY") {
		t.Fatalf("expected AI_API_KEY error when AI_ENABLED=true, got %v", err)
	}

	dir := t.TempDir()
	keyPath := filepath.Join(dir, "ai_key")
	if err := os.WriteFile(keyPath, []byte("sk-from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AI_API_KEY_FILE", keyPath)
	if _, err := LoadFromEnv(); err == nil || !strings.Contains(err.Error(), "AI_MODEL") {
		t.Fatalf("expected AI_MODEL error when AI_ENABLED=true, got %v", err)
	}

	t.Setenv("AI_MODEL", "gpt-4o-mini")
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("expected valid AI config, got %v", err)
	}
	if !cfg.AIEnabled || cfg.AIAPIKey != "sk-from-file" || cfg.AIModel != "gpt-4o-mini" {
		t.Fatalf("unexpected AI config: %+v", cfg)
	}
}
