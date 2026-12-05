package main

import (
	"context"
	"errors"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/rules"
	"github.com/tjorvenhu/netpulse/backend/internal/registry"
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

// prepareRun is the Prepare step of the scheduler: the dynamic node groups,
// then the targets of the platform anchors, so that the run plans with the
// anchors' current addresses and states. One failing step does not keep the
// other from running.
func (a *app) prepareRun(reg func() *registry.Service) func(context.Context) error {
	return func(ctx context.Context) error {
		groupsErr := a.refreshGroups(ctx)
		var anchorsErr error
		if r := reg(); r != nil {
			_, anchorsErr = r.SyncAnchors(ctx)
		}
		return errors.Join(groupsErr, anchorsErr)
	}
}
