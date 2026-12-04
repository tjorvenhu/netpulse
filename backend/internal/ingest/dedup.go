package ingest

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
)

// Durable deduplication of late results.
//
// JetStream drops a resent result only inside its duplicate window
// (Config.DedupWindow), and the worker remembers what it stored for a few
// minutes (recentIDs). A resend that arrives later, an agent that sends a
// batch again after an hour without acknowledgement, would be stored twice.
//
// A resend outside the window is always old: the first copy was published at
// or after the result started, the second more than one window later. So
// only late results can be such duplicates, plus redeliveries of a message
// (an acknowledgement that got lost, possibly with another worker). These
// "suspects" are checked twice before they are written:
//
//  1. ClickHouse: is the result already in measurements? The lookup reads
//     only the partitions of the suspects' days, filtered by the bloom filter
//     index on result_id.
//  2. A shared seen-set (SeenSet, a JetStream key-value bucket): the result
//     is claimed with the stream sequence of its message. Two copies that
//     are processed at the same time by different workers, so that neither
//     finds the other in ClickHouse, cannot both claim it. A redelivery of
//     the same message carries the same sequence and keeps its claim.
//
// Results that are neither late nor redelivered cost nothing extra.

// SeenSet is the shared seen-set of late results (bus.Store on
// bus.BucketResultsSeen). Keys must live at least as long as an agent may
// hold a result (the maximum result age, 24 h by default).
type SeenSet interface {
	Claim(ctx context.Context, key string, value []byte) (won bool, holder []byte, err error)
}

// SeenTTL is the lifetime of a key in the seen-set: the default maximum
// result age (ingest.max_result_age_sec, 24 h), the largest accepted clock
// lead of a result and one hour of margin.
const SeenTTL = 24*time.Hour + 2*time.Minute + time.Hour

// lookupChunk bounds the IDs of one ClickHouse lookup.
const lookupChunk = 2000

// claimParallel bounds the claims in flight. One claim is a round trip to
// JetStream; one after the other, a batch of 2000 late results would wait
// seconds.
const claimParallel = 64

// suspect reports whether a row needs the durable check.
func (w *Worker) suspect(it *item, r *row, now time.Time) bool {
	return it.delivered > 1 || now.Sub(r.startedAt) > w.cfg.DedupWindow/2
}

// dropLateDuplicates removes the rows of late results that are already
// stored or being stored. It runs before the insert. A failed ClickHouse
// lookup marks the affected messages for a retry, a failed seen-set is
// skipped (the lookup has run).
func (w *Worker) dropLateDuplicates(ctx context.Context, items []*item, now time.Time) {
	type ref struct {
		it  *item
		idx int
	}
	var suspects []ref
	var from, to time.Time
	for _, it := range items {
		if it.err != nil {
			continue
		}
		for i, r := range it.rows {
			if !w.suspect(it, r, now) {
				continue
			}
			suspects = append(suspects, ref{it, i})
			if from.IsZero() || r.startedAt.Before(from) {
				from = r.startedAt
			}
			if r.startedAt.After(to) {
				to = r.startedAt
			}
		}
	}
	if len(suspects) == 0 {
		return
	}
	w.m.late.WithLabelValues("checked").Add(float64(len(suspects)))

	drop := map[*row]bool{}
	first := map[resultKey]*row{}
	ids := make([]uuid.UUID, 0, len(suspects))
	for _, s := range suspects {
		r := s.it.rows[s.idx]
		k := resultKey{r.nodeID, r.resultID}
		if _, dup := first[k]; dup {
			drop[r] = true // the same result twice in this batch
			continue
		}
		first[k] = r
		ids = append(ids, r.resultID)
	}

	start := time.Now()
	stored, err := w.storedResults(ctx, ids, from, to)
	w.m.lookup.Observe(time.Since(start).Seconds())
	if err != nil {
		w.d.Logger.Warn("late results not checked against the measurement store, retried", "error", err, "results", len(ids))
		for _, s := range suspects {
			s.it.err, s.it.retry = &transientError{err}, true
		}
		return
	}
	for k, r := range first {
		if stored[k] {
			drop[r] = true
		}
	}

	if w.d.Seen != nil {
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, claimParallel)
		for _, s := range suspects {
			r := s.it.rows[s.idx]
			if drop[r] {
				continue
			}
			mine := []byte(strconv.FormatUint(s.it.seq, 10))
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer func() { <-sem; wg.Done() }()
				c, cancel := context.WithTimeout(ctx, 2*time.Second)
				won, holder, err := w.d.Seen.Claim(c, seenKey(r), mine)
				cancel()
				switch {
				case err != nil:
					w.m.late.WithLabelValues("unchecked").Inc()
				case !won && string(holder) != string(mine):
					mu.Lock()
					drop[r] = true
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
	}

	if len(drop) == 0 {
		return
	}
	for _, it := range items {
		kept := it.rows[:0]
		for _, r := range it.rows {
			if !drop[r] {
				kept = append(kept, r)
			}
		}
		it.rows = kept
	}
	w.m.late.WithLabelValues("duplicate").Add(float64(len(drop)))
}

// seenKey is the key of a result in the seen-set.
func seenKey(r *row) string { return bus.StoreKey(r.nodeID.String(), r.resultID.String()) }

// storedResults returns which of the results are in measurements. started_at
// bounds the partitions that are read, the bloom filter index on result_id
// the granules.
func (w *Worker) storedResults(ctx context.Context, ids []uuid.UUID, from, to time.Time) (map[resultKey]bool, error) {
	out := map[resultKey]bool{}
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for len(ids) > 0 {
		n := min(len(ids), lookupChunk)
		rows, err := w.d.ClickHouse.Query(c, `SELECT node_id, result_id FROM measurements
			WHERE started_at >= fromUnixTimestamp64Milli(?, 'UTC') AND started_at <= fromUnixTimestamp64Milli(?, 'UTC') AND result_id IN (?)`,
			from.Add(-time.Second).UnixMilli(), to.Add(time.Second).UnixMilli(), ids[:n])
		if err != nil {
			return nil, fmt.Errorf("lookup of late results: %w", err)
		}
		for rows.Next() {
			var k resultKey
			if err := rows.Scan(&k.node, &k.result); err != nil {
				rows.Close()
				return nil, fmt.Errorf("lookup of late results: %w", err)
			}
			out[k] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("lookup of late results: %w", err)
		}
		ids = ids[n:]
	}
	return out, nil
}
