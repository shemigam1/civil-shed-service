// Package mail sends email.
//
// Services never send directly: they queue a Message on an Outbox inside
// their database transaction, so an email goes out only if the transaction
// commits. A River job (SendWorker) then delivers it through a Mailer, with
// retries. main picks the Mailer (log or Resend) from config.
package mail

import (
	"context"
	"log/slog"
	"sync"

	"github.com/jackc/pgx/v5"
)

type Message struct {
	To      string `json:"to"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
	// IdempotencyKey lets the provider drop a duplicate when a send is
	// retried after it actually succeeded. Set by SendWorker.
	IdempotencyKey string `json:"-"`
}

// Mailer delivers one message.
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}

// Outbox queues a message in tx; it's delivered after tx commits.
type Outbox interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, msg Message) error
}

// LogMailer writes messages to the log instead of sending them. Development
// only: sign-in codes end up in the log, so main refuses it in production.
type LogMailer struct {
	Logger *slog.Logger
}

func (m LogMailer) Send(_ context.Context, msg Message) error {
	m.Logger.Info("email (not sent, development mailer)",
		"to", msg.To, "subject", msg.Subject, "text", msg.Text)
	return nil
}

// AlsoLog logs each message, then hands it to Next. Development only: it lets
// you sign in with made-up addresses that a real provider won't deliver to,
// while real addresses still get a real email.
type AlsoLog struct {
	Logger *slog.Logger
	Next   Mailer
}

func (m AlsoLog) Send(ctx context.Context, msg Message) error {
	m.Logger.Info("email (development copy; also sent to the provider)",
		"to", msg.To, "subject", msg.Subject, "text", msg.Text)
	return m.Next.Send(ctx, msg)
}

// Recorder is an Outbox and a Mailer that keeps messages in memory, for
// tests. Queued messages are recorded at once, whether or not the transaction
// later commits.
type Recorder struct {
	mu   sync.Mutex
	sent []Message
}

func (r *Recorder) Send(_ context.Context, msg Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, msg)
	return nil
}

func (r *Recorder) EnqueueTx(ctx context.Context, _ pgx.Tx, msg Message) error {
	return r.Send(ctx, msg)
}

// Last returns the most recent message to addr, if any.
func (r *Recorder) Last(addr string) (Message, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.sent) - 1; i >= 0; i-- {
		if r.sent[i].To == addr {
			return r.sent[i], true
		}
	}
	return Message{}, false
}

// Count returns how many messages have been recorded.
func (r *Recorder) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sent)
}
