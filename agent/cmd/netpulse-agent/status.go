package main

import (
	"errors"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/client"
	"github.com/tjorvenhu/netpulse/agent/internal/config"
	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	"github.com/tjorvenhu/netpulse/agent/internal/plan"
	"github.com/tjorvenhu/netpulse/agent/internal/queue"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/protocol"
)

type planStatus struct {
	Version   string    `json:"version,omitempty"`
	Tasks     int       `json:"tasks"`
	Jobs      int       `json:"jobs"`
	IssuedAt  time.Time `json:"issued_at,omitzero"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	Valid     bool      `json:"valid"`
	Problem   string    `json:"problem,omitempty"`
}

type queueStatus struct {
	Segments int   `json:"segments"`
	Results  int   `json:"results"`
	Bytes    int64 `json:"bytes"`
}

type statusReport struct {
	Version        string              `json:"version"`
	Commit         string              `json:"commit,omitempty"`
	StateDir       string              `json:"state_dir"`
	Initialized    bool                `json:"initialized"`
	KeyFingerprint string              `json:"key_fingerprint,omitempty"`
	Enrolled       bool                `json:"enrolled"`
	Controller     string              `json:"controller,omitempty"`
	NodeID         string              `json:"node_id,omitempty"`
	Name           string              `json:"name,omitempty"`
	PublicID       string              `json:"public_id,omitempty"`
	NodeStatus     protocol.NodeStatus `json:"status_at_enrollment,omitempty"`
	ClaimCode      string              `json:"claim_code,omitempty"`
	ClaimURL       string              `json:"claim_url,omitempty"`
	EnrolledAt     time.Time           `json:"enrolled_at,omitzero"`
	// Mode is running, paused_remote, stopped or revoked. It is what the
	// state file says, not proof that a process is alive.
	Mode           string      `json:"mode"`
	RevokedReason  string      `json:"revoked_reason,omitempty"`
	PinnedKeys     int         `json:"pinned_controller_keys"`
	KeysFromConfig bool        `json:"keys_from_config"`
	Plan           *planStatus `json:"plan,omitempty"`
	ClockOffsetMs  *int64      `json:"clock_offset_ms,omitempty"`
	TrafficHour    int64       `json:"traffic_bytes_hour"`
	TrafficDay     int64       `json:"traffic_bytes_day"`
	TrafficMonth   int64       `json:"traffic_bytes_month"`
	// Throughput is shown when the operator allows throughput tests.
	Throughput   *throughputStatus `json:"throughput,omitempty"`
	Queue        *queueStatus      `json:"queue_on_disk,omitempty"`
	RestartCount int               `json:"restart_count"`
	Problems     []string          `json:"problems,omitempty"`
}

// throughputStatus is the throughput budget of the current UTC day.
type throughputStatus struct {
	BytesToday   int64     `json:"bytes_today"`
	BudgetBytes  int64     `json:"budget_bytes"`
	TestsToday   int       `json:"tests_today"`
	Failures     int       `json:"failures_in_a_row,omitempty"`
	BackoffUntil time.Time `json:"backoff_until,omitzero"`
}

// currentTraffic returns the counters that belong to the windows now is in.
// The file may be older than the current hour, day or month.
func currentTraffic(t state.Traffic, now time.Time) (hour, day, month int64) {
	now = now.UTC()
	if t.HourStart.Equal(now.Truncate(time.Hour)) {
		hour = t.HourBytes
	}
	if t.DayStart.Equal(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)) {
		day = t.DayBytes
	}
	if t.MonthStart.Equal(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)) {
		month = t.MonthBytes
	}
	return hour, day, month
}

func collectStatus(cfg *config.Config) (*statusReport, error) {
	rep := &statusReport{Version: version, Commit: commit, StateDir: cfg.StateDir, Mode: "running"}
	store, err := state.OpenReadOnly(cfg.StateDir)
	if errors.Is(err, os.ErrNotExist) {
		return rep, nil
	}
	if err != nil {
		return nil, err
	}
	problem := func(what string, err error) {
		rep.Problems = append(rep.Problems, what+": "+err.Error())
	}
	switch id, _, err := store.LoadIdentity(); {
	case err == nil:
		rep.Initialized, rep.KeyFingerprint = true, id.Fingerprint()
	case !errors.Is(err, os.ErrNotExist):
		rep.Initialized = true
		problem("node key", err)
	}
	st, err := store.LoadState()
	if err != nil {
		problem("state file", err)
		return rep, nil
	}
	rep.Enrolled = st.NodeID != ""
	rep.Controller, rep.NodeID, rep.Name, rep.PublicID = st.Controller, st.NodeID, st.Name, st.PublicID
	rep.NodeStatus, rep.ClaimCode, rep.ClaimURL, rep.EnrolledAt = st.Status, st.ClaimCode, st.ClaimURL, st.EnrolledAt
	rep.PinnedKeys, rep.KeysFromConfig, rep.RestartCount = len(st.ControllerKeys), st.KeysFromConfig, st.RestartCount
	switch {
	case st.Revoked:
		rep.Mode, rep.RevokedReason = "revoked", st.RevokedReason
	case st.Mode != state.ModeRunning:
		rep.Mode = st.Mode
	}
	clock := client.NewClock(nil, time.Duration(st.ClockOffsetMs)*time.Millisecond, st.ClockOffsetKnown)
	clock.SetMaxOffset(cfg.MaxClockOffset)
	if off, known := clock.Offset(); known {
		ms := off.Milliseconds()
		rep.ClockOffsetMs = &ms
	}
	// Traffic windows run on the system clock, like in the agent.
	rep.TrafficHour, rep.TrafficDay, rep.TrafficMonth = currentTraffic(st.Traffic, clock.Local())
	if local := limits.Resolve(cfg.Profile, cfg.Limits); local.AllowThroughput {
		ts := &throughputStatus{BudgetBytes: int64(local.ThroughputMBDay) << 20, Failures: st.Throughput.Failures}
		now := clock.Local().UTC()
		if st.Throughput.DayStart.Equal(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)) {
			ts.BytesToday, ts.TestsToday = st.Throughput.DayBytes, st.Throughput.DayTests
		}
		if st.Throughput.BackoffUntil.After(clock.Local()) {
			ts.BackoffUntil = st.Throughput.BackoffUntil.UTC()
		}
		rep.Throughput = ts
	}

	sp, err := store.LoadPlan()
	switch {
	case err != nil:
		problem("plan cache", err)
	case sp != nil:
		ps := &planStatus{}
		p, err := plan.Verify(sp, st.ControllerKeys, st.NodeID, plan.At{Now: clock.Now(), Expiry: clock.Expiry()}, time.Time{})
		if err != nil {
			ps.Problem = err.Error()
		} else {
			ps.Valid, ps.Version, ps.Tasks, ps.Jobs = true, p.Version, len(p.Tasks), len(p.Jobs)
			ps.IssuedAt, ps.ExpiresAt = p.IssuedAt, p.ExpiresAt
		}
		rep.Plan = ps
	}
	switch segs, results, bytes, err := queue.DiskUsage(store.QueueDir()); {
	case err != nil:
		problem("result queue", err)
	default:
		rep.Queue = &queueStatus{Segments: segs, Results: results, Bytes: bytes}
	}
	return rep, nil
}

func megabytes(b int64) string { return fmt.Sprintf("%.1f MB", float64(b)/(1<<20)) }

func (a *app) status(cfg *config.Config, inv *invocation) int {
	rep, err := collectStatus(cfg)
	if err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: %v\n", err)
		return exitFailure
	}
	code := exitOK
	if len(rep.Problems) > 0 {
		code = exitFailure
	}
	if inv.json {
		if c := a.printJSON(rep); c != exitOK {
			return c
		}
		return code
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
	row := func(k, v string) { fmt.Fprintf(tw, "%s\t%s\n", k, v) }
	row("Agent", version)
	row("State directory", rep.StateDir)
	switch {
	case rep.KeyFingerprint != "":
		row("Key fingerprint", rep.KeyFingerprint)
	case !rep.Initialized:
		row("Node key", "not created yet (created by the first run or enroll)")
	}
	if !rep.Enrolled {
		row("Node", "not enrolled")
	} else {
		row("Controller", rep.Controller)
		row("Node", rep.Name)
		row("Node ID", rep.NodeID)
		row("Enrolled", rep.EnrolledAt.UTC().Format(time.RFC3339))
		if rep.ClaimCode != "" {
			row("Claim code", rep.ClaimCode)
		}
		if rep.ClaimURL != "" {
			row("Claim URL", rep.ClaimURL)
		}
	}
	switch {
	case rep.Mode == "revoked":
		row("Mode", "revoked by the controller: "+rep.RevokedReason)
	case rep.Mode == state.ModePausedRemote:
		row("Mode", "paused by the controller")
	case rep.Mode == state.ModeStopped:
		row("Mode", "emergency stop by the controller")
	case rep.Enrolled:
		row("Mode", "running")
	}
	if cfg.Paused {
		row("Local pause", "NETPULSE_PAUSED is set")
	}
	switch {
	case rep.PinnedKeys == 0:
		row("Pinned controller keys", "none yet")
	case rep.KeysFromConfig:
		row("Pinned controller keys", fmt.Sprintf("%d, from the configuration", rep.PinnedKeys))
	default:
		row("Pinned controller keys", fmt.Sprintf("%d, trusted on first enrollment", rep.PinnedKeys))
	}
	switch p := rep.Plan; {
	case p == nil:
		row("Plan", "none")
	case !p.Valid:
		row("Plan", "cached plan is not usable: "+p.Problem)
	default:
		row("Plan", fmt.Sprintf("%s, %d tasks, %d jobs, valid until %s", p.Version, p.Tasks, p.Jobs, p.ExpiresAt.UTC().Format(time.RFC3339)))
	}
	if rep.ClockOffsetMs != nil {
		row("Clock offset", fmt.Sprintf("%+d ms against the controller", *rep.ClockOffsetMs))
	} else {
		row("Clock offset", "not measured yet")
	}
	row("Traffic", fmt.Sprintf("hour %s, day %s, month %s", megabytes(rep.TrafficHour), megabytes(rep.TrafficDay), megabytes(rep.TrafficMonth)))
	if ts := rep.Throughput; ts != nil {
		line := fmt.Sprintf("%d tests, %s of %s today", ts.TestsToday, megabytes(ts.BytesToday), megabytes(ts.BudgetBytes))
		if !ts.BackoffUntil.IsZero() {
			line += fmt.Sprintf(", backing off until %s after %d failures", ts.BackoffUntil.Format(time.RFC3339), ts.Failures)
		}
		row("Throughput", line)
	}
	if q := rep.Queue; q != nil {
		row("Results on disk", fmt.Sprintf("%d in %d segments", q.Results, q.Segments))
	}
	row("Restarts", fmt.Sprint(rep.RestartCount))
	for _, p := range rep.Problems {
		row("Problem", p)
	}
	tw.Flush()
	return code
}
