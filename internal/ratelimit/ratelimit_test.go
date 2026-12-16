package ratelimit

import (
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	l := New(time.Minute, 2)
	l.now = func() time.Time { return now }

	for i := range 2 {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("event %d within burst should be allowed", i+1)
		}
	}

	ok, retry := l.Allow("a")
	if ok {
		t.Fatal("third event should be refused")
	}
	if retry <= 0 || retry > time.Minute {
		t.Fatalf("retryAfter = %v, want (0, 1m]", retry)
	}

	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("keys are independent")
	}

	// A refused event doesn't use up a token: after one refill period,
	// exactly one more event is allowed.
	now = now.Add(time.Minute)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("should refill after one period")
	}
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("only one token should have refilled")
	}
}

func TestSweep(t *testing.T) {
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	l := New(time.Minute, 2)
	l.now = func() time.Time { return now }

	l.Allow("old")
	now = now.Add(3 * time.Minute)
	l.Allow("fresh")
	l.Sweep()

	if _, ok := l.buckets["old"]; ok {
		t.Fatal("idle key should be swept")
	}
	if _, ok := l.buckets["fresh"]; !ok {
		t.Fatal("recent key must be kept")
	}
}
