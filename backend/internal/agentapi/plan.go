package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// DefaultPlanValidity is how long a plan stays valid without a refresh.
const DefaultPlanValidity = 2 * time.Hour

// maxPlanJobs bounds the one-off jobs delivered in one plan.
const maxPlanJobs = protocol.MaxPlanJobs

var knownTypes = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range protocol.AllTypes {
		m[string(t)] = true
	}
	return m
}()

// profileLimits are the limits the controller grants per agent profile when
// no policy says otherwise. The operator's local limits always win when they
// are lower.
var profileLimits = map[string]protocol.PlanLimits{
	"minimal":          {MaxConcurrent: 2, MaxRequestsPerSec: 1, MaxTrafficMBHour: 50, MaxTrafficMBDay: 500},
	"balanced":         {MaxConcurrent: 8, MaxRequestsPerSec: 5, MaxTrafficMBHour: 200, MaxTrafficMBDay: 2000},
	"high_performance": {MaxConcurrent: 32, MaxRequestsPerSec: 20, MaxTrafficMBHour: 1000, MaxTrafficMBDay: 10000},
	"anchor":           {MaxConcurrent: 64, MaxRequestsPerSec: 50, MaxTrafficMBHour: 4000, MaxTrafficMBDay: 40000},
}

func (a *API) handlePlan(w http.ResponseWriter, r *http.Request, n *authNode, _ []byte) {
	now := a.clock.Now()
	plan, err := a.buildPlan(r.Context(), n.ID, now)
	if err != nil {
		a.internalError(w, r, "plan build failed", err)
		return
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		a.internalError(w, r, "plan encoding failed", err)
		return
	}
	a.m.plans.Inc()
	a.writeJSON(w, http.StatusOK, a.keys.SignPlan(raw))
}

func (a *API) planValidity() time.Duration {
	v := a.d.Settings.Seconds(platform.SettingPlanValiditySec, DefaultPlanValidity)
	return max(5*time.Minute, min(v, protocol.MaxPlanValidity))
}

// buildPlan assembles the plan of a node from the database. The plan version
// is read first and the content after it, so a plan never carries a newer
// version than its content: at worst the agent fetches once more.
func (a *API) buildPlan(ctx context.Context, nodeID uuid.UUID, now time.Time) (*protocol.Plan, error) {
	var plan *protocol.Plan
	err := pgx.BeginFunc(ctx, a.d.Pool, func(tx pgx.Tx) error {
		var (
			status, trust, version, prof, network string
			paused                                bool
			localRaw                              []byte
		)
		if err := tx.QueryRow(ctx, `
			SELECT status, trust_level, paused, plan_version, profile, local_limits, network_type
			FROM nodes WHERE id = $1 FOR UPDATE`, nodeID).Scan(&status, &trust, &paused, &version, &prof, &localRaw, &network); err != nil {
			return fmt.Errorf("load node: %w", err)
		}
		if version == "" {
			version = nodes.NewPlanVersion()
		}
		if _, err := tx.Exec(ctx, "UPDATE nodes SET plan_version = $2, plan_generated_at = $3 WHERE id = $1", nodeID, version, now); err != nil {
			return fmt.Errorf("store plan version: %w", err)
		}
		// Read inside the transaction, not from the settings cache: a plan
		// built from a stale "not stopped" would be kept by the agent.
		emergency, err := platform.FreshBool(ctx, tx, platform.SettingEmergencyStop, false)
		if err != nil {
			return err
		}
		limits, err := effectiveLimits(ctx, tx, nodeID, prof, localRaw)
		if err != nil {
			return err
		}
		block, err := loadBlocklist(ctx, tx, now, a.asns)
		if err != nil {
			return err
		}
		if block.asnDropped > 0 {
			a.logger.Warn("blocked autonomous systems have more known prefixes than a plan carries: the agents enforce part of them, the controller keeps their targets out of the plan",
				"prefixes_left_out", block.asnDropped)
		}
		plan = &protocol.Plan{
			Version: version, NodeID: nodeID.String(), IssuedAt: now, ExpiresAt: now.Add(a.planValidity()),
			Tasks: []protocol.Task{}, Limits: limits, Blocklist: block.wire,
			NetworkType: protocol.NetworkType(network),
		}
		stopped := emergency || paused ||
			status == string(protocol.NodeRevoked) || status == string(protocol.NodeRetired) || trust == "revoked"
		if stopped {
			plan.Paused = true
			return nil
		}
		// A quarantined node measures reference targets only, so that its
		// recovery stays measurable (docs/trust.md). No one-off jobs: their
		// results would not be believed.
		quarantined := status == string(protocol.NodeQuarantined) || trust == "quarantined"
		if plan.Tasks, err = loadTasks(ctx, tx, nodeID, block, quarantined); err != nil {
			return err
		}
		if quarantined {
			return nil
		}
		if plan.Jobs, err = leaseJobs(ctx, tx, nodeID, block, now); err != nil {
			return err
		}
		return nil
	})
	if err == nil && !plan.Paused {
		plan.Throughput = a.throughputGrant(plan)
	}
	return plan, err
}

