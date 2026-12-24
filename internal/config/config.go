package config

import (
	"bufio"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Config holds validated runtime configuration loaded from environment variables.
type Config struct {
	Env                      string
	Addr                     string
	AppBaseURL               string
	DatabaseURL              string
	JWTSecret                string
	AccessTokenTTL           time.Duration
	RefreshTokenTTL          time.Duration
	CookieSecure             bool
	CORSOrigins              []string
	SMTPHost                 string
	SMTPPort                 int
	SMTPUser                 string
	SMTPPassword             string
	SMTPFrom                 string
	SMTPUseTLS               bool
	MailProvider             string
	MailAPIKey               string
	MailFromName             string
	DefaultOrgName           string
	DefaultTimezone          string
	FrontendURL              string
	InviteMinTTL             time.Duration
	InviteMaxTTL             time.Duration
	WorkerMode               string
	SwaggerEnabled           bool
	LogLevel                 string
	AppsScriptURL            string
	TelegramBotToken         string
	TelegramBotUsername      string
	TelegramWebhookSecret    string
	IntegrationEncryptionKey string
	AdminEmail               string
	AdminInitialPassword     string
	AdminName                string
	AIEnabled                bool
	AIBaseURL                string
	AIAPIKey                 string
	AIModel                  string
}

// Load reads an optional .env file (without overriding existing env vars) and fails fast if required secrets are missing.
func Load() (*Config, error) {
	_ = loadDotEnv(".env")
	return LoadFromEnv()
}

// LoadFromEnv validates required environment variables directly (useful for isolated unit tests).
func LoadFromEnv() (*Config, error) {
	dbURL, err := readEnvOrFile("DATABASE_URL")
	if err != nil {
		return nil, err
	}
	if dbURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}

	jwtSecret, err := readEnvOrFile("JWT_SECRET")
	if err != nil {
		return nil, err
	}
	if jwtSecret == "" {
		return nil, fmt.Errorf("JWT_SECRET is required")
	}
	if len(jwtSecret) < 32 {
		return nil, fmt.Errorf("JWT_SECRET must be at least 32 characters")
	}

	env := getEnv("APP_ENV", "development")
	isProd := strings.EqualFold(env, "production")

	mailProvider := strings.ToLower(strings.TrimSpace(getEnv("MAIL_PROVIDER", "smtp")))
	mailAPIKey, err := readEnvOrFile("MAIL_API_KEY")
	if err != nil {
		return nil, err
	}
	appsScriptURL := strings.TrimSpace(os.Getenv("APPS_SCRIPT_URL"))
	telegramBotToken, err := readEnvOrFile("TELEGRAM_BOT_TOKEN")
	if err != nil {
		return nil, err
	}
	telegramBotUsername := strings.TrimPrefix(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_USERNAME")), "@")
	telegramWebhookSecret, err := readEnvOrFile("TELEGRAM_WEBHOOK_SECRET")
	if err != nil {
		return nil, err
	}

	if mailProvider == "brevo" && mailAPIKey == "" {
		return nil, fmt.Errorf("MAIL_API_KEY is required when MAIL_PROVIDER=brevo")
	}
	if mailProvider == "appsscript" {
		if err := validateAppsScriptURL(appsScriptURL); err != nil {
			return nil, err
		}
		if mailAPIKey == "" {
			return nil, fmt.Errorf("MAIL_API_KEY is required when MAIL_PROVIDER=appsscript")
		}
	}
	if mailProvider != "smtp" && mailProvider != "brevo" && mailProvider != "appsscript" {
		return nil, fmt.Errorf("MAIL_PROVIDER must be smtp, brevo, or appsscript")
	}
	if telegramBotToken != "" || telegramBotUsername != "" || telegramWebhookSecret != "" {
		if telegramBotToken == "" || telegramBotUsername == "" || telegramWebhookSecret == "" {
			return nil, fmt.Errorf("TELEGRAM_BOT_TOKEN, TELEGRAM_BOT_USERNAME, and TELEGRAM_WEBHOOK_SECRET must be set together")
		}
		if len(telegramBotUsername) < 5 || len(telegramBotUsername) > 32 || !validTelegramBotUsername(telegramBotUsername) {
			return nil, fmt.Errorf("TELEGRAM_BOT_USERNAME must be a valid Telegram bot username")
		}
		if len(telegramWebhookSecret) < 32 || len(telegramWebhookSecret) > 256 || !validTelegramSecret(telegramWebhookSecret) {
			return nil, fmt.Errorf("TELEGRAM_WEBHOOK_SECRET must contain 32-256 letters, digits, underscores, or hyphens")
		}
	}

	smtpPassword, err := readEnvOrFile("SMTP_PASSWORD")
	if err != nil {
		return nil, err
	}
	adminInitialPassword, err := readEnvOrFile("ADMIN_INITIAL_PASSWORD")
	if err != nil {
		return nil, err
	}
	integrationEncKey, err := readEnvOrFile("INTEGRATION_ENCRYPTION_KEY")
	if err != nil {
		return nil, err
	}

	aiEnabled := getEnvBool("AI_ENABLED", false)
	aiBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("AI_BASE_URL")), "/")
	aiAPIKey, err := readEnvOrFile("AI_API_KEY")
	if err != nil {
		return nil, err
	}
	aiModel := strings.TrimSpace(os.Getenv("AI_MODEL"))
	if aiEnabled {
		if err := validateAIBaseURL(aiBaseURL); err != nil {
			return nil, err
		}
		if aiAPIKey == "" {
			return nil, fmt.Errorf("AI_API_KEY is required when AI_ENABLED=true")
		}
		if aiModel == "" {
			return nil, fmt.Errorf("AI_MODEL is required when AI_ENABLED=true")
		}
	}

	appBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("APP_BASE_URL")), "/")
	if appBaseURL == "" {
		appBaseURL = strings.TrimRight(strings.TrimSpace(os.Getenv("RENDER_EXTERNAL_URL")), "/")
	}
	if appBaseURL == "" {
		appBaseURL = "http://localhost:8080"
	}
	corsRaw := strings.TrimSpace(os.Getenv("CORS_ORIGINS"))
	var corsOrigins []string
	if corsRaw != "" {
		corsOrigins = splitCSV(corsRaw)
	} else if !isProd {
		corsOrigins = []string{"http://localhost:3000", "http://localhost:5173"}
	} else if appBaseURL != "" && !strings.Contains(appBaseURL, "localhost") && !strings.Contains(appBaseURL, "127.0.0.1") {
		corsOrigins = []string{appBaseURL}
	}
	if isProd {
		if len(corsOrigins) == 0 {
			return nil, fmt.Errorf("CORS_ORIGINS must be set to explicit origin(s) in production")
		}
		if slices.Contains(corsOrigins, "*") {
			return nil, fmt.Errorf("CORS_ORIGINS must not contain '*' in production")
		}
	}

	frontendURL := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
	if frontendURL == "" {
		if len(corsOrigins) > 0 && corsOrigins[0] != "*" {
			frontendURL = strings.TrimRight(corsOrigins[0], "/")
		} else {
			frontendURL = "http://localhost:5173"
		}
	}

	return &Config{
		Env:                      env,
		Addr:                     resolveListenAddr(),
		AppBaseURL:               appBaseURL,
		DatabaseURL:              dbURL,
		JWTSecret:                jwtSecret,
		AccessTokenTTL:           getEnvDuration("ACCESS_TOKEN_TTL", 15*time.Minute),
		RefreshTokenTTL:          getEnvDuration("REFRESH_TOKEN_TTL", 7*24*time.Hour),
		CookieSecure:             getEnvBool("COOKIE_SECURE", isProd),
		CORSOrigins:              corsOrigins,
		SMTPHost:                 getEnv("SMTP_HOST", "127.0.0.1"),
		SMTPPort:                 getEnvInt("SMTP_PORT", 1025),
		SMTPUser:                 os.Getenv("SMTP_USER"),
		SMTPPassword:             smtpPassword,
		SMTPFrom:                 getEnv("SMTP_FROM", "no-reply@wmp.local"),
		SMTPUseTLS:               getEnvBool("SMTP_TLS", false),
		MailProvider:             mailProvider,
		MailAPIKey:               mailAPIKey,
		MailFromName:             getEnv("MAIL_FROM_NAME", "WMP"),
		AppsScriptURL:            appsScriptURL,
		TelegramBotToken:         telegramBotToken,
		TelegramBotUsername:      telegramBotUsername,
		TelegramWebhookSecret:    telegramWebhookSecret,
		IntegrationEncryptionKey: integrationEncKey,
		DefaultOrgName:           getEnv("DEFAULT_ORG_NAME", "Simbatech Trading PLC"),
		DefaultTimezone:          getEnv("DEFAULT_TIMEZONE", "Africa/Addis_Ababa"),
		FrontendURL:              frontendURL,
		InviteMinTTL:             getEnvDuration("INVITE_MIN_TTL", time.Hour),
		InviteMaxTTL:             getEnvDuration("INVITE_MAX_TTL", 90*24*time.Hour),
		WorkerMode:               strings.ToLower(strings.TrimSpace(getEnv("WORKER_MODE", "embedded"))),
		SwaggerEnabled:           getEnvBool("SWAGGER_ENABLED", !isProd),
		LogLevel:                 strings.ToLower(strings.TrimSpace(getEnv("LOG_LEVEL", "info"))),
		AdminEmail:               strings.TrimSpace(os.Getenv("ADMIN_EMAIL")),
		AdminInitialPassword:     adminInitialPassword,
		AdminName:                strings.TrimSpace(os.Getenv("ADMIN_NAME")),
		AIEnabled:                aiEnabled,
		AIBaseURL:                aiBaseURL,
		AIAPIKey:                 aiAPIKey,
		AIModel:                  aiModel,
	}, nil
}

