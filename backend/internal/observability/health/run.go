package health

import (
	"time"
)

// Run is the state of a periodic job as its table in PostgreSQL records it,
// so that any process can judge a job another process runs.
type Run struct {
	At        time.Time // start of the last run, zero if there was none
	SuccessAt time.Time // start of the last successful run
	Running   bool      // the last run has not finished
	Error     string    // error of the last run, empty if it succeeded
}

// JudgeRun reports a periodic job that should run every interval: unknown
// without any run, failing when the last run failed and nothing succeeded
// since, degraded when no run succeeded for three intervals. The metrics name
// the age of the last run and of the last success in seconds.
func JudgeRun(r Run, interval time.Duration, now time.Time) Status {
	m := map[string]float64{}
	if r.At.IsZero() {
		return Status{State: StateUnknown, Detail: "no run yet", Metrics: m}
	}
	m["seconds_since_last_run"] = now.Sub(r.At).Seconds()
	if !r.SuccessAt.IsZero() {
		m["seconds_since_last_success"] = now.Sub(r.SuccessAt).Seconds()
	}
	late := 3 * interval
	last := r.SuccessAt
	if last.IsZero() {
		last = r.At
	}
	switch {
	case !r.Running && r.Error != "" && r.At.After(r.SuccessAt):
		return Status{State: StateFailing, Detail: "last run failed: " + r.Error, Metrics: m}
	case interval > 0 && now.Sub(last) > late:
		if r.SuccessAt.IsZero() {
			return Status{State: StateDegraded, Detail: "no run finished successfully yet", Metrics: m}
		}
		return Status{State: StateDegraded, Detail: "no successful run for more than three intervals", Metrics: m}
	}
	return Status{State: StateOK, Metrics: m}
}
