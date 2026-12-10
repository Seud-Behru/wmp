package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds validated runtime configuration loaded from environment variables.
type Config struct {
	Env             string
	Addr            string
	AppBaseURL      string
	DatabaseURL     string
	JWTSecret       string
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	CookieSecure    bool
	CORSOrigins     []string
	SMTPHost        string
	SMTPPort        int
	SMTPUser        string
	SMTPPassword    string
	SMTPFrom        string
	SMTPUseTLS      bool
	MailProvider    string
	MailAPIKey      string
	MailFromName    string
	DefaultOrgName  string
	DefaultTimezone string
	WorkerMode      string
	SwaggerEnabled  bool
	LogLevel        string
}

// Load reads an optional .env file (without overriding existing env vars) and fails fast if required secrets are missing.
func Load() (*Config, error) {
	_ = loadDotEnv(".env")
	return LoadFromEnv()
}

// LoadFromEnv validates required environment variables directly (useful for isolated unit tests).
func LoadFromEnv() (*Config, error) {
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		return nil, fmt.Errorf("JWT_SECRET is required")
	}
	if len(jwtSecret) < 32 {
		return nil, fmt.Errorf("JWT_SECRET must be at least 32 characters")
	}

	env := getEnv("APP_ENV", "development")
	isProd := strings.EqualFold(env, "production")

	mailProvider := strings.ToLower(strings.TrimSpace(getEnv("MAIL_PROVIDER", "smtp")))
	mailAPIKey := strings.TrimSpace(os.Getenv("MAIL_API_KEY"))
	if mailProvider == "brevo" && mailAPIKey == "" {
		return nil, fmt.Errorf("MAIL_API_KEY is required when MAIL_PROVIDER=brevo")
	}
	if mailProvider != "smtp" && mailProvider != "brevo" {
		return nil, fmt.Errorf("MAIL_PROVIDER must be smtp or brevo")
	}

	return &Config{
		Env:             env,
		Addr:            resolveListenAddr(),
		AppBaseURL:      strings.TrimRight(getEnv("APP_BASE_URL", "http://localhost:8080"), "/"),
		DatabaseURL:     dbURL,
		JWTSecret:       jwtSecret,
		AccessTokenTTL:  getEnvDuration("ACCESS_TOKEN_TTL", 15*time.Minute),
		RefreshTokenTTL: getEnvDuration("REFRESH_TOKEN_TTL", 7*24*time.Hour),
		CookieSecure:    getEnvBool("COOKIE_SECURE", isProd),
		CORSOrigins:     splitCSV(getEnv("CORS_ORIGINS", "http://localhost:3000,http://localhost:5173")),
		SMTPHost:        getEnv("SMTP_HOST", "127.0.0.1"),
		SMTPPort:        getEnvInt("SMTP_PORT", 1025),
		SMTPUser:        os.Getenv("SMTP_USER"),
		SMTPPassword:    os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:        getEnv("SMTP_FROM", "no-reply@wmp.local"),
		SMTPUseTLS:      getEnvBool("SMTP_TLS", false),
		MailProvider:    mailProvider,
		MailAPIKey:      mailAPIKey,
		MailFromName:    getEnv("MAIL_FROM_NAME", "WMP"),
		DefaultOrgName:  getEnv("DEFAULT_ORG_NAME", "Simbatech Trading PLC"),
		DefaultTimezone: getEnv("DEFAULT_TIMEZONE", "Africa/Addis_Ababa"),
		WorkerMode:      strings.ToLower(strings.TrimSpace(getEnv("WORKER_MODE", "embedded"))),
		SwaggerEnabled:  getEnvBool("SWAGGER_ENABLED", !isProd),
		LogLevel:        strings.ToLower(strings.TrimSpace(getEnv("LOG_LEVEL", "info"))),
	}, nil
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

func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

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
