package identity

import (
	"context"
	"time"

	"github.com/riverqueue/river"

	"github.com/shemigami/civil-shed-service/internal/clock"
	"github.com/shemigami/civil-shed-service/internal/database"
	"github.com/shemigami/civil-shed-service/internal/identity/store"
)

// Template for a module's background jobs: an Args type (what to do, stored
// as JSON in river_job), a Worker (how to do it), and, for scheduled work,
// a PeriodicJob that main registers.

// CleanupArgs deletes one-time codes and ended sessions that are no longer
// needed. It takes no arguments.
type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "identity.cleanup" }

// CleanupWorker runs CleanupArgs.
type CleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	DB    *database.DB
	Clock clock.Clock
}

const (
	keepCodesFor         = 24 * time.Hour
	keepEndedSessionsFor = 30 * 24 * time.Hour
)

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	q := store.New(w.DB)
	now := w.Clock.Now()

	codes, err := q.DeleteOldCodes(ctx, now.Add(-keepCodesFor))
	if err != nil {
		return err
	}
	sessions, err := q.DeleteOldSessions(ctx, now.Add(-keepEndedSessionsFor))
	if err != nil {
		return err
	}

	// Stored on the job row; visible in River UI or river_job.output.
	return river.RecordOutput(ctx, cleanupOutput{DeletedCodes: codes, DeletedSessions: sessions})
}

type cleanupOutput struct {
	DeletedCodes    int64 `json:"deleted_codes"`
	DeletedSessions int64 `json:"deleted_sessions"`
}

// CleanupPeriodicJob runs the cleanup once a day, and once when the service
// starts.
func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(
		river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return CleanupArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true},
	)
}
