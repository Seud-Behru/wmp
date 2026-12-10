package config

import (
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
