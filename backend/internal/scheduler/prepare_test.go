package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Prepare runs at the start of every run while the run holds the lock, and a
// failing Prepare does not stop the run.
func TestPrepareRunsUnderTheLock(t *testing.T) {
	w := newDBWorld(t, worldSpec{Nodes: 10, Countries: 3, ASNs: 4, Targets: 5, Seed: 3})
	ctx := context.Background()

	cases := []struct {
		name        string
		err         error
		wantWarning bool
	}{
		{"succeeds", nil, false},
		{"fails", errors.New("group rules do not compile"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls, lockFree := 0, true
			svc := New(Deps{Pool: w.pool, Now: w.clock.Now, Prepare: func(ctx context.Context) error {
				calls++
				// Another session cannot take the lock while Prepare runs.
				if err := w.pool.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, advisoryLockKey).Scan(&lockFree); err != nil {
					return err
				}
				if lockFree {
					_, _ = w.pool.Exec(ctx, `SELECT pg_advisory_unlock($1)`, advisoryLockKey)
				}
				return tc.err
			}})
			res, err := svc.RunOnce(ctx, TriggerManual)
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || lockFree {
				t.Fatalf("prepare called %d times, lock free during prepare: %v", calls, lockFree)
			}
			if res.Skipped != "" || res.RunID == "" {
				t.Fatalf("the run did not plan: %+v", res)
			}
			found := false
			for _, warn := range res.Warnings {
				found = found || strings.Contains(warn, "Preparing the run failed")
			}
			if found != tc.wantWarning {
				t.Fatalf("warnings %v, want the prepare warning: %v", res.Warnings, tc.wantWarning)
			}
		})
	}
}
