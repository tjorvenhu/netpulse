package scenario

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
)

// Selector says which measurements an effect applies to. Empty fields match
// everything, set fields must all match.
type Selector struct {
	Nodes     []uuid.UUID
	ASNs      []uint32
	Countries []string
	Targets   []uuid.UUID
	Types     []string
	IPVersion uint8 // 0 both, 4, 6
	// By started_at, [From, To). A zero time is unbounded.
	From, To time.Time
}

// Effect changes the measurements its selector matches. Several effects can
// apply to one measurement: failure probabilities combine as independent
// causes, latency factors multiply, additions add, the highest loss wins and
// any Drop drops.
type Effect struct {
	Selector
	FailProbability float64 // 1 = everything fails
	// ErrorClass of the failures. Empty: dns_timeout for DNS, timeout for
	// everything else.
	ErrorClass    string
	LatencyFactor float64 // 1.8 = +80 %, 0 = unchanged
	LatencyAddMs  float64
	LossPct       float64 // loss_pct of successful pings
	Drop          bool    // write no row (node offline, ingest stopped)
	Quality       *uint8  // overrides measurements.quality
}

// Options controls Write.
type Options struct {
	// Interval is the cadence per node, target, type and IP version.
	// Default one minute. History is usually written with one hour.
	Interval      time.Duration
	NoiseFailRate float64 // default 0.005, negative for none
	LatencyJitter float64 // relative standard deviation, default 0.08, negative for none
	Effects       []Effect
	// Only restricts the rows that are written at all, for example to the
	// nodes and targets of a diagnostic job.
	Only *Selector
	// JobID marks the rows as results of a diagnostic job.
	JobID uuid.UUID
}

const (
	batchRows   = 50000
	sendWorkers = 4
)

// latencyScale relates the headline latency of a type to the round trip time.
func latencyScale(typ string) float64 {
	switch typ {
	case "tls":
		return 2
	case "http":
		return 3
	}
	return 1
}

func defaultErrorClass(typ string) string {
	if typ == "dns" {
		return "dns_timeout"
	}
	return "timeout"
}

type staticMatch struct {
	nodes     map[uuid.UUID]bool
	asns      map[uint32]bool
	countries map[string]bool
	targets   map[uuid.UUID]bool
	types     map[string]bool
	ipVersion uint8
	from, to  int64 // unix milliseconds, 0 = unbounded
}

func compile(s *Selector) *staticMatch {
	m := &staticMatch{ipVersion: s.IPVersion}
	if len(s.Nodes) > 0 {
		m.nodes = map[uuid.UUID]bool{}
		for _, id := range s.Nodes {
			m.nodes[id] = true
		}
	}
	if len(s.ASNs) > 0 {
		m.asns = map[uint32]bool{}
		for _, a := range s.ASNs {
			m.asns[a] = true
		}
	}
	if len(s.Countries) > 0 {
		m.countries = map[string]bool{}
		for _, c := range s.Countries {
			m.countries[c] = true
		}
	}
	if len(s.Targets) > 0 {
		m.targets = map[uuid.UUID]bool{}
		for _, id := range s.Targets {
			m.targets[id] = true
		}
	}
	if len(s.Types) > 0 {
		m.types = map[string]bool{}
		for _, t := range s.Types {
			m.types[t] = true
		}
	}
	if !s.From.IsZero() {
		m.from = s.From.UnixMilli()
	}
	if !s.To.IsZero() {
		m.to = s.To.UnixMilli()
	}
	return m
}

func (m *staticMatch) pair(n *Node, t *Target, typ string, ipVersion uint8) bool {
	if m.nodes != nil && !m.nodes[n.ID] {
		return false
	}
	if m.asns != nil && !m.asns[n.ASN] {
		return false
	}
	if m.countries != nil && !m.countries[n.Country] {
		return false
	}
	if m.targets != nil && !m.targets[t.ID] {
		return false
	}
	if m.types != nil && !m.types[typ] {
		return false
	}
	return m.ipVersion == 0 || m.ipVersion == ipVersion
}

func (m *staticMatch) at(ms int64) bool {
	return (m.from == 0 || ms >= m.from) && (m.to == 0 || ms < m.to)
}

type pairEffect struct {
	e *Effect
	m *staticMatch
}

type pair struct {
	node      *Node
	target    *Target
	typ       string
	ipVersion uint8
	key       uint64
	phaseMs   int64
	taskID    uuid.UUID
	baseMs    float64
	quality   uint8
	only      *staticMatch
	effects   []pairEffect
}

