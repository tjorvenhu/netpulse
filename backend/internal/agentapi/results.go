package agentapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	defaultMaxResultAge = 24 * time.Hour
	defaultMaxFuture    = 2 * time.Minute
	// resultBaseline is the result rate per minute every node may send on top
	// of what its assignments justify (one-off jobs, results of a plan that
	// was just replaced).
	resultBaseline = 120
	// resultBurstMinutes is how many minutes of budget a node may send at
	// once, for example after it buffered through a controller outage.
	resultBurstMinutes = 10
)

func (a *API) handleResults(w http.ResponseWriter, r *http.Request, n *authNode, body []byte) {
	ctx := r.Context()
	now := a.clock.Now()
	if !a.d.Results.Connected() {
		a.writeError(w, http.StatusServiceUnavailable, CodeUnavailable, "result pipeline is unavailable, keep the results and try again", 15)
		return
	}
	var batch protocol.ResultBatch
	if err := json.Unmarshal(body, &batch); err != nil {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "request is not valid JSON", 0)
		return
	}
	if len(batch.Results) > protocol.MaxResultsPerBatch {
		a.writeError(w, http.StatusRequestEntityTooLarge, CodeTooLarge, "too many results in one batch", 0)
		return
	}
	if batch.NodeID != n.ID.String() {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "batch node_id does not match the signing node", 0)
		return
	}
	if len(batch.Results) == 0 {
		a.writeJSON(w, http.StatusOK, protocol.ResultAck{BackoffMs: a.backoffMs(), ServerTime: now})
		return
	}

	assigned, err := a.assignments.get(ctx, n.ID, now)
	if err != nil {
		a.internalError(w, r, "assignment lookup failed", err)
		return
	}
	// One node must not be able to flood the pipeline: its budget follows
	// from its assignments, with headroom.
	perMinute := assigned.perMinute*a.cfg.ResultHeadroom + resultBaseline
	burst := max(protocol.MaxResultsPerBatch, int(perMinute*resultBurstMinutes))
	if ok, wait := a.resultRate.allowN(n.ID.String(), perMinute/60, burst, len(batch.Results), now); !ok {
		a.writeError(w, http.StatusTooManyRequests, CodeRateLimited, "result rate of this node exceeds what its plan justifies, keep the results and try again", retrySeconds(wait))
		return
	}

	jobs, err := a.loadJobs(ctx, n.ID, batch.Results)
	if err != nil {
		a.internalError(w, r, "job lookup failed", err)
		return
	}

	var offsetMs int64
	if n.ClockOffsetMs != nil {
		offsetMs = *n.ClockOffsetMs
	}
	correction := nodes.ClockCorrection(offsetMs)
	maxAge := a.d.Settings.Seconds(platform.SettingMaxResultAgeSec, defaultMaxResultAge)
	maxFuture := a.d.Settings.Seconds(platform.SettingMaxFutureSec, defaultMaxFuture)

	ack := protocol.ResultAck{ServerTime: now}
	reject := func(id, reason string) {
		ack.Rejected = append(ack.Rejected, protocol.RejectedResult{ID: id, Reason: reason})
		a.m.resultsRej.WithLabelValues(reason).Inc()
	}
	msgs := make([]bus.ResultMessage, 0, len(batch.Results))
	jobOf := make([]uuid.UUID, 0, len(batch.Results))
	seen := make(map[string]bool, len(batch.Results))
	duplicatesInBatch := 0
	for i := range batch.Results {
		res := &batch.Results[i]
		if reason := validateResult(res); reason != "" {
			reject(res.ID, reason)
			continue
		}
		var jobID uuid.UUID
		reason := ""
		switch {
		case res.TaskID != "":
			reason, assigned = a.checkTask(ctx, n.ID, assigned, res, now)
		case res.JobID != "":
			jobID, reason = checkJob(jobs, res)
		default:
			reason = RejectUnknownTask
		}
		if reason != "" {
			reject(res.ID, reason)
			continue
		}
		started := res.StartedAt.Add(-correction)
		switch {
		case res.StartedAt.IsZero() || started.Sub(now) > maxFuture:
			reject(res.ID, RejectTimestamp)
			continue
		case now.Sub(started) > maxAge:
			reject(res.ID, RejectExpired)
			continue
		}
		if seen[res.ID] {
			duplicatesInBatch++
			continue
		}
		seen[res.ID] = true
		sanitizeResult(res)
		data, err := bus.EncodeEnvelope(&bus.ResultEnvelope{
			V: bus.EnvelopeVersion, BatchID: batch.BatchID, NodeID: batch.NodeID, PlanVersion: batch.PlanVersion,
			SentAt: batch.SentAt, ReceivedAt: now, ClockOffsetMs: offsetMs, Results: []protocol.Result{*res},
		})
		if err != nil {
			reject(res.ID, RejectSchema)
			continue
		}
		msgs = append(msgs, bus.ResultMessage{ID: res.ID, Data: data})
		jobOf = append(jobOf, jobID)
	}

	if len(msgs) > 0 {
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		duplicate, err := a.d.Results.PublishResults(pctx, batch.NodeID, msgs)
		cancel()
		if err != nil {
			// Nothing is acknowledged. The agent keeps its buffer and sends
			// the batch again: results that did reach the stream are then
			// recognised by their message ID.
			a.logger.WarnContext(ctx, "results not published", "error", err, "results", len(msgs))
			a.writeError(w, http.StatusServiceUnavailable, CodeUnavailable, "result pipeline is unavailable, keep the results and try again", 15)
			return
		}
		jobCounts := map[uuid.UUID]int{}
		for i, dup := range duplicate {
			if dup {
				ack.Duplicates++
				continue
			}
			ack.Accepted++
			if jobOf[i] != uuid.Nil {
				jobCounts[jobOf[i]]++
			}
		}
		a.recordJobResults(ctx, jobCounts, now)
	}
	ack.Duplicates += duplicatesInBatch
	ack.BackoffMs = a.backoffMs()
	a.m.results.WithLabelValues("accepted").Add(float64(ack.Accepted))
	a.m.results.WithLabelValues("duplicate").Add(float64(ack.Duplicates))
	a.m.results.WithLabelValues("rejected").Add(float64(len(ack.Rejected)))
	a.writeJSON(w, http.StatusOK, ack)
}

