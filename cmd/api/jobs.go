package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/shemigami/civil-shed-service/internal/clock"
	"github.com/shemigami/civil-shed-service/internal/database"
	"github.com/shemigami/civil-shed-service/internal/identity"
	"github.com/shemigami/civil-shed-service/internal/mail"
)

// newJobs builds the River client: every module's workers and periodic jobs
// are registered here. The client runs inside this binary, sharing the pool.
func newJobs(db *database.DB, logger *slog.Logger, mailer mail.Mailer, clk clock.Clock) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &mail.SendWorker{Mailer: mailer})
	river.AddWorker(workers, &identity.CleanupWorker{DB: db, Clock: clk})

	return river.NewClient(riverpgxv5.New(db.Pool), &river.Config{
		// River's debug output (several lines every 5 seconds) would bury
		// request logs, so it only logs Info and up. Failed and cancelled
		// jobs keep their errors on the job row (river_job.errors).
		Logger:  slog.New(minLevel{min: slog.LevelInfo, Handler: logger.Handler()}).With("component", "river"),
		Workers: workers,
		Queues: map[string]river.QueueConfig{
			river.QueueDefault: {MaxWorkers: 10},
			// Two at a time keeps us under the email provider's rate limit.
			mail.Queue: {MaxWorkers: 2},
		},
		PeriodicJobs: []*river.PeriodicJob{
			identity.CleanupPeriodicJob(),
		},
		// Finished jobs are deleted after an hour instead of River's default
		// 24h: email jobs carry the message, sign-in codes included, in
		// river_job.args, so keep that window short.
		CompletedJobRetentionPeriod: time.Hour,
		CancelledJobRetentionPeriod: time.Hour,
	})
}

// minLevel drops records below min, whatever the wrapped handler allows.
type minLevel struct {
	min slog.Level
	slog.Handler
}

func (h minLevel) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= h.min && h.Handler.Enabled(ctx, l)
}

func (h minLevel) WithAttrs(attrs []slog.Attr) slog.Handler {
	return minLevel{min: h.min, Handler: h.Handler.WithAttrs(attrs)}
}

func (h minLevel) WithGroup(name string) slog.Handler {
	return minLevel{min: h.min, Handler: h.Handler.WithGroup(name)}
}