type measurementColumns struct {
	resultID, nodeID, targetID, taskID, jobID []uuid.UUID
	typ                                       []string
	startedAt, receivedAt                     []time.Time
	durationMs                                []float32
	success                                   []uint8
	errorClass                                []string
	ipVersion                                 []uint8
	nodeCountry, nodeContinent                []string
	nodeASN                                   []uint32
	nodeNetworkType, nodeOwnership, nodeTrust []string
	targetCategory, targetProvider            []string
	targetCountry, bucket                     []string
	quality                                   []uint8
	latencyVal, lossVal                       []float32
	latency, loss                             []*float32
	pingSent, pingReceived                    []uint8
	dnsRcode                                  []string
	httpStatus                                []uint16
}

func (c *measurementColumns) reset() {
	c.resultID, c.nodeID, c.targetID, c.taskID, c.jobID = c.resultID[:0], c.nodeID[:0], c.targetID[:0], c.taskID[:0], c.jobID[:0]
	c.typ = c.typ[:0]
	c.startedAt, c.receivedAt = c.startedAt[:0], c.receivedAt[:0]
	c.durationMs = c.durationMs[:0]
	c.success = c.success[:0]
	c.errorClass = c.errorClass[:0]
	c.ipVersion = c.ipVersion[:0]
	c.nodeCountry, c.nodeContinent = c.nodeCountry[:0], c.nodeContinent[:0]
	c.nodeASN = c.nodeASN[:0]
	c.nodeNetworkType, c.nodeOwnership, c.nodeTrust = c.nodeNetworkType[:0], c.nodeOwnership[:0], c.nodeTrust[:0]
	c.targetCategory, c.targetProvider = c.targetCategory[:0], c.targetProvider[:0]
	c.targetCountry, c.bucket = c.targetCountry[:0], c.bucket[:0]
	c.quality = c.quality[:0]
	c.latencyVal, c.lossVal = c.latencyVal[:0], c.lossVal[:0]
	c.latency, c.loss = c.latency[:0], c.loss[:0]
	c.pingSent, c.pingReceived = c.pingSent[:0], c.pingReceived[:0]
	c.dnsRcode = c.dnsRcode[:0]
	c.httpStatus = c.httpStatus[:0]
}

const measurementInsert = `INSERT INTO measurements (
	result_id, node_id, target_id, task_id, job_id, type,
	scheduled_at, started_at, received_at, duration_ms, success, error_class, ip_version,
	node_country, node_continent, node_asn, node_network_type, node_ownership, node_trust,
	target_category, target_provider, target_country, bucket, quality,
	latency_ms, loss_pct, ping_sent, ping_received, dns_rcode, http_status)`

func (c *measurementColumns) send(ctx context.Context, conn driver.Conn) error {
	if len(c.resultID) == 0 {
		return nil
	}
	batch, err := conn.PrepareBatch(ctx, measurementInsert)
	if err != nil {
		return fmt.Errorf("scenario: prepare measurements: %w", err)
	}
	cols := []any{
		c.resultID, c.nodeID, c.targetID, c.taskID, c.jobID, c.typ,
		c.startedAt, c.startedAt, c.receivedAt, c.durationMs, c.success, c.errorClass, c.ipVersion,
		c.nodeCountry, c.nodeContinent, c.nodeASN, c.nodeNetworkType, c.nodeOwnership, c.nodeTrust,
		c.targetCategory, c.targetProvider, c.targetCountry, c.bucket, c.quality,
		c.latency, c.loss, c.pingSent, c.pingReceived, c.dnsRcode, c.httpStatus,
	}
	for i, col := range cols {
		if err := batch.Column(i).Append(col); err != nil {
			_ = batch.Abort()
			return fmt.Errorf("scenario: append measurements column %d: %w", i, err)
		}
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("scenario: send measurements: %w", err)
	}
	return nil
}

func newMeasurementColumns() *measurementColumns {
	// Capacity fixed up front: the Nullable columns hold pointers into
	// latencyVal and lossVal, which therefore must never grow.
	return &measurementColumns{
		latencyVal: make([]float32, 0, batchRows),
		lossVal:    make([]float32, 0, batchRows),
	}
}

// sender inserts full column sets on a few connections at once. ClickHouse
// spends most of an insert in the materialized views, so parallel blocks
// shorten a history write considerably.
type sender struct {
	work chan *measurementColumns
	free chan *measurementColumns
	wg   sync.WaitGroup
	mu   sync.Mutex
	err  error
}

func newSender(ctx context.Context, conn driver.Conn) *sender {
	s := &sender{
		work: make(chan *measurementColumns),
		free: make(chan *measurementColumns, sendWorkers+1),
	}
	for i := 0; i < sendWorkers+1; i++ {
		s.free <- newMeasurementColumns()
	}
	for i := 0; i < sendWorkers; i++ {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			for c := range s.work {
				if s.failed() == nil {
					if err := c.send(ctx, conn); err != nil {
						s.mu.Lock()
						if s.err == nil {
							s.err = err
						}
						s.mu.Unlock()
					}
				}
				c.reset()
				s.free <- c
			}
		}()
	}
	return s
}

