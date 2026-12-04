package mailer

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/smtp"
	"strings"
	"sync"
	"time"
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
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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