// checkTask verifies that the task belongs to the node and matches the
// result. An unknown task triggers one reload of the node's assignments.
func (a *API) checkTask(ctx context.Context, nodeID uuid.UUID, assigned *nodeAssignments, res *protocol.Result, now time.Time) (string, *nodeAssignments) {
	taskID, err := uuid.Parse(res.TaskID)
	if err != nil {
		return RejectUnknownTask, assigned
	}
	as, ok := assigned.tasks[taskID]
	if !ok {
		if fresh, err := a.assignments.refreshOnMiss(ctx, nodeID, assigned, now); err == nil {
			assigned = fresh
			as, ok = assigned.tasks[taskID]
		}
	}
	if !ok {
		return RejectUnknownTask, assigned
	}
	if as.targetID.String() != res.Target || as.mtype != string(res.Type) {
		return RejectNotAssigned, assigned
	}
	return "", assigned
}

type jobInfo struct {
	targetID uuid.UUID
	mtype    string
	status   string
}

// loadJobs fetches the jobs named in a batch that belong to the node.
func (a *API) loadJobs(ctx context.Context, nodeID uuid.UUID, results []protocol.Result) (map[uuid.UUID]jobInfo, error) {
	var ids []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for i := range results {
		if results[i].JobID == "" || results[i].TaskID != "" {
			continue
		}
		if id, err := uuid.Parse(results[i].JobID); err == nil && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := a.d.Pool.Query(ctx, `
		SELECT id, target_id, measurement_type, status FROM measurement_jobs
		WHERE node_id = $1 AND id = ANY($2)`, nodeID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := map[uuid.UUID]jobInfo{}
	for rows.Next() {
		var id uuid.UUID
		var j jobInfo
		if err := rows.Scan(&id, &j.targetID, &j.mtype, &j.status); err != nil {
			return nil, err
		}
		jobs[id] = j
	}
	return jobs, rows.Err()
}

func checkJob(jobs map[uuid.UUID]jobInfo, res *protocol.Result) (uuid.UUID, string) {
	id, err := uuid.Parse(res.JobID)
	if err != nil {
		return uuid.Nil, RejectUnknownTask
	}
	j, ok := jobs[id]
	if !ok {
		return uuid.Nil, RejectUnknownTask
	}
	switch j.status {
	case "leased", "completed", "failed":
		// completed and failed: further runs of a repeated job, or a resend.
	case "expired", "cancelled":
		return uuid.Nil, RejectExpired
	default: // queued: the job was never handed to this node
		return uuid.Nil, RejectNotAssigned
	}
	if j.targetID.String() != res.Target || j.mtype != string(res.Type) {
		return uuid.Nil, RejectNotAssigned
	}
	return id, ""
}

// recordJobResults counts accepted results on their jobs and completes a job
// once all its runs arrived. Best effort: the results are already safe. The
// runs are counted against the repeat the plan carried, which is bounded by
// protocol.MaxJobRepeat.
func (a *API) recordJobResults(ctx context.Context, counts map[uuid.UUID]int, now time.Time) {
	for id, n := range counts {
		if _, err := a.d.Pool.Exec(ctx, `
			UPDATE measurement_jobs
			SET results_received = results_received + $2,
			    status = CASE WHEN status = 'leased' AND results_received + $2 >= LEAST(repeat, $4) THEN 'completed' ELSE status END,
			    completed_at = CASE WHEN status = 'leased' AND results_received + $2 >= LEAST(repeat, $4) THEN $3 ELSE completed_at END
			WHERE id = $1`, id, n, now, protocol.MaxJobRepeat); err != nil {
			a.logger.WarnContext(ctx, "job progress not recorded", "error", err)
		}
	}
}

// validateResult checks the shape of one result. It returns a rejection
// reason or "".
func validateResult(r *protocol.Result) string {
	if _, err := uuid.Parse(r.ID); err != nil {
		return RejectSchema
	}
	if _, err := uuid.Parse(r.Target); err != nil {
		return RejectSchema
	}
	if !knownTypes[string(r.Type)] {
		return RejectSchema
	}
	if r.IPVersion != 0 && r.IPVersion != 4 && r.IPVersion != 6 {
		return RejectSchema
	}
	if r.ResolvedIP != "" {
		if _, err := netip.ParseAddr(r.ResolvedIP); err != nil {
			return RejectSchema
		}
	}
	if bad(r.DurationMs) || r.DurationMs < 0 || r.BytesSent < 0 || r.BytesReceived < 0 {
		return RejectSchema
	}
	// Exactly the detail of the result's type may be set. A successful result
	// must carry it. A failed one may come without (blocked by policy, local
	// limit, expired before it ran).
	set := 0
	matching := false
	for _, d := range []struct {
		t       protocol.MeasurementType
		present bool
	}{
		{protocol.TypePing, r.Ping != nil}, {protocol.TypeDNS, r.DNS != nil}, {protocol.TypeHTTP, r.HTTP != nil},
		{protocol.TypeTCP, r.TCP != nil}, {protocol.TypeTLS, r.TLS != nil}, {protocol.TypeTraceroute, r.Traceroute != nil},
		{protocol.TypeNTP, r.NTP != nil}, {protocol.TypeQUIC, r.QUIC != nil},
		{protocol.TypeThroughput, r.Throughput != nil},
	} {
		if d.present {
			set++
			matching = matching || d.t == r.Type
		}
	}
	if set > 1 || (set == 1 && !matching) {
		return RejectSchema
	}
	if r.Success && set == 0 {
		return RejectSchema
	}
	switch {
	case r.Ping != nil:
		p := r.Ping
		if p.Sent < 0 || p.Sent > 255 || p.Received < 0 || p.Received > p.Sent || p.LossPct < 0 || p.LossPct > 100 ||
			bad(p.MinMs, p.AvgMs, p.MedianMs, p.MaxMs, p.StddevMs, p.JitterMs, p.LossPct) || len(p.RTTsMs) > 255 {
			return RejectSchema
		}
	case r.DNS != nil:
		if bad(r.DNS.ResolveMs) || r.DNS.ResolveMs < 0 || len(r.DNS.Answers) > 64 || r.DNS.AnswerCount < 0 || r.DNS.MinTTL < 0 || r.DNS.ResponseSz < 0 {
			return RejectSchema
		}
	case r.HTTP != nil:
		h := r.HTTP
		if bad(h.DNSMs, h.ConnectMs, h.TLSMs, h.TTFBMs, h.TotalMs) || h.StatusCode < 0 || h.StatusCode > 999 || h.Redirects < 0 || h.BodyBytes < 0 {
			return RejectSchema
		}
	case r.TCP != nil:
		if bad(r.TCP.ConnectMs) || r.TCP.ConnectMs < 0 {
			return RejectSchema
		}
	case r.TLS != nil:
		if bad(r.TLS.HandshakeMs, r.TLS.ConnectMs) || r.TLS.HandshakeMs < 0 {
			return RejectSchema
		}
	case r.Traceroute != nil:
		t := r.Traceroute
		if len(t.Hops) > 64 || t.HopCount < 0 || t.HopCount > 255 {
			return RejectSchema
		}
		for i := range t.Hops {
			h := &t.Hops[i]
			if h.TTL < 0 || h.TTL > 255 || h.Replies < 0 || h.Replies > 255 || len(h.Addrs) > 16 || len(h.RTTsMs) > 16 || bad(h.RTTsMs...) {
				return RejectSchema
			}
			for _, addr := range h.Addrs {
				if _, err := netip.ParseAddr(addr); err != nil {
					return RejectSchema
				}
			}
			if len(h.Addrs)+len(h.Masked) > 16 {
				return RejectSchema
			}
			for _, class := range h.Masked {
				if !addrClass(class) {
					return RejectSchema
				}
			}
		}
	case r.NTP != nil:
		if bad(r.NTP.OffsetMs, r.NTP.DelayMs, r.NTP.RootDelayMs, r.NTP.RootDispMs) || r.NTP.Stratum < 0 || r.NTP.Stratum > 255 {
			return RejectSchema
		}
	case r.QUIC != nil:
		if bad(r.QUIC.HandshakeMs, r.QUIC.H3TTFBMs, r.QUIC.H3TotalMs) || r.QUIC.HandshakeMs < 0 {
			return RejectSchema
		}
	case r.Throughput != nil:
		if !validThroughput(r.Throughput) {
			return RejectSchema
		}
	}
	return ""
}

// throughputMaxMbps is the fastest rate a result may claim, 100 Gbit/s.
const throughputMaxMbps = 100_000

// validThroughput checks a throughput detail against the protocol bounds and
// itself: the rate must follow from bytes and transfer time, as the agent
// computes it, so a result cannot claim a speed its own numbers deny.
func validThroughput(t *protocol.ThroughputResult) bool {
	if t.Direction != "download" && t.Direction != "upload" {
		return false
	}
	if !slices.Contains([]string{"", "1.1", "2"}, t.HTTPVersion) ||
		!slices.Contains([]string{"", "bytes", "time", "complete"}, t.LimitedBy) ||
		!slices.Contains([]string{"", "dns", "connect", "tls", "hello", "transfer"}, t.FailedPhase) {
		return false
	}
	if t.Streams < 0 || t.Streams > protocol.ThroughputMaxStreams || t.Bytes < 0 || t.Bytes > protocol.ThroughputMaxBytes {
		return false
	}
	if bad(t.TransferMs, t.Mbps, t.TTFBMs, t.ConnectMs, t.TLSMs) || t.TransferMs < 0 || t.Mbps < 0 || t.TTFBMs < 0 || t.ConnectMs < 0 || t.TLSMs < 0 {
		return false
	}
	if t.TransferMs > float64(protocol.ThroughputMaxSec+15)*1000 || t.Mbps > throughputMaxMbps {
		return false
	}
	if t.TCPRetransmits != nil && *t.TCPRetransmits < 0 {
		return false
	}
	if t.TransferMs > 0 {
		want := float64(t.Bytes) * 8 / t.TransferMs / 1000
		if math.Abs(t.Mbps-want) > 0.01+want/100 {
			return false
		}
	} else if t.Mbps != 0 {
		return false
	}
	return true
}

func bad(values ...float64) bool {
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 1e9 {
			return true
		}
	}
	return false
}

// addrClass accepts the class name of a masked traceroute hop, such as
// "private" or "cgnat": lower-case letters, digits and underscores.
func addrClass(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// sanitizeResult trims free-text fields to their documented bounds.
func sanitizeResult(r *protocol.Result) {
	r.ErrorDetail = clip(r.ErrorDetail, 200)
	r.ErrorClass = protocol.ErrorClass(clip(string(r.ErrorClass), 48))
	if d := r.DNS; d != nil {
		if len(d.Answers) > 16 {
			d.Answers = d.Answers[:16]
		}
		for i := range d.Answers {
			d.Answers[i] = clip(d.Answers[i], 255)
		}
		d.QName, d.QType, d.RCode = clip(d.QName, 255), clip(d.QType, 16), clip(d.RCode, 16)
		d.Transport, d.Server, d.NSID = clip(d.Transport, 8), clip(d.Server, 255), clip(d.NSID, 128)
	}
	if h := r.HTTP; h != nil {
		h.URL, h.Method, h.HTTPVersion = clip(h.URL, 512), clip(h.Method, 8), clip(h.HTTPVersion, 8)
		h.TLSVersion, h.ALPN, h.FailedPhase = clip(h.TLSVersion, 16), clip(h.ALPN, 32), clip(h.FailedPhase, 16)
	}
	if t := r.TLS; t != nil {
		t.ServerName, t.Version, t.CipherSuite = clip(t.ServerName, 255), clip(t.Version, 16), clip(t.CipherSuite, 64)
		t.ALPN, t.Issuer, t.Subject = clip(t.ALPN, 32), clip(t.Issuer, 255), clip(t.Subject, 255)
		t.LeafFingerprint, t.KeyType = clip(t.LeafFingerprint, 64), clip(t.KeyType, 32)
	}
	if t := r.Traceroute; t != nil {
		t.Method, t.PathHash = clip(t.Method, 8), clip(t.PathHash, 64)
		for i := range t.Hops {
			t.Hops[i].ICMPErr = clip(t.Hops[i].ICMPErr, 32)
		}
	}
	if p := r.Ping; p != nil {
		p.Method = clip(p.Method, 16)
	}
	if q := r.QUIC; q != nil {
		q.QUICVersion, q.ALPN = clip(q.QUICVersion, 16), clip(q.ALPN, 32)
	}
	if n := r.NTP; n != nil {
		n.ReferenceID = clip(n.ReferenceID, 32)
	}
}