func (s *sender) failed() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// swap hands a full column set to the workers and returns an empty one.
func (s *sender) swap(c *measurementColumns) *measurementColumns {
	s.work <- c
	return <-s.free
}

func (s *sender) close(last *measurementColumns) error {
	s.work <- last
	close(s.work)
	s.wg.Wait()
	return s.failed()
}

func (w *World) pairs(o *Options) []pair {
	var only *staticMatch
	if o.Only != nil {
		only = compile(o.Only)
	}
	compiled := make([]*staticMatch, len(o.Effects))
	for i := range o.Effects {
		compiled[i] = compile(&o.Effects[i].Selector)
	}
	intervalMs := o.Interval.Milliseconds()
	var out []pair
	for ni := range w.Nodes {
		n := &w.Nodes[ni]
		for ti := range w.Targets {
			t := &w.Targets[ti]
			for _, typ := range t.Types {
				for _, ipVersion := range []uint8{4, 6} {
					if ipVersion == 6 && !(n.HasIPv6 && t.IPv6) {
						continue
					}
					if only != nil && !only.pair(n, t, typ, ipVersion) {
						continue
					}
					base := hashParts(w.RandSeed, n.ID[:], t.ID[:], []byte(typ), []byte{ipVersion})
					p := pair{
						node: n, target: t, typ: typ, ipVersion: ipVersion,
						key:     mix(base ^ hashParts(w.RandSeed, o.JobID[:])),
						phaseMs: int64(mix(base+1) % uint64(intervalMs)),
						taskID:  uuidFrom(mix(base+2), mix(base+3)),
						baseMs:  (t.BaseLatencyMs + n.LatencyOffsetMs) * latencyScale(typ),
						quality: n.Quality,
						only:    only,
					}
					if p.quality == 0 {
						p.quality = 100
					}
					for i := range o.Effects {
						if compiled[i].pair(n, t, typ, ipVersion) {
							p.effects = append(p.effects, pairEffect{e: &o.Effects[i], m: compiled[i]})
						}
					}
					out = append(out, p)
				}
			}
		}
	}
	return out
}

