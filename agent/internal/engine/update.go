package engine

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/client"
	"github.com/tjorvenhu/netpulse/agent/internal/update"
	"github.com/tjorvenhu/netpulse/protocol"
)

// UpdateReport returns the outcome of the latest update attempt, or nil.
func (e *Engine) UpdateReport() *protocol.UpdateReport { return e.updateReport.Load() }

// considerUpdate reacts to a release the controller offers. An agent that
// does not install releases itself logs it once per version. Otherwise the
// release is fetched, verified, downloaded and staged in the background;
// nothing of it is used before every check passed.
func (e *Engine) considerUpdate(ctx context.Context, offer *protocol.ReleaseInfo) {
	if offer == nil || offer.Version == "" || len(offer.Version) > 64 {
		return
	}
	up := e.o.Update
	if up.Updater == nil || up.Reason != "" {
		if offer.Version != e.announcedUpdate {
			e.announcedUpdate = offer.Version
			reason := up.Reason
			if reason == "" {
				reason = "this build does not update itself"
			}
			e.log.Info("a newer agent release is available; this node does not install it itself",
				"version", offer.Version, "channel", offer.Channel, "mandatory", offer.Mandatory, "reason", reason)
		}
		return
	}
	if e.updating.Load() || e.stopping() {
		return
	}
	cmp, err := protocol.CompareVersions(offer.Version, e.o.Version)
	if err != nil || cmp == 0 || (cmp < 0 && !e.cfg.AllowDowngrade) {
		return
	}
	if e.abandoned(offer.Version) {
		return
	}
	retry := updateRetry
	if k := e.o.Test.UpdateRetry; k > 0 {
		retry = k
	}
	if at, ok := e.updateTried[offer.Version]; ok && e.o.Now().Sub(at) < retry {
		return
	}
	e.updateTried[offer.Version] = e.o.Now()
	e.updating.Store(true)
	e.updWG.Go(func() {
		defer e.updating.Store(false)
		e.runUpdate(ctx)
	})
}

// abandoned reports, once per version, that a release was rolled back on
// this node and is not installed again.
func (e *Engine) abandoned(version string) bool {
	st, err := e.o.Update.Updater.Status()
	if err != nil || !st.IsFailed(version) {
		return false
	}
	if version != e.announcedUpdate {
		e.announcedUpdate = version
		e.log.Warn("this release was rolled back on this node before and is not installed again automatically", "version", version, "reason", st.Failed[version])
	}
	return true
}

func (e *Engine) runUpdate(ctx context.Context) {
	up := e.o.Update.Updater
	info, err := e.cl.FetchRelease(ctx)
	if err != nil {
		switch {
		case ctx.Err() != nil:
		case client.CodeOf(err) == client.CodeNoRelease:
			e.log.Info("the controller no longer offers a release to this node")
		default:
			e.log.Warn("release not fetched", "error", err.Error())
		}
		return
	}
	log := e.log.With("version", info.Version)
	if st, err := up.Status(); err == nil && st.IsFailed(info.Version) {
		log.Warn("this release was rolled back on this node before and is not installed again automatically", "reason", st.Failed[info.Version])
		return
	}
	c, err := up.Check(*info)
	if errors.Is(err, update.ErrNotNewer) {
		return
	}
	if err != nil {
		e.updateFailed(info.Version, err)
		return
	}
	host := ""
	if u, err := url.Parse(c.Artifact.URL); err == nil {
		host = u.Hostname()
	}
	log.Info("release verified, downloading", "host", host, "bytes", c.Manifest.Size, "key_id", c.Artifact.KeyID)
	path, err := up.Download(ctx, c)
	if err != nil {
		if ctx.Err() == nil {
			e.updateFailed(info.Version, err)
		}
		return
	}
	if err := up.Stage(c, path); err != nil {
		e.updateFailed(info.Version, err)
		return
	}
	if st, err := up.Status(); err == nil && st.Report != nil {
		e.updateReport.Store(st.Report)
	}
	log.Warn("release downloaded, checked and staged: the agent exits and the service manager starts it", "previous", e.o.Version)
	e.stop(ErrRestart)
}

func (e *Engine) updateFailed(version string, err error) {
	rep := e.o.Update.Updater.Fail(version, err)
	e.updateReport.Store(rep)
	e.setLastError("update " + version + ": " + update.ClassOf(err))
	e.log.Warn("release refused, the running version stays", "version", version, "class", update.ClassOf(err), "error", err.Error())
}

// confirmSlot marks the release this process runs as working after the
// first heartbeat the controller accepted: configuration, state directory,
// node key, request signing and the connection to the controller work.
func (e *Engine) confirmSlot() {
	slot := e.o.Update.RunningSlot
	if slot == "" || e.o.Update.Updater == nil || e.confirmed.Load() {
		return
	}
	ok, err := e.o.Update.Updater.Confirm(slot)
	if err != nil {
		e.log.Error("the running release could not be confirmed", "version", slot, "error", err.Error())
		return
	}
	e.confirmed.Store(true)
	if ok {
		if st, err := e.o.Update.Updater.Status(); err == nil && st.Report != nil {
			e.updateReport.Store(st.Report)
		}
		e.log.Info("release confirmed: it reached the controller", "version", slot)
	}
}

// confirmDeadline ends Run when the release this process runs does not
// confirm itself in time. The installed binary counts the start and rolls
// back after update.MaxStarts of them.
func (e *Engine) confirmDeadline(ctx context.Context, slot string) {
	if st, err := e.o.Update.Updater.Status(); err != nil || st.Current == nil || st.Current.Version != slot || st.Current.Confirmed {
		e.confirmed.Store(true)
		return
	}
	within := updateConfirmWithin
	if k := e.o.Test.UpdateConfirmWithin; k > 0 {
		within = k
	}
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
		if !e.confirmed.Load() {
			e.log.Error("the new release did not reach the controller in time: exiting so that it can be rolled back", "version", slot, "within", within.String())
			e.stop(ErrUnconfirmed)
		}
	}
}
