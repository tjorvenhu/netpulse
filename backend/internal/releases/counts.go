package releases

import "time"

// MinFinished is the number of finished updates (updated or failed) a
// rollout needs before its failure share can pause it. With fewer, one early
// failure would decide alone. A rollout is paused earlier when its failures
// already pass the limit among all nodes that fetched the release, so that
// even if every node still at work succeeds the share stays above it.
const MinFinished = 5

// Counts are the update states of the nodes that fetched a rollout's release.
type Counts struct {
	Fetched int // fetched, no report yet
	Staged  int
	Updated int
	Failed  int
	// Errors counts the failed nodes by the reason class they reported.
	Errors map[string]int
}

// Nodes is the number of nodes that fetched the release.
func (c Counts) Nodes() int { return c.Fetched + c.Staged + c.Updated + c.Failed }

// Finished is the number of nodes whose update ended, either way.
func (c Counts) Finished() int { return c.Updated + c.Failed }

// FailurePct is the share of failed among finished updates in percent, or
// nil while none has finished.
func (c Counts) FailurePct() *float64 {
	if c.Finished() == 0 {
		return nil
	}
	v := float64(c.Failed) * 100 / float64(c.Finished())
	v = float64(int64(v*10+0.5)) / 10
	return &v
}

// ShouldPause reports whether a rollout with these counts passed its limit
// of maxFailurePct. The comparison is exact (integers), FailurePct is only
// rounded for display.
func ShouldPause(c Counts, maxFailurePct int) bool {
	if c.Failed == 0 || c.Failed*100 <= maxFailurePct*c.Finished() {
		return false
	}
	return c.Finished() >= MinFinished || c.Failed*100 > maxFailurePct*c.Nodes()
}

// Stats is the content written to agent_rollouts.stats. Keys set by others
// (auto_paused) are kept, these replace their earlier values.
func (c Counts) Stats(at time.Time) map[string]any {
	errs := c.Errors
	if errs == nil {
		errs = map[string]int{}
	}
	return map[string]any{
		"nodes": c.Nodes(), "fetched": c.Fetched, "staged": c.Staged, "updated": c.Updated, "failed": c.Failed,
		"finished": c.Finished(), "failure_pct": c.FailurePct(), "errors": errs, "updated_at": at.UTC(),
	}
}