// Write inserts the measurements with started_at in [from, to) and returns
// the number of rows. One row per node, target, type and IP version every
// Interval (IPv6 only where node and target both have it). The time grid is
// anchored at the Unix epoch plus a stable phase per pair, so adjacent calls
// neither overlap nor leave a gap.
func (w *World) Write(ctx context.Context, conn driver.Conn, from, to time.Time, o Options) (int, error) {
	if o.Interval <= 0 {
		o.Interval = time.Minute
	}
	if o.Interval < time.Millisecond {
		return 0, fmt.Errorf("scenario: interval %s is too short", o.Interval)
	}
	switch {
	case o.NoiseFailRate == 0:
		o.NoiseFailRate = 0.005
	case o.NoiseFailRate < 0:
		o.NoiseFailRate = 0
	}
	switch {
	case o.LatencyJitter == 0:
		o.LatencyJitter = 0.08
	case o.LatencyJitter < 0:
		o.LatencyJitter = 0
	}
	fromMs, toMs := from.UnixMilli(), to.UnixMilli()
	if toMs <= fromMs {
		return 0, nil
	}
	intervalMs := o.Interval.Milliseconds()
	pairs := w.pairs(&o)
	if len(pairs) == 0 {
		return 0, nil
	}

	out := newSender(ctx, conn)
	cols := <-out.free
	total := 0

	firstSlot := floorDiv(fromMs, intervalMs) - 1
	lastSlot := floorDiv(toMs, intervalMs)
	for slot := firstSlot; slot <= lastSlot; slot++ {
		slotMs := slot * intervalMs
		for i := range pairs {
			p := &pairs[i]
			ms := slotMs + p.phaseMs
			if ms < fromMs || ms >= toMs {
				continue
			}
			if p.only != nil && !p.only.at(ms) {
				continue
			}
			if w.appendRow(cols, p, ms, &o) {
				total++
			}
			if len(cols.resultID) >= batchRows {
				cols = out.swap(cols)
			}
		}
		if out.failed() != nil {
			break
		}
	}
	if err := out.close(cols); err != nil {
		return total, err
	}
	return total, nil
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

func (w *World) appendRow(c *measurementColumns, p *pair, ms int64, o *Options) bool {
	survive := 1.0
	factor := 1.0
	addMs := 0.0
	lossPct := 0.0
	quality := p.quality
	errorClass := ""
	strongest := 0.0
	for _, pe := range p.effects {
		if !pe.m.at(ms) {
			continue
		}
		e := pe.e
		if e.Drop {
			return false
		}
		if e.FailProbability > 0 {
			survive *= 1 - math.Min(e.FailProbability, 1)
			if e.FailProbability > strongest {
				strongest = e.FailProbability
				errorClass = e.ErrorClass
			}
		}
		if e.LatencyFactor > 0 {
			factor *= e.LatencyFactor
		}
		addMs += e.LatencyAddMs
		if e.LossPct > lossPct {
			lossPct = e.LossPct
		}
		if e.Quality != nil {
			quality = *e.Quality
		}
	}

	rk := mix(p.key + uint64(ms))
	failed := false
	switch {
	case unit(mix(rk+1)) < 1-survive:
		failed = true
		if errorClass == "" {
			errorClass = defaultErrorClass(p.typ)
		}
	case unit(mix(rk+2)) < o.NoiseFailRate:
		failed = true
		errorClass = defaultErrorClass(p.typ)
	default:
		errorClass = ""
	}

	latency := p.baseMs * (1 + o.LatencyJitter*gauss(mix(rk+3), mix(rk+4)))
	if latency < 0.2*p.baseMs {
		latency = 0.2 * p.baseMs
	}
	latency = latency*factor + addMs
	if latency < 0.05 {
		latency = 0.05
	}

	started := time.UnixMilli(ms).UTC()
	c.resultID = append(c.resultID, uuidFrom(mix(rk+5), mix(rk+6)))
	c.nodeID = append(c.nodeID, p.node.ID)
	c.targetID = append(c.targetID, p.target.ID)
	c.taskID = append(c.taskID, p.taskID)
	c.jobID = append(c.jobID, o.JobID)
	c.typ = append(c.typ, p.typ)
	c.startedAt = append(c.startedAt, started)
	c.receivedAt = append(c.receivedAt, started.Add(time.Duration(5000+mix(rk+7)%15001)*time.Millisecond))
	c.ipVersion = append(c.ipVersion, p.ipVersion)
	c.nodeCountry = append(c.nodeCountry, p.node.Country)
	c.nodeContinent = append(c.nodeContinent, p.node.Continent)
	c.nodeASN = append(c.nodeASN, p.node.ASN)
	c.nodeNetworkType = append(c.nodeNetworkType, p.node.NetworkType)
	c.nodeOwnership = append(c.nodeOwnership, "platform")
	c.nodeTrust = append(c.nodeTrust, p.node.Trust)
	c.targetCategory = append(c.targetCategory, p.target.Category)
	c.targetProvider = append(c.targetProvider, p.target.ProviderSlug)
	c.targetCountry = append(c.targetCountry, "")
	c.bucket = append(c.bucket, "regional")
	c.quality = append(c.quality, quality)
	c.errorClass = append(c.errorClass, errorClass)

	i := len(c.latencyVal)
	c.latencyVal = append(c.latencyVal, float32(latency))
	c.lossVal = append(c.lossVal, 0)

	var pingSent, pingReceived uint8
	var rcode string
	var httpStatus uint16
	if failed {
		c.success = append(c.success, 0)
		c.latency = append(c.latency, nil)
		switch errorClass {
		case "timeout", "dns_timeout", "packet_loss", "no_icmp_reply":
			c.durationMs = append(c.durationMs, 5000)
		default:
			c.durationMs = append(c.durationMs, float32(latency)+1)
		}
	} else {
		c.success = append(c.success, 1)
		c.latency = append(c.latency, &c.latencyVal[i])
		c.durationMs = append(c.durationMs, float32(latency)+1)
	}
	switch p.typ {
	case "ping":
		pingSent = 5
		if failed {
			c.lossVal[i] = 100
		} else {
			c.lossVal[i] = float32(lossPct)
			pingReceived = uint8(math.Round(5 * (1 - lossPct/100)))
		}
		c.loss = append(c.loss, &c.lossVal[i])
	case "dns":
		c.loss = append(c.loss, nil)
		switch {
		case !failed:
			rcode = "NOERROR"
		case errorClass == "dns_servfail":
			rcode = "SERVFAIL"
		case errorClass == "dns_nxdomain":
			rcode = "NXDOMAIN"
		case errorClass == "dns_refused":
			rcode = "REFUSED"
		}
	case "http":
		c.loss = append(c.loss, nil)
		switch {
		case !failed:
			httpStatus = 200
		case errorClass == "http_status":
			httpStatus = 503
		}
	default:
		c.loss = append(c.loss, nil)
	}
	c.pingSent = append(c.pingSent, pingSent)
	c.pingReceived = append(c.pingReceived, pingReceived)
	c.dnsRcode = append(c.dnsRcode, rcode)
	c.httpStatus = append(c.httpStatus, httpStatus)
	return true
}
