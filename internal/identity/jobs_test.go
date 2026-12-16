package identity

import (
	"encoding/json/v2"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertest"
)

func TestCleanupWorker(t *testing.T) {
	f := newFixture(t)

	// Day 0: Ada signs in and logs out again.
	ada := f.signIn(t, personal)
	p, err := f.svc.Authenticate(f.ctx, ada.Token)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Logout(f.ctx, p.Principal.SessionID); err != nil {
		t.Fatal(err)
	}

	// Day 31: Bob signs in and stays signed in.
	f.clock.Advance(31 * 24 * time.Hour)
	bob := f.signIn(t, "bob@example.com")

	// Run the job the way River would (rivertest works it inside a transaction).
	worker := &CleanupWorker{DB: f.svc.db, Clock: f.clock}
	tw := rivertest.NewWorker(t, riverpgxv5.New(nil), &river.Config{}, worker)

	tx, err := f.svc.db.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)

	res, err := tw.Work(f.ctx, t, tx, CleanupArgs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.EventKind != river.EventKindJobCompleted {
		t.Fatalf("event = %s", res.EventKind)
	}
	var out cleanupOutput
	if err := json.Unmarshal(res.Job.Output(), &out); err != nil {
		t.Fatal(err)
	}
	if out != (cleanupOutput{DeletedCodes: 1, DeletedSessions: 1}) {
		t.Fatalf("output = %+v", out)
	}

	// Ada's old code and ended session are gone; Bob's are kept.
	count := func(sql string) int {
		var n int
		if err := f.svc.db.QueryRow(f.ctx, sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT count(*) FROM otp_codes`); n != 1 {
		t.Fatalf("codes left = %d, want 1 (Bob's)", n)
	}
	if n := count(`SELECT count(*) FROM sessions`); n != 1 {
		t.Fatalf("sessions left = %d, want 1 (Bob's)", n)
	}
	if _, err := f.svc.Authenticate(f.ctx, bob.Token); err != nil {
		t.Fatalf("Bob's live session must survive cleanup: %v", err)
	}
}
