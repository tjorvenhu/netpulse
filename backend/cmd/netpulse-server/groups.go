package main

import (
	"context"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/rules"
)

// refreshGroups rewrites the members of every dynamic node group. It is the
// Prepare step of every scheduler run: it runs while the run holds the
// scheduler's advisory lock, so one controller does it at a time, and the
// run that follows plans with the groups as they are now. Node changes
// (enrollment, network, location, capabilities, agent version, status)
// trigger a run within seconds, the interval run catches everything else
// (trust level, a rule that refers to time).
func (a *app) refreshGroups(ctx context.Context) error {
	res, err := rules.RematerializeAll(ctx, a.pool)
	if res.Added > 0 || res.Removed > 0 {
		a.logger.Info("dynamic node groups rewritten", "module", "scheduler",
			"groups", res.Groups, "added", res.Added, "removed", res.Removed)
	}
	return err
}
