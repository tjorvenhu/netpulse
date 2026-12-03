package scenario

import (
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
)

// ASPathHash is the value written to traceroutes.as_path_hash for a path.
func ASPathHash(path []uint32) string {
	h := sha1.New()
	var b [4]byte
	for _, asn := range path {
		binary.BigEndian.PutUint32(b[:], asn)
		h.Write(b[:])
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// DefaultPath is the stable AS path of a pair: node ASN, one of the two
// transit networks (fixed per pair), target ASN.
func (w *World) DefaultPath(n *Node, t *Target, ipVersion uint8) []uint32 {
	transit := TransitASNs[hashParts(w.RandSeed, []byte("transit"), n.ID[:], t.ID[:], []byte{ipVersion})%uint64(len(TransitASNs))]
	return []uint32{n.ASN, transit, t.ASN}
}

const tracerouteInsert = `INSERT INTO traceroutes (
	result_id, node_id, target_id, task_id, job_id, started_at, received_at, ip_version, method,
	reached, hop_count, path_hash, as_path, as_path_hash, node_country, node_asn, target_category)`

// WriteTraceroutes inserts one traceroute per node, target and IP version
// every interval with started_at in [from, to) and returns the number of
// rows. path gives the AS path of a pair at a time. A nil function or a nil
// result means DefaultPath. only restricts the pairs (nil: all).
func (w *World) WriteTraceroutes(ctx context.Context, conn driver.Conn, from, to time.Time, interval time.Duration, jobID uuid.UUID,
	path func(n *Node, t *Target, ipVersion uint8, at time.Time) []uint32, only ...Selector) (int, error) {
	if interval < time.Millisecond {
		return 0, fmt.Errorf("scenario: traceroute interval %s is too short", interval)
	}
	fromMs, toMs := from.UnixMilli(), to.UnixMilli()
	if toMs <= fromMs {
		return 0, nil
	}
	var filters []*staticMatch
	for i := range only {
		filters = append(filters, compile(&only[i]))
	}
	intervalMs := interval.Milliseconds()

	type trPair struct {
		node      *Node
		target    *Target
		ipVersion uint8
		key       uint64
		phaseMs   int64
		taskID    uuid.UUID
		def       []uint32
	}
	var pairs []trPair
	for ni := range w.Nodes {
		n := &w.Nodes[ni]
		for ti := range w.Targets {
			t := &w.Targets[ti]
			for _, ipVersion := range []uint8{4, 6} {
				if ipVersion == 6 && !(n.HasIPv6 && t.IPv6) {
					continue
				}
				ok := true
				for _, f := range filters {
					if !f.pair(n, t, "traceroute", ipVersion) {
						ok = false
					}
				}
				if !ok {
					continue
				}
				base := hashParts(w.RandSeed, []byte("traceroute"), n.ID[:], t.ID[:], []byte{ipVersion})
				pairs = append(pairs, trPair{
					node: n, target: t, ipVersion: ipVersion,
					key:     mix(base ^ hashParts(w.RandSeed, jobID[:])),
					phaseMs: int64(mix(base+1) % uint64(intervalMs)),
					taskID:  uuidFrom(mix(base+2), mix(base+3)),
					def:     w.DefaultPath(n, t, ipVersion),
				})
			}
		}
	}

	var batch driver.Batch
	pending, total := 0, 0
	send := func() error {
		if batch == nil {
			return nil
		}
		err := batch.Send()
		batch, pending = nil, 0
		if err != nil {
			return fmt.Errorf("scenario: send traceroutes: %w", err)
		}
		return nil
	}
	for slot := floorDiv(fromMs, intervalMs) - 1; slot <= floorDiv(toMs, intervalMs); slot++ {
		for i := range pairs {
			p := &pairs[i]
			ms := slot*intervalMs + p.phaseMs
			if ms < fromMs || ms >= toMs {
				continue
			}
			inTime := true
			for _, f := range filters {
				if !f.at(ms) {
					inTime = false
				}
			}
			if !inTime {
				continue
			}
			at := time.UnixMilli(ms).UTC()
			asPath := p.def
			if path != nil {
				if custom := path(p.node, p.target, p.ipVersion, at); custom != nil {
					asPath = custom
				}
			}
			if batch == nil {
				var err error
				if batch, err = conn.PrepareBatch(ctx, tracerouteInsert); err != nil {
					return total, fmt.Errorf("scenario: prepare traceroutes: %w", err)
				}
			}
			rk := mix(p.key + uint64(ms))
			asHash := ASPathHash(asPath)
			if err := batch.Append(
				uuidFrom(mix(rk+1), mix(rk+2)), p.node.ID, p.target.ID, p.taskID, jobID,
				at, at.Add(time.Duration(5000+mix(rk+3)%15001)*time.Millisecond), p.ipVersion, "icmp",
				uint8(1), uint8(len(asPath)+2), asHash+"-"+shortHash(w.RandSeed, "hops:"+p.node.Name), asPath, asHash,
				p.node.Country, p.node.ASN, p.target.Category,
			); err != nil {
				_ = batch.Abort()
				return total, fmt.Errorf("scenario: append traceroute: %w", err)
			}
			pending++
			total++
			if pending >= batchRows {
				if err := send(); err != nil {
					return total, err
				}
			}
		}
	}
	return total, send()
}
