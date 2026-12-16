package mail

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
)

// Queue is the River queue for email, kept apart so a backlog of other jobs
// never delays a sign-in code. Its worker count also keeps us under the
// provider's rate limit.
const Queue = "email"

// SendArgs is the River job that delivers one message.
type SendArgs struct {
	Message Message `json:"message"`
}

func (SendArgs) Kind() string { return "mail.send" }

// InsertOpts puts email on its own queue. River retries with a growing delay
// (about 1s, 16s, 81s...).
// Four attempts span roughly two minutes, well inside a code's 10 minutes;
// beyond that a sign-in code would be useless anyway.
func (SendArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: Queue, MaxAttempts: 4}
}

// SendWorker delivers SendArgs jobs through a Mailer.
type SendWorker struct {
	river.WorkerDefaults[SendArgs]
	Mailer Mailer
}

func (w *SendWorker) Work(ctx context.Context, job *river.Job[SendArgs]) error {
	msg := job.Args.Message
	// Same key on every attempt of this job, so a retry after a send that
	// actually went through doesn't deliver a second email.
	msg.IdempotencyKey = fmt.Sprintf("river-job-%d", job.ID)

	err := w.Mailer.Send(ctx, msg)

	var sendErr *SendError
	if errors.As(err, &sendErr) && sendErr.Permanent() {
		return river.JobCancel(err) // retrying a bad address or key won't help
	}
	return err
}

func (w *SendWorker) Timeout(*river.Job[SendArgs]) time.Duration {
	return 30 * time.Second
}

// RiverOutbox queues messages as SendArgs jobs in the caller's transaction.
type RiverOutbox struct {
	Client *river.Client[pgx.Tx]
}

func (o RiverOutbox) EnqueueTx(ctx context.Context, tx pgx.Tx, msg Message) error {
	_, err := o.Client.InsertTx(ctx, tx, SendArgs{Message: msg}, nil)
	return err
}