// throughputGrant lists the throughput endpoints the plan's throughput tasks
// and jobs measure, with a token for them that lives as long as the plan
// (docs/architecture/throughput.md). Only approved targets of category
// throughput that are anchors count: the agent refuses a throughput test
// against any host not in this list. nil when the plan has none or no token
// key is configured.
func (a *API) throughputGrant(plan *protocol.Plan) *protocol.ThroughputGrant {
	if len(a.d.Config.ThroughputTokenKey) == 0 {
		return nil
	}
	var hosts []string
	add := func(typ protocol.MeasurementType, t protocol.Target) {
		if typ == protocol.TypeThroughput && t.Category == ThroughputCategory && t.Anchor && t.Host != "" && !slices.Contains(hosts, t.Host) {
			hosts = append(hosts, t.Host)
		}
	}
	for _, t := range plan.Tasks {
		add(t.Type, t.Target)
	}
	for _, j := range plan.Jobs {
		add(j.Type, j.Target)
	}
	if len(hosts) == 0 {
		return nil
	}
	slices.Sort(hosts)
	return &protocol.ThroughputGrant{
		Hosts:     hosts,
		Token:     protocol.MintThroughputToken(a.d.Config.ThroughputTokenKey, plan.NodeID, plan.ExpiresAt),
		ExpiresAt: plan.ExpiresAt,
	}
}

// ThroughputCategory is the target category of throughput endpoints.
const ThroughputCategory = "throughput"

type planTarget struct {
	id        uuid.UUID
	host      string
	category  string
	anchor    bool
	ports     []int32
	ipVersion int16
	asn       *int64
}

// target builds the wire target. The port is, in this order: a top-level
// "port" in the assignment or job params, the port the scheduler chose for
// the assignment or job (column port, migration 0003; it knows the transport,
// so DNS over TLS gets 853 and not the target's first DNS port), the first
// port of the target that the measurement type may use, or none (the module
// default applies).
func (t planTarget) target(mtype string, ipVersion int16, params []byte, assignedPort int) protocol.Target {
	out := protocol.Target{ID: t.id.String(), Host: t.host, Category: t.category, Anchor: t.anchor, IPVersion: int(ipVersion)}
	if out.IPVersion == 0 {
		out.IPVersion = int(t.ipVersion)
	}
	var p struct {
		Port int `json:"port"`
	}
	if len(params) > 0 && json.Unmarshal(params, &p) == nil && p.Port > 0 && p.Port < 65536 {
		out.Port = p.Port
		return out
	}
	allowed := protocol.AllowedPorts[protocol.MeasurementType(mtype)]
	if assignedPort > 0 && assignedPort < 65536 && (t.anchor || slices.Contains(allowed, assignedPort)) {
		out.Port = assignedPort
		return out
	}
	for _, port := range t.ports {
		if t.anchor || slices.Contains(allowed, int(port)) {
			out.Port = int(port)
			break
		}
	}
	return out
}

// jobRepeatGap is the pause between the runs of a job: the shortest interval
// a task of the type may have. The agent raises a shorter gap to the same
// value, older agents took 1 second.
func jobRepeatGap(mtype string, repeat int) int {
	if repeat <= 1 {
		return 0
	}
	if mtype == string(protocol.TypeTraceroute) {
		return protocol.MinTracerouteInterval
	}
	return protocol.MinTaskIntervalSec
}

func rawParams(b []byte) json.RawMessage {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return json.RawMessage(trimmed)
}

