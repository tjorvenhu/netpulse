package ingest

import (
	"context"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// TestMeasureDedupCost measures what the durable check of late results
// costs: the ClickHouse lookup against a filled measurements table and the
// claims in the seen-set. It writes millions of rows and runs only with
// NETPULSE_TEST_MEASURE=1. The numbers are in docs/architecture/scalability.md.
func TestMeasureDedupCost(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_MEASURE") != "1" {
		t.Skip("set NETPULSE_TEST_MEASURE=1 to measure")
	}
	rows, _ := strconv.Atoi(os.Getenv("NETPULSE_TEST_MEASURE_ROWS"))
	if rows <= 0 {
		rows = 5_000_000
	}
	ch := testdb.ClickHouse(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	const span = 22 * time.Hour

	// rows results of 2000 nodes on 500 targets, spread evenly over the
	// last 22 hours, inserted in the order of arrival.
	start := time.Now()
	step := span.Milliseconds() / int64(rows)
	const chunk = 500_000 // the materialized views make one big insert slower than the query timeout
	for off := 0; off < rows; off += chunk {
		if err := ch.Exec(ctx, `INSERT INTO measurements (result_id, node_id, target_id, type, started_at, received_at)
			SELECT generateUUIDv4(number),
			       toUUID(concat('00000000-0000-4000-8000-', leftPad(toString(number % 2000), 12, '0'))),
			       toUUID(concat('00000000-0000-4000-9000-', leftPad(toString(intDiv(number, 7) % 500), 12, '0'))),
			       'ping',
			       fromUnixTimestamp64Milli(toInt64(? - number * ?), 'UTC'),
			       fromUnixTimestamp64Milli(toInt64(? - number * ?), 'UTC')
			FROM numbers(?, ?)`,
			now.UnixMilli(), step, now.UnixMilli(), step, off, min(chunk, rows-off)); err != nil {
			t.Fatal(err)
		}
	}
	if err := ch.Exec(ctx, `OPTIMIZE TABLE measurements FINAL`); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d rows inserted and merged in %s", rows, time.Since(start).Round(time.Millisecond))

	w := &Worker{d: Deps{ClickHouse: ch, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, m: newWorkerMetrics()}

	// A batch of late results: half already stored, half new, from one hour
	// (an agent that sends its queue again) or from the whole day.
	sample := func(window time.Duration) (rs []*row, from, to time.Time) {
		from, to = now.Add(-2*time.Hour-window), now.Add(-2*time.Hour)
		q, err := ch.Query(ctx, `SELECT node_id, result_id, started_at FROM measurements
			WHERE started_at >= fromUnixTimestamp64Milli(?, 'UTC') AND started_at <= fromUnixTimestamp64Milli(?, 'UTC') ORDER BY rand() LIMIT ?`,
			from.UnixMilli(), to.UnixMilli(), lookupChunk/2)
		if err != nil {
			t.Fatal(err)
		}
		for q.Next() {
			r := &row{}
			if err := q.Scan(&r.nodeID, &r.resultID, &r.startedAt); err != nil {
				t.Fatal(err)
			}
			rs = append(rs, r)
		}
		q.Close()
		for len(rs) < lookupChunk {
			rs = append(rs, &row{nodeID: uuid.New(), resultID: uuid.New(), startedAt: from.Add(time.Duration(len(rs)) * time.Second)})
		}
		return rs, from, to
	}
	for _, c := range []struct {
		name   string
		window time.Duration
	}{{"one hour", time.Hour}, {"one day", span - 2*time.Hour}} {
		rs, from, to := sample(c.window)
		ids := make([]uuid.UUID, len(rs))
		for i, r := range rs {
			ids[i] = r.resultID
		}
		var took []time.Duration
		for range 7 {
			s := time.Now()
			found, err := w.storedResults(ctx, ids, from, to)
			took = append(took, time.Since(s))
			if err != nil {
				t.Fatal(err)
			}
			if len(found) != lookupChunk/2 {
				t.Fatalf("%s: found %d of %d stored results", c.name, len(found), lookupChunk/2)
			}
		}
		slices.Sort(took)
		t.Logf("lookup of %d IDs over %s: median %s, max %s", len(ids), c.name, took[len(took)/2].Round(time.Millisecond), took[len(took)-1].Round(time.Millisecond))
	}

	// Claims in the seen-set, one after the other as the worker makes them.
	url, prefix := testdb.NATS(t)
	b, err := bus.Connect(bus.Options{URL: url, Prefix: prefix, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		b.DeleteStores(c)
		b.Close()
	})
	seen, err := b.Store(ctx, bus.BucketResultsSeen, bus.StoreOptions{TTL: SeenTTL, MaxBytes: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	const claims = 5000
	s := time.Now()
	for i := range claims {
		r := &row{nodeID: uuid.New(), resultID: uuid.New()}
		if won, _, err := seen.Claim(ctx, seenKey(r), []byte(strconv.Itoa(1_000_000+i))); err != nil || !won {
			t.Fatalf("claim %d: %v %v", i, won, err)
		}
	}
	perClaim := time.Since(s) / claims
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	info, err := js.Stream(ctx, "KV_"+b.StreamName(bus.BucketResultsSeen))
	if err != nil {
		t.Fatal(err)
	}
	st := info.CachedInfo().State
	t.Logf("%d claims one after the other: %s each, %d bytes per key on disk", claims, perClaim.Round(time.Microsecond), st.Bytes/st.Msgs)

	// The whole check for one batch of late results, as the worker runs it.
	w.d.Seen = seen
	w.cfg.DedupWindow = 10 * time.Minute
	for _, c := range []struct {
		name   string
		window time.Duration
	}{{"one hour", time.Hour}, {"one day", span - 2*time.Hour}} {
		rs, _, _ := sample(c.window)
		items := make([]*item, len(rs))
		for i, r := range rs {
			items[i] = &item{seq: uint64(i + 1), delivered: 1, rows: []*row{r}}
		}
		s := time.Now()
		w.dropLateDuplicates(ctx, items, now)
		took := time.Since(s)
		kept := 0
		for _, it := range items {
			kept += len(it.rows)
		}
		if kept != lookupChunk/2 {
			t.Fatalf("%s: kept %d of %d", c.name, kept, lookupChunk)
		}
		t.Logf("check of a batch of %d late results over %s (lookup and %d claims): %s", len(items), c.name, kept, took.Round(time.Millisecond))
	}
}
