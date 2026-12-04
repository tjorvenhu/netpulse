package loop

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// ReadState returns what the runner of another process stored.
func TestReadState(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	if _, found, err := ReadState(ctx, pool, "test.loop"); err != nil || found {
		t.Fatalf("before a pass: found %v, %v", found, err)
	}
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	fail := false
	r := &Runner{Name: "test.loop", LockKey: 0x4e505f545354, Pool: pool, Now: func() time.Time { return at }, Instance: "host-a",
		Interval: func() time.Duration { return time.Minute },
		Pass: func(context.Context) (Result, error) {
			if fail {
				return Result{Items: 1}, errors.New("boom")
			}
			return Result{Items: 7, Details: map[string]any{"paused": true}}, nil
		}}
	if _, err := r.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	s, found, err := ReadState(ctx, pool, "test.loop")
	if err != nil || !found || s.Instance != "host-a" || !s.LastRunAt.Equal(at) || !s.LastSuccessAt.Equal(at) || s.Items != 7 ||
		s.LastError != "" || s.Details["paused"] != true {
		t.Fatalf("after a pass: %+v %v %v", s, found, err)
	}
	at, fail = at.Add(time.Minute), true
	if _, err := r.RunOnce(ctx); err == nil {
		t.Fatal("the failing pass returned no error")
	}
	s, _, _ = ReadState(ctx, pool, "test.loop")
	if s.LastError != "boom" || !s.LastRunAt.Equal(at) || !s.LastSuccessAt.Equal(at.Add(-time.Minute)) || s.Errors != 1 {
		t.Fatalf("after a failed pass: %+v", s)
	}
}