// loadTasks reads the active assignments of a node. referenceOnly keeps the
// reference work: bucket global_reference, or a target of category
// reference or anchor (the same rule as the scheduler's trustAllows).
func loadTasks(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, block *blocklist, referenceOnly bool) ([]protocol.Task, error) {
	rows, err := tx.Query(ctx, `
		SELECT a.id, a.measurement_type, a.ip_version, a.params, a.port, a.interval_sec, a.timeout_ms, a.priority, a.bucket,
		       COALESCE(p.config_version, 0),
		       t.id, t.host, t.category, t.is_anchor, t.ports, t.ip_version, t.asn
		FROM measurement_assignments a
		JOIN targets t ON t.id = a.target_id
		LEFT JOIN measurement_plans p ON p.id = a.plan_id
		WHERE a.node_id = $1 AND a.active AND t.status = 'approved' AND t.enabled
		  AND (NOT $3 OR a.bucket = 'global_reference' OR t.category IN ('reference', 'anchor'))
		ORDER BY a.priority DESC, a.id
		LIMIT $2`, nodeID, protocol.MaxPlanTasks, referenceOnly)
	if err != nil {
		return nil, fmt.Errorf("load assignments: %w", err)
	}
	defer rows.Close()
	tasks := []protocol.Task{}
	for rows.Next() {
		var (
			id                          uuid.UUID
			mtype, bucket               string
			ipVersion                   int16
			params                      []byte
			port                        int
			interval, timeout, priority int
			configVersion               int
			t                           planTarget
		)
		if err := rows.Scan(&id, &mtype, &ipVersion, &params, &port, &interval, &timeout, &priority, &bucket, &configVersion,
			&t.id, &t.host, &t.category, &t.anchor, &t.ports, &t.ipVersion, &t.asn); err != nil {
			return nil, fmt.Errorf("load assignments: %w", err)
		}
		if !knownTypes[mtype] || block.blocks(t.host, t.asn) || block.blocksQName(mtype, params) {
			continue
		}
		if configVersion <= 0 {
			configVersion = protocol.CurrentConfigVersion[protocol.MeasurementType(mtype)]
		}
		minInterval := protocol.MinTaskIntervalSec
		if mtype == string(protocol.TypeTraceroute) {
			minInterval = protocol.MinTracerouteInterval
		}
		interval = max(interval, minInterval)
		tasks = append(tasks, protocol.Task{
			ID: id.String(), Type: protocol.MeasurementType(mtype), ConfigVersion: configVersion,
			Target: t.target(mtype, ipVersion, params, port), Params: rawParams(params),
			IntervalSec: interval, JitterSec: min(interval/5, 30),
			TimeoutMs: clampInt(timeout, 100, protocol.MaxTaskTimeoutMs), Priority: clampInt(priority, 0, 100), Bucket: bucket,
		})
	}
	return tasks, rows.Err()
}

