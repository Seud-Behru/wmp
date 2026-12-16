package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/smtp"
	"strings"
	"sync"
	"time"

	"wmp/internal/config"
)

// Message represents an outbound email delivered by Mailer.
type Message struct {
	To       string
	Subject  string
	TextBody string
}

// Mailer abstracts email transport so business logic stays decoupled from SMTP.
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}

const (
	ProviderSMTP  = "smtp"
	ProviderBrevo = "brevo"
	ProviderAppsScript = "appsscript"


	defaultBrevoEndpoint = "https://api.brevo.com/v3/smtp/email"
	maxProviderResponseBody = 8 << 10 // 8 KiB
	brevoRequestTimeout  = 10 * time.Second
	appsScriptRequestTimeout  = 15 * time.Second
)

// New selects the configured transport (smtp | brevo) so api and worker cannot drift apart.
func New(cfg *config.Config) Mailer {
	switch strings.ToLower(strings.TrimSpace(cfg.MailProvider)) {
	case ProviderAppsScript:
		return &AppsScriptMailer{
			Endpoint: cfg.AppsScriptURL, // Add this field to wmp/internal/config
			Token:    cfg.MailAPIKey,    // Reuse your existing API key config field for the secret token
			Client:   &http.Client{Timeout: appsScriptRequestTimeout},
		}	
	case ProviderBrevo:
		return &BrevoMailer{
			APIKey:   cfg.MailAPIKey,
			From:     cfg.SMTPFrom,
			FromName: cfg.MailFromName,
			Endpoint: defaultBrevoEndpoint,
			Client:   &http.Client{Timeout: brevoRequestTimeout},
		}
	default:
		return &SMTPMailer{
			Host:     cfg.SMTPHost,
			Port:     cfg.SMTPPort,
			User:     cfg.SMTPUser,
			Password: cfg.SMTPPassword,
			From:     cfg.SMTPFrom,
			UseTLS:   cfg.SMTPUseTLS,
		}
	}
}

type AppsScriptMailer struct {
	Endpoint string
	Token    string
	Client   *http.Client
}

