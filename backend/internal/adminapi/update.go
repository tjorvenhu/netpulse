package adminapi

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/updater"
)

// updateFailedAlertFor is how long a failed server update stays on the overview.
const updateFailedAlertFor = 24 * time.Hour

// updateHref is the page of the operations center that shows the update.
const updateHref = "/update"

func (a *API) mountUpdate(rt *httpx.Router) {
	route(rt, "GET", "/system/update", auth.PermSystemRead, a.updateStatus, httpx.Doc{
		Summary: "Installed and available server version, and the state of the host updater",
		Tag:     tagOverview, Response: contract.ServerUpdateStatus{}})
	route(rt, "POST", "/system/update", auth.PermSystemUpdate, a.requestUpdate, httpx.Doc{
		Summary: "Ask the host updater to update the server stack to a release (the stack restarts)",
		Tag:     tagOverview, Body: contract.ServerUpdateRequest{}, Response: contract.ServerUpdateJob{}, Status: http.StatusAccepted})
}

// updater returns the host updater, or one that reports the feature as off.
func (a *API) updater() core.UpdateSource {
	if a.d.Updater != nil {
		return a.d.Updater
	}
	return updater.New(updater.Deps{Version: a.d.Options.Version, Clock: a.d.Clock, Logger: a.d.Logger})
}

func (a *API) updateStatus(w http.ResponseWriter, r *http.Request) error {
	st, err := a.updater().Status(r.Context())
	if err != nil {
		return err
	}
	return httpx.OK(w, st, a.d.Meta())
}

func (a *API) requestUpdate(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	var in contract.ServerUpdateRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	src := a.updater()
	var job contract.ServerUpdateJob
	written := false
	err := a.inTx(r.Context(), func(tx pgx.Tx) error {
		var err error
		job, err = src.Request(r.Context(), in.Version, func(j contract.ServerUpdateJob) error {
			details := map[string]any{"version": j.Version}
			if j.FromVersion != nil {
				details["from_version"] = *j.FromVersion
			}
			return auth.AuditRequest(r.Context(), tx, r, "system.update_request", "server_update", j.ID, details)
		})
		written = err == nil
		return err
	})
	if err != nil {
		if written {
			src.Withdraw(job.ID)
		}
		return err
	}
	return httpx.Data(w, http.StatusAccepted, job, a.d.Meta(), nil)
}

// updateAlerts adds the alerts of the host updater to the overview: a newer
// release, and an update that failed in the past day.
func (a *API) updateAlerts(r *http.Request, now time.Time, alerts *alertList) {
	if a.d.Updater == nil {
		return
	}
	st, err := a.d.Updater.Status(r.Context())
	if err != nil {
		a.d.Logger.Warn("overview: update state unavailable", "error", err)
		return
	}
	if !st.Enabled {
		return
	}
	if st.UpdateAvailable && st.Available != nil {
		alerts.add("info", "platform", "update_available", map[string]any{"version": st.Available.Version, "installed": st.InstalledVersion},
			"Version "+st.Available.Version+" is available", "Installed: "+st.InstalledVersion+".", updateHref)
	}
	if j := st.Job; j != nil && j.State == updater.StateFailed && now.Sub(j.UpdatedAt.Time) <= updateFailedAlertFor {
		reason := ""
		if j.Reason != nil {
			reason = *j.Reason
		}
		alerts.add("warning", "platform", "update_failed", map[string]any{"version": j.Version, "reason": reason},
			"The update to "+j.Version+" failed", j.Message, updateHref)
	}
}
