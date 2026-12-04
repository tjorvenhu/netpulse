package discovery

import (
	"context"
	"strings"

	obshealth "github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// Health reports the enabled sources from their health in external_sources,
// which the run of each sync writes. One failing source degrades discovery;
// only when every enabled source fails is discovery failing.
func (r *Runner) Health(ctx context.Context) obshealth.Status {
	sources, err := r.Status(ctx)
	if err != nil {
		return obshealth.Status{State: obshealth.StateUnknown, Detail: "sources not readable"}
	}
	return judgeSources(sources)
}

func judgeSources(sources []SourceStatus) obshealth.Status {
	var active, ok int
	var failing, degraded, unconfigured []string
	for _, s := range sources {
		if !s.Enabled || !s.Implemented {
			continue
		}
		if s.NotConfigured {
			unconfigured = append(unconfigured, s.ID)
			continue
		}
		active++
		switch s.Health {
		case "ok":
			ok++
		case "failing":
			failing = append(failing, s.ID)
		case "degraded":
			degraded = append(degraded, s.ID)
		}
	}
	st := obshealth.Status{State: obshealth.StateOK, Metrics: map[string]float64{
		"sources_enabled": float64(active), "sources_ok": float64(ok),
		"sources_degraded": float64(len(degraded)), "sources_failing": float64(len(failing)),
		"sources_not_configured": float64(len(unconfigured)),
	}}
	switch {
	case active > 0 && len(failing) == active:
		st.State, st.Detail = obshealth.StateFailing, "every enabled source fails: "+strings.Join(failing, ", ")
	case len(failing) > 0:
		st.State, st.Detail = obshealth.StateDegraded, "failing sources: "+strings.Join(failing, ", ")
	case len(degraded) > 0:
		st.State, st.Detail = obshealth.StateDegraded, "sources with errors in their last sync: "+strings.Join(degraded, ", ")
	}
	if len(unconfigured) > 0 {
		note := "enabled but not configured (secret missing): " + strings.Join(unconfigured, ", ")
		if st.Detail != "" {
			note = st.Detail + "; " + note
		}
		st.Detail = note
	}
	return st
}