type appsScriptRequest struct {
	Token   string `json:"token"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

type appsScriptResponse struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

func (m *AppsScriptMailer) Send(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(m.Endpoint) == "" {
		return fmt.Errorf("appsscript: endpoint URL is empty")
	}
	client := m.Client
	if client == nil {
		client = &http.Client{Timeout: appsScriptRequestTimeout}
	}

	payload := appsScriptRequest{
		Token:   m.Token,
		To:      msg.To,
		Subject: msg.Subject,
		Body:    msg.TextBody,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("appsscript: marshal request failed")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.Endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("appsscript: build request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("appsscript: request canceled or timed out")
		}
		if strings.Contains(strings.ToLower(err.Error()), "timeout") || strings.Contains(strings.ToLower(err.Error()), "deadline") {
			return fmt.Errorf("appsscript: request canceled or timed out")
		}
		return fmt.Errorf("appsscript: transport error")
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, maxProviderResponseBody)
	respBytes, err := io.ReadAll(limited)
	if err != nil {
		return fmt.Errorf("appsscript: failed reading response")
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("appsscript: provider returned status %d", resp.StatusCode)
	}

	// Google Apps Script returns HTTP 200 even on script errors, with {"status": "error"} in JSON.
	var scriptResp appsScriptResponse
	if err := json.Unmarshal(respBytes, &scriptResp); err != nil {
		return fmt.Errorf("appsscript: non-JSON response (verify Web App 'Who has access' is set to 'Anyone')")
	}

	if scriptResp.Status != "success" {
		return fmt.Errorf("appsscript: execution error: %s", scriptResp.Message)
	}

	return nil
}
// SMTPMailer sends email over SMTP (Mailpit in development, company SMTP in production).
type SMTPMailer struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
	UseTLS   bool
}

// Send delivers a single MIME plain-text email via SMTP without logging sensitive payloads.
func (m *SMTPMailer) Send(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	addr := fmt.Sprintf("%s:%d", m.Host, m.Port)
	var auth smtp.Auth
	if m.User != "" {
		auth = smtp.PlainAuth("", m.User, m.Password, m.Host)
	}

	raw := buildPlainMIME(m.From, msg)

	if m.UseTLS {
		dialer := &tls.Dialer{
			Config: &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12},
		}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("smtp tls dial: %w", err)
		}
		client, err := smtp.NewClient(conn, m.Host)
		if err != nil {
			_ = conn.Close()
			return fmt.Errorf("smtp new client: %w", err)
		}
		defer client.Close()

		if auth != nil {
			if err := client.Auth(auth); err != nil {
				return fmt.Errorf("smtp auth: %w", err)
			}
		}
		if err := client.Mail(m.From); err != nil {
			return fmt.Errorf("smtp mail from: %w", err)
		}
		if err := client.Rcpt(msg.To); err != nil {
			return fmt.Errorf("smtp rcpt to: %w", err)
		}
		w, err := client.Data()
		if err != nil {
			return fmt.Errorf("smtp data: %w", err)
		}
		if _, err := w.Write(raw); err != nil {
			_ = w.Close()
			return fmt.Errorf("smtp write: %w", err)
		}
		if err := w.Close(); err != nil {
			return fmt.Errorf("smtp close data: %w", err)
		}
		return client.Quit()
	}

	if err := smtp.SendMail(addr, auth, m.From, []string{msg.To}, raw); err != nil {
		return fmt.Errorf("smtp send: %w", err)
	}
	return nil
}

func buildPlainMIME(from string, msg Message) []byte {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + msg.To + "\r\n")
	b.WriteString("Subject: " + msg.Subject + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
	b.WriteString(msg.TextBody)
	return []byte(b.String())
}

// BrevoMailer delivers transactional email over HTTPS via Brevo's REST API
// (POST https://api.brevo.com/v3/smtp/email, header api-key). Used when hosts block SMTP ports.
type BrevoMailer struct {
	APIKey   string
	From     string
	FromName string
	Endpoint string
	Client   *http.Client
}

type brevoSender struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

type brevoTo struct {
	Email string `json:"email"`
}

type brevoRequest struct {
	Sender      brevoSender `json:"sender"`
	To          []brevoTo   `json:"to"`
	Subject     string      `json:"subject"`
	TextContent string      `json:"textContent"`
}

// Send posts a transactional plain-text email to Brevo. Errors never include the API key,
// recipient address, or message body (OTP codes must not appear in logs or error strings).
func (m *BrevoMailer) Send(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	endpoint := m.Endpoint
	if endpoint == "" {
		endpoint = defaultBrevoEndpoint
	}
	client := m.Client
	if client == nil {
		client = &http.Client{Timeout: brevoRequestTimeout}
	}

	payload := brevoRequest{
		Sender:      brevoSender{Name: m.FromName, Email: m.From},
		To:          []brevoTo{{Email: msg.To}},
		Subject:     msg.Subject,
		TextContent: msg.TextBody,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("brevo: marshal request failed")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("brevo: build request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("api-key", m.APIKey)

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("brevo: request canceled or timed out")
		}
		// Client.Timeout surfaces as a plain net error without ctx cancellation.
		if strings.Contains(strings.ToLower(err.Error()), "timeout") || strings.Contains(strings.ToLower(err.Error()), "deadline") {
			return fmt.Errorf("brevo: request canceled or timed out")
		}
		return fmt.Errorf("brevo: transport error")
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, maxProviderResponseBody)
	_, _ = io.ReadAll(limited)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	// Safe status-only error: no key, recipient, subject, or body content.
	return fmt.Errorf("brevo: provider returned status %d", resp.StatusCode)
}

// AsyncMailer dispatches emails on a background worker with bounded retries so SMTP latency or
// outages never block or leak errors to HTTP clients (NFR-REL-04).
type AsyncMailer struct {
	inner  Mailer
	logger *slog.Logger
	queue  chan Message
	wg     sync.WaitGroup
	once   sync.Once
}

// NewAsyncMailer starts a single background worker that retries failed email deliveries up to 3 times.
func NewAsyncMailer(inner Mailer, logger *slog.Logger, buffer int) *AsyncMailer {
	if buffer <= 0 {
		buffer = 128
	}
	am := &AsyncMailer{
		inner:  inner,
		logger: logger,
		queue:  make(chan Message, buffer),
	}
	am.wg.Add(1)
	go am.worker()
	return am
}

// Send enqueues an email without blocking the HTTP handler; drops only if the queue is full.
func (a *AsyncMailer) Send(_ context.Context, msg Message) error {
	select {
	case a.queue <- msg:
		return nil
	default:
		if a.logger != nil {
			a.logger.Error("mailer_queue_full", "subject", msg.Subject)
		}
		return fmt.Errorf("mailer queue full")
	}
}

// Close drains queued emails before shutdown.
func (a *AsyncMailer) Close() {
	a.once.Do(func() {
		close(a.queue)
	})
	a.wg.Wait()
}

func (a *AsyncMailer) worker() {
	defer a.wg.Done()
	for msg := range a.queue {
		var lastErr error
		for attempt := 1; attempt <= 3; attempt++ {
			// Increased from 5s to 15s to accommodate Google Apps Script cold starts and 302 redirects.
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := a.inner.Send(ctx, msg)
			cancel()
			if err == nil {
				lastErr = nil
				break
			}
			lastErr = err
			time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
		}
		if lastErr != nil && a.logger != nil {
			// Log failure without recipient email or OTP body (NFR-OBS-01).
			a.logger.Error("mailer_delivery_failed", "subject", msg.Subject, "error", lastErr)
		}
	}
}
// FakeMailer captures sent emails in memory for fast, deterministic unit tests.
type FakeMailer struct {
	mu       sync.Mutex
	Messages []Message
	Err      error
}

func (f *FakeMailer) Send(_ context.Context, msg Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return f.Err
	}
	f.Messages = append(f.Messages, msg)
	return nil
}

func (f *FakeMailer) Last() (Message, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.Messages) == 0 {
		return Message{}, false
	}
	return f.Messages[len(f.Messages)-1], true
}