func validTelegramBotUsername(value string) bool {
	for _, r := range value {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '_' {
			return false
		}
	}
	return strings.HasSuffix(strings.ToLower(value), "bot")
}

func validTelegramSecret(value string) bool {
	for _, r := range value {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func validateAIBaseURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("AI_BASE_URL is required when AI_ENABLED=true")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("AI_BASE_URL must be a valid http or https URL")
	}
	return nil
}

func validateAppsScriptURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil ||
		u.Scheme != "https" ||
		!strings.EqualFold(u.Hostname(), "script.google.com") ||
		!strings.HasPrefix(u.Path, "/macros/") ||
		!strings.HasSuffix(u.Path, "/exec") ||
		u.User != nil ||
		u.RawQuery != "" ||
		u.Fragment != "" {
		return fmt.Errorf("APPS_SCRIPT_URL must be the full Google Apps Script HTTPS Web App URL ending in /exec")
	}
	return nil
}

// resolveListenAddr prefers explicit HTTP_ADDR, then platform PORT (Render/Heroku), else :8080.
func resolveListenAddr() string {
	if v := strings.TrimSpace(os.Getenv("HTTP_ADDR")); v != "" {
		return v
	}
	if port := strings.TrimSpace(os.Getenv("PORT")); port != "" {
		if strings.HasPrefix(port, ":") {
			return port
		}
		return ":" + port
	}
	return ":8080"
}

func (c *Config) IsDevelopment() bool {
	return !strings.EqualFold(c.Env, "production")
}

// SlogLevel maps LOG_LEVEL configuration to slog.Level (defaults to LevelInfo).
func (c *Config) SlogLevel() slog.Level {
	switch strings.ToLower(strings.TrimSpace(c.LogLevel)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// readEnvOrFile supports Docker secrets via <KEY>_FILE while preserving plain environment variables.
func readEnvOrFile(key string) (string, error) {
	if filePath := strings.TrimSpace(os.Getenv(key + "_FILE")); filePath != "" {
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return "", fmt.Errorf("read %s_FILE: %w", key, err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	return strings.TrimSpace(os.Getenv(key)), nil
}

func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return scanner.Err()
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func getEnvBool(key string, fallback bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

func splitCSV(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