// leaseJobs returns the node's open one-off jobs and marks the queued ones as
// leased. Jobs leased earlier are delivered again until they complete or
// expire, so a plan response lost on the way does not lose the job.
func leaseJobs(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, block *blocklist, now time.Time) ([]protocol.Job, error) {
	if _, err := tx.Exec(ctx, `
		UPDATE measurement_jobs SET status = 'expired'
		WHERE node_id = $1 AND status IN ('queued', 'leased') AND not_after <= $2`, nodeID, now); err != nil {
		return nil, fmt.Errorf("expire jobs: %w", err)
	}
	rows, err := tx.Query(ctx, `
		SELECT j.id, j.campaign_id, j.measurement_type, j.config_version, j.params, j.port, j.ip_version, j.priority,
		       j.timeout_ms, j.repeat, j.max_retries, j.not_before, j.not_after, j.status,
		       t.id, t.host, t.category, t.is_anchor, t.ports, t.ip_version, t.asn
		FROM measurement_jobs j JOIN targets t ON t.id = j.target_id
		WHERE j.node_id = $1 AND j.status IN ('queued', 'leased') AND j.not_after > $2
		  AND t.status = 'approved' AND t.enabled
		ORDER BY j.priority DESC, j.not_before, j.id
		LIMIT $3`, nodeID, now, maxPlanJobs)
	if err != nil {
		return nil, fmt.Errorf("load jobs: %w", err)
	}
	defer rows.Close()
	var jobs []protocol.Job
	var lease []uuid.UUID
	for rows.Next() {
		var (
			id                  uuid.UUID
			campaign            *uuid.UUID
			mtype, status       string
			configVersion       int
			params              []byte
			port                int
			ipVersion           int16
			priority, timeout   int
			repeat, retries     int
			notBefore, notAfter time.Time
			t                   planTarget
		)
		if err := rows.Scan(&id, &campaign, &mtype, &configVersion, &params, &port, &ipVersion, &priority, &timeout, &repeat, &retries,
			&notBefore, &notAfter, &status, &t.id, &t.host, &t.category, &t.anchor, &t.ports, &t.ipVersion, &t.asn); err != nil {
			return nil, fmt.Errorf("load jobs: %w", err)
		}
		if !knownTypes[mtype] || block.blocks(t.host, t.asn) || block.blocksQName(mtype, params) {
			continue
		}
		job := protocol.Job{
			ID: id.String(), Type: protocol.MeasurementType(mtype), ConfigVersion: configVersion,
			Target: t.target(mtype, ipVersion, params, port), Params: rawParams(params),
			NotBefore: notBefore, NotAfter: notAfter,
			TimeoutMs: clampInt(timeout, 100, protocol.MaxTaskTimeoutMs), Priority: clampInt(priority, 0, 100),
			Repeat: clampInt(repeat, 1, protocol.MaxJobRepeat), MaxRetries: clampInt(retries, 0, protocol.MaxJobRetries),
		}
		job.RepeatGapSec = jobRepeatGap(mtype, job.Repeat)
		if campaign != nil {
			job.CampaignID = campaign.String()
		}
		jobs = append(jobs, job)
		if status == "queued" {
			lease = append(lease, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load jobs: %w", err)
	}
	if len(lease) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE measurement_jobs SET status = 'leased', leased_at = $2
			WHERE id = ANY($1) AND status = 'queued'`, lease, now); err != nil {
			return nil, fmt.Errorf("lease jobs: %w", err)
		}
	}
	return jobs, nil
}

// effectiveLimits starts from the profile defaults, applies the node policies
// that match the node (higher priority wins per setting) and finally the
// operator's local limits, which can only lower a value.
//
// Policies are read from node_policies.settings under the key "limits" with
// the field names of protocol.PlanLimits.
func effectiveLimits(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, prof string, localRaw []byte) (protocol.PlanLimits, error) {
	limits, ok := profileLimits[prof]
	if !ok {
		limits = profileLimits["balanced"]
	}
	rows, err := tx.Query(ctx, `
		SELECT p.settings FROM node_policies p
		WHERE p.enabled AND (p.group_id IS NULL OR EXISTS (
		        SELECT 1 FROM node_group_members m WHERE m.group_id = p.group_id AND m.node_id = $1))
		ORDER BY p.priority ASC, p.created_at ASC`, nodeID)
	if err != nil {
		return limits, fmt.Errorf("load policies: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return limits, fmt.Errorf("load policies: %w", err)
		}
		var s struct {
			Limits *struct {
				MaxConcurrent     *int     `json:"max_concurrent"`
				MaxRequestsPerSec *float64 `json:"max_requests_per_sec"`
				MaxTrafficMBHour  *int     `json:"max_traffic_mb_hour"`
				MaxTrafficMBDay   *int     `json:"max_traffic_mb_day"`
			} `json:"limits"`
		}
		if json.Unmarshal(raw, &s) != nil || s.Limits == nil {
			continue
		}
		if v := s.Limits.MaxConcurrent; v != nil && *v > 0 {
			limits.MaxConcurrent = *v
		}
		if v := s.Limits.MaxRequestsPerSec; v != nil && *v > 0 {
			limits.MaxRequestsPerSec = *v
		}
		if v := s.Limits.MaxTrafficMBHour; v != nil && *v > 0 {
			limits.MaxTrafficMBHour = *v
		}
		if v := s.Limits.MaxTrafficMBDay; v != nil && *v > 0 {
			limits.MaxTrafficMBDay = *v
		}
	}
	if err := rows.Err(); err != nil {
		return limits, fmt.Errorf("load policies: %w", err)
	}
	var local protocol.LocalLimits
	if json.Unmarshal(localRaw, &local) == nil {
		if local.MaxConcurrent > 0 {
			limits.MaxConcurrent = min(limits.MaxConcurrent, local.MaxConcurrent)
		}
		if local.MaxRequestsPerSec > 0 {
			limits.MaxRequestsPerSec = min(limits.MaxRequestsPerSec, local.MaxRequestsPerSec)
		}
		if local.MaxTrafficMBHour > 0 {
			limits.MaxTrafficMBHour = min(limits.MaxTrafficMBHour, local.MaxTrafficMBHour)
		}
		if local.MaxTrafficMBDay > 0 {
			limits.MaxTrafficMBDay = min(limits.MaxTrafficMBDay, local.MaxTrafficMBDay)
		}
	}
	return limits, nil
}

// blocklist is target_blocklist in a form that can be checked per target. The
// controller drops blocked targets from the plan and also sends the list, so
// the agent enforces it against redirects and resolved addresses.
type blocklist struct {
	cidrs    []netip.Prefix
	hosts    map[string]bool
	suffixes []string
	asns     map[int64]bool
	// wire is protocol.Plan.Blocklist: CIDRs, exact hostnames, suffixes as
	// ".example.org", and the prefixes known for blocked AS numbers.
	wire []string
	// asnDropped counts known prefixes of blocked AS numbers that did not
	// fit into the plan (maxExpandedPrefixes).
	asnDropped int
}

// loadBlocklist reads the entries in force. Entries of kind asn are expanded
// into prefixes by expander, when there is one.
func loadBlocklist(ctx context.Context, tx pgx.Tx, now time.Time, expander *asnExpander) (*blocklist, error) {
	rows, err := tx.Query(ctx, `
		SELECT kind, value FROM target_blocklist
		WHERE expires_at IS NULL OR expires_at > $1 ORDER BY kind, value`, now)
	if err != nil {
		return nil, fmt.Errorf("load blocklist: %w", err)
	}
	defer rows.Close()
	b := &blocklist{hosts: map[string]bool{}, asns: map[int64]bool{}}
	for rows.Next() {
		var kind, value string
		if err := rows.Scan(&kind, &value); err != nil {
			return nil, fmt.Errorf("load blocklist: %w", err)
		}
		b.add(kind, value)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load blocklist: %w", err)
	}
	if expander == nil || len(b.asns) == 0 {
		return b, nil
	}
	asns := make([]int64, 0, len(b.asns))
	for asn := range b.asns {
		asns = append(asns, asn)
	}
	slices.Sort(asns)
	known, err := expander.expand(ctx, tx, asns, now)
	if err != nil {
		return nil, err
	}
	expanded := 0
	for _, asn := range asns {
		for _, p := range known[asn] {
			if expanded >= maxExpandedPrefixes {
				b.asnDropped++
				continue
			}
			if b.addPrefix(p) {
				expanded++
			}
		}
	}
	return b, nil
}

// addPrefix adds a prefix unless it is listed already, and reports whether it
// was added.
func (b *blocklist) addPrefix(p netip.Prefix) bool {
	p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked()
	// An IPv4-mapped prefix longer than /32 becomes invalid when unmapped
	// and would reach the agent as "invalid Prefix".
	if !p.IsValid() || slices.Contains(b.cidrs, p) {
		return false
	}
	b.cidrs = append(b.cidrs, p)
	b.wire = append(b.wire, p.String())
	return true
}

func (b *blocklist) add(kind, value string) {
	value = strings.ToLower(strings.TrimSpace(value))
	switch kind {
	case "cidr":
		p, err := netip.ParsePrefix(value)
		if err != nil {
			a, err := netip.ParseAddr(value)
			if err != nil {
				return
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		b.addPrefix(p)
	case "hostname":
		// Trimmed on both sides: a leading dot would make the agent read the
		// entry as a suffix, and ".." would reach it as ".".
		value = strings.Trim(value, ".")
		// A name that reads as a prefix ("::0/0") would reach the agent's
		// guard as a CIDR. The scheduler's matcher refuses such a row too.
		if _, err := netip.ParsePrefix(value); err == nil {
			return
		}
		if value != "" {
			b.hosts[value] = true
			b.wire = append(b.wire, value)
		}
	case "domain_suffix":
		value = strings.Trim(value, ".")
		if value != "" {
			b.suffixes = append(b.suffixes, value)
			// A leading dot makes it a suffix for the agent's guard: the
			// name itself and every name below it.
			b.wire = append(b.wire, "."+value)
		}
	case "asn":
		var n int64
		if _, err := fmt.Sscanf(strings.TrimPrefix(value, "as"), "%d", &n); err == nil && n > 0 {
			b.asns[n] = true
		}
	}
}

func (b *blocklist) blocks(host string, asn *int64) bool {
	if asn != nil && b.asns[*asn] {
		return true
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		addr = addr.Unmap()
		for _, p := range b.cidrs {
			if p.Contains(addr) {
				return true
			}
		}
		return false
	}
	return b.blocksName(host)
}

// blocksName reports whether a lower-case name without trailing dot is
// blocked by a hostname or domain_suffix entry.
func (b *blocklist) blocksName(name string) bool {
	if b.hosts[name] {
		return true
	}
	for _, s := range b.suffixes {
		if name == s || strings.HasSuffix(name, "."+s) {
			return true
		}
	}
	return false
}

// blocksQName reports whether a DNS measurement asks for a blocked name. The
// resolver that is measured would query the name servers of whoever opted
// out. The agent checks the same, this keeps such tasks out of the plan.
func (b *blocklist) blocksQName(mtype string, params []byte) bool {
	if mtype != string(protocol.TypeDNS) || len(params) == 0 {
		return false
	}
	var p struct {
		QName string `json:"qname"`
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(p.QName)), ".")
	return name != "" && b.blocksName(name)
}
