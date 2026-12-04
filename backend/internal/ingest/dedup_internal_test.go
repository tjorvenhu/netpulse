package ingest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type memSeen struct {
	mu   sync.Mutex
	m    map[string][]byte
	fail bool
}

func (s *memSeen) Claim(_ context.Context, key string, value []byte) (bool, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return false, nil, errors.New("seen-set down")
	}
	if v, ok := s.m[key]; ok {
		return false, v, nil
	}
	s.m[key] = value
	return true, nil, nil
}

func TestDropLateDuplicates(t *testing.T) {
	ch := testdb.ClickHouse(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	seen := &memSeen{m: map[string][]byte{}}
	w := &Worker{d: Deps{ClickHouse: ch, Seen: seen, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		cfg: Config{DedupWindow: 10 * time.Minute}, m: newWorkerMetrics()}
	node := uuid.New()
	mk := func(age time.Duration) *row {
		return &row{nodeID: node, resultID: uuid.New(), startedAt: now.Add(-age)}
	}
	msg := func(seq, delivered uint64, rows ...*row) *item {
		return &item{seq: seq, delivered: delivered, rows: rows}
	}

	// A late result that ClickHouse already holds.
	stored := mk(2 * time.Hour)
	if err := ch.Exec(ctx, `INSERT INTO measurements (result_id, node_id, target_id, type, started_at, received_at) VALUES (?, ?, ?, 'ping', ?, ?)`,
		stored.resultID, node, uuid.New(), stored.startedAt, stored.startedAt); err != nil {
		t.Fatal(err)
	}
	// The same result ID from another node is another result.
	otherNode := &row{nodeID: uuid.New(), resultID: stored.resultID, startedAt: stored.startedAt}
	fresh := mk(30 * time.Second) // neither late nor redelivered: not checked
	late := mk(time.Hour)
	twice := mk(time.Hour) // the same result twice in one batch
	twiceCopy := &row{nodeID: node, resultID: twice.resultID, startedAt: twice.startedAt}

	items := []*item{msg(1, 1, stored), msg(2, 1, otherNode), msg(3, 1, fresh), msg(4, 1, late), msg(5, 1, twice), msg(6, 1, twiceCopy)}
	w.dropLateDuplicates(ctx, items, now)
	want := []int{0, 1, 1, 1, 1, 0}
	for i, it := range items {
		if it.err != nil || len(it.rows) != want[i] {
			t.Fatalf("message %d: %d rows (want %d), err %v", i+1, len(it.rows), want[i], it.err)
		}
	}
	if len(seen.m) != 3 { // otherNode, late, twice
		t.Fatalf("%d claims", len(seen.m))
	}

	// A copy of late in another message, processed by another worker while
	// the first is not in ClickHouse yet: refused by the claim.
	copyOfLate := &row{nodeID: node, resultID: late.resultID, startedAt: late.startedAt}
	// The redelivery of message 4 itself keeps its claim and is written.
	redelivered := &row{nodeID: node, resultID: late.resultID, startedAt: late.startedAt}
	items = []*item{msg(7, 1, copyOfLate)}
	w.dropLateDuplicates(ctx, items, now)
	if len(items[0].rows) != 0 {
		t.Fatal("a second copy of a claimed late result was kept")
	}
	items = []*item{msg(4, 2, redelivered)}
	w.dropLateDuplicates(ctx, items, now)
	if len(items[0].rows) != 1 {
		t.Fatal("the redelivery of the claiming message was dropped")
	}

	// A redelivered fresh result is checked too: an acknowledgement got lost.
	freshAgain := &row{nodeID: node, resultID: uuid.New(), startedAt: now.Add(-10 * time.Second)}
	items = []*item{msg(8, 3, freshAgain)}
	w.dropLateDuplicates(ctx, items, now)
	if _, ok := seen.m[seenKey(freshAgain)]; !ok || len(items[0].rows) != 1 {
		t.Fatal("a redelivered message was not claimed")
	}

	// A failing seen-set does not hold results back: ClickHouse was asked.
	seen.fail = true
	unchecked := mk(time.Hour)
	items = []*item{msg(9, 1, unchecked), msg(10, 1, &row{nodeID: node, resultID: stored.resultID, startedAt: stored.startedAt})}
	w.dropLateDuplicates(ctx, items, now)
	if len(items[0].rows) != 1 || len(items[1].rows) != 0 {
		t.Fatalf("with the seen-set down: %d and %d rows", len(items[0].rows), len(items[1].rows))
	}

	// ClickHouse unreachable: the messages with late results are retried.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	items = []*item{msg(11, 1, mk(time.Hour)), msg(12, 1, mk(time.Second))}
	w.dropLateDuplicates(cancelled, items, now)
	if items[0].err == nil || !items[0].retry || items[1].err != nil {
		t.Fatalf("lookup failure: %v %v / %v", items[0].err, items[0].retry, items[1].err)
	}
}
