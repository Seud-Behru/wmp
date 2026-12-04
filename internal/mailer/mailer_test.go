package mailer

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestAsyncMailerRetriesAndDrains(t *testing.T) {
	attempts := 0
	flaky := &flakyMailer{
		failUntil: 2,
		onAttempt: func() { attempts++ },
	}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	am := NewAsyncMailer(flaky, logger, 4)

	if err := am.Send(context.Background(), Message{
		To:       "test@simbatech.et",
		Subject:  "Verify",
		TextBody: "Code: 123456",
	}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	am.Close()

	if attempts != 2 {
		t.Fatalf("expected 2 attempts before success, got %d", attempts)
	}
	if len(flaky.sent) != 1 {
		t.Fatalf("expected 1 delivered message, got %d", len(flaky.sent))
	}
}

type flakyMailer struct {
	failUntil int
	count     int
	onAttempt func()
	sent      []Message
}

func (f *flakyMailer) Send(_ context.Context, msg Message) error {
	f.count++
	if f.onAttempt != nil {
		f.onAttempt()
	}
	if f.count < f.failUntil {
		return errors.New("temporary smtp failure")
	}
	f.sent = append(f.sent, msg)
	return nil
}
