package queue

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func result(i int) []byte { return []byte(fmt.Sprintf(`{"id":"r-%06d"}`, i)) }

func open(t *testing.T, o Options) *Queue {
	t.Helper()
	q, err := Open(o)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return q
}

func push(t *testing.T, q *Queue, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		if err := q.Push(result(i)); err != nil {
			t.Fatalf("Push(%d): %v", i, err)
		}
	}
}

// drain acknowledges everything and returns the results in upload order.
func drain(q *Queue, maxResults int) []string {
	var out []string
	for {
		b := q.Next(maxResults, 1<<30)
		if b == nil {
			return out
		}
		for _, r := range b.Results {
			out = append(out, string(r))
		}
		q.Ack(b)
	}
}

func wantSequence(t *testing.T, got []string, from, to int) {
	t.Helper()
	if len(got) != to-from {
		t.Fatalf("got %d results, want %d (%d..%d)", len(got), to-from, from, to)
	}
	for i, g := range got {
		if g != string(result(from+i)) {
			t.Fatalf("result %d = %s, want %s", i, g, result(from+i))
		}
	}
}

func segmentFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestMemoryOnlyFIFO(t *testing.T) {
	q := open(t, Options{MaxResults: 100})
	if q.Next(10, 1<<20) != nil {
		t.Fatal("empty queue returned a batch")
	}
	push(t, q, 0, 25)
	if q.Len() != 25 {
		t.Fatalf("Len = %d", q.Len())
	}
	b := q.Next(10, 1<<20)
	if len(b.Results) != 10 {
		t.Fatalf("batch of %d, want 10", len(b.Results))
	}
	// Not acknowledged (upload failed): the same results come again.
	again := q.Next(10, 1<<20)
	if len(again.Results) != 10 || string(again.Results[0]) != string(result(0)) || q.Len() != 25 {
		t.Fatal("an unacknowledged batch was not handed out again")
	}
	// Results that arrive while a batch is in flight stay queued.
	push(t, q, 25, 30)
	q.Ack(again)
	q.Ack(again) // a second ack is harmless
	q.Ack(nil)
	if q.Len() != 20 {
		t.Fatalf("Len after ack = %d, want 20", q.Len())
	}
	wantSequence(t, drain(q, 7), 10, 30)
	if q.Len() != 0 || q.Bytes() != 0 || q.Dropped() != 0 {
		t.Errorf("after drain: len=%d bytes=%d dropped=%d", q.Len(), q.Bytes(), q.Dropped())
	}
}

func TestByteLimitOfABatch(t *testing.T) {
	q := open(t, Options{MaxResults: 100})
	push(t, q, 0, 10)
	one := int64(len(result(0)))
	if b := q.Next(100, 3*one); len(b.Results) != 3 {
		t.Errorf("batch of %d, want 3", len(b.Results))
	}
	// A single result always goes out, whatever the byte limit.
	if b := q.Next(100, 1); len(b.Results) != 1 {
		t.Errorf("batch of %d, want 1", len(b.Results))
	}
}

func TestSpillKeepsOrderAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	o := Options{Dir: dir, MaxResults: 10000, MemResults: 50, SegmentResults: 20}
	q := open(t, o)
	push(t, q, 0, 230)
	if q.Len() != 230 {
		t.Fatalf("Len = %d", q.Len())
	}
	files := segmentFiles(t, dir)
	if len(files) == 0 {
		t.Fatal("nothing was spilled to disk")
	}
	if len(q.mem) > o.MemResults {
		t.Errorf("%d results in memory, bound is %d", len(q.mem), o.MemResults)
	}
	// Results that are only in memory are lost with the process unless
	// they are flushed: this is what shutdown and a failed upload do.
	if err := q.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(q.mem) != 0 {
		t.Errorf("%d results left in memory after Flush", len(q.mem))
	}

	// "Restart": a new queue on the same directory.
	q2 := open(t, o)
	if q2.Len() != 230 {
		t.Fatalf("after restart Len = %d, want 230", q2.Len())
	}
	push(t, q2, 230, 260)
	b := q2.Next(45, 1<<30)
	if len(b.Results) == 0 || len(b.Results) > 45+o.SegmentResults {
		t.Fatalf("batch of %d", len(b.Results))
	}
	// Unacknowledged again after another restart.
	q2.Flush()
	q3 := open(t, o)
	wantSequence(t, drain(q3, 45), 0, 260)
	if left := segmentFiles(t, dir); len(left) != 0 {
		t.Errorf("files left after everything was acknowledged: %v", left)
	}
	if q3.Dropped() != 0 {
		t.Errorf("dropped = %d", q3.Dropped())
	}
}

func TestDropOldestWhenFull(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		q := open(t, Options{MaxResults: 10})
		push(t, q, 0, 25)
		if q.Len() != 10 || q.Dropped() != 15 {
			t.Fatalf("len=%d dropped=%d, want 10 and 15", q.Len(), q.Dropped())
		}
		wantSequence(t, drain(q, 100), 15, 25)
	})
	t.Run("disk", func(t *testing.T) {
		dir := t.TempDir()
		q := open(t, Options{Dir: dir, MaxResults: 100, MemResults: 20, SegmentResults: 10})
		push(t, q, 0, 500)
		if q.Len() > 100 || q.Len() < 80 {
			t.Fatalf("Len = %d, want at most 100 and close to it", q.Len())
		}
		if int(q.Dropped())+q.Len() != 500 {
			t.Fatalf("dropped %d + len %d != 500", q.Dropped(), q.Len())
		}
		got := drain(q, 50)
		// What is left is the newest part, in order, without gaps.
		wantSequence(t, got, 500-len(got), 500)
	})
	t.Run("bytes", func(t *testing.T) {
		one := int64(len(result(0)))
		q := open(t, Options{MaxResults: 1000, MaxBytes: 10 * one})
		push(t, q, 0, 30)
		if q.Len() != 10 || q.Bytes() != 10*one || q.Dropped() != 20 {
			t.Fatalf("len=%d bytes=%d dropped=%d", q.Len(), q.Bytes(), q.Dropped())
		}
	})
	t.Run("in flight batch dropped", func(t *testing.T) {
		q := open(t, Options{MaxResults: 10})
		push(t, q, 0, 10)
		b := q.Next(5, 1<<20)
		push(t, q, 10, 30) // pushes the in-flight results out
		q.Ack(b)
		wantSequence(t, drain(q, 100), 20, 30)
	})
	t.Run("lower limit at restart", func(t *testing.T) {
		dir := t.TempDir()
		q := open(t, Options{Dir: dir, MaxResults: 1000, MemResults: 10, SegmentResults: 10})
		push(t, q, 0, 200)
		q.Flush()
		q2 := open(t, Options{Dir: dir, MaxResults: 50, MemResults: 10, SegmentResults: 10})
		if q2.Len() != 50 || q2.Dropped() != 150 {
			t.Fatalf("len=%d dropped=%d", q2.Len(), q2.Dropped())
		}
		wantSequence(t, drain(q2, 100), 150, 200)
	})
}

func TestOversizedAndEmptyResultsAreRefused(t *testing.T) {
	q := open(t, Options{MaxResults: 10})
	if err := q.Push(make([]byte, MaxResultBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversized: %v", err)
	}
	if err := q.Push(nil); err == nil {
		t.Error("empty result accepted")
	}
	if q.Len() != 0 || q.Dropped() != 2 {
		t.Errorf("len=%d dropped=%d", q.Len(), q.Dropped())
	}
}

func TestDamagedSegmentsAreDroppedAndCounted(t *testing.T) {
	dir := t.TempDir()
	o := Options{Dir: dir, MaxResults: 1000, MemResults: 10, SegmentResults: 10}
	q := open(t, o)
	push(t, q, 0, 30)
	q.Flush()
	files := segmentFiles(t, dir)
	if len(files) != 3 {
		t.Fatalf("segments: %v", files)
	}
	// First segment: garbage. Second: valid gzip of another segment with
	// fewer results than its name claims is simulated by truncation.
	if err := os.WriteFile(filepath.Join(dir, files[0]), []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, files[1]))
	if err := os.WriteFile(filepath.Join(dir, files[1]), data[:len(data)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	// Leftovers of an interrupted write and foreign files are not results.
	os.WriteFile(filepath.Join(dir, "."+files[2]+".tmp-123"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(dir, "seg-abc.jsonl.gz"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600)

	q2 := open(t, o)
	if q2.Len() != 30 {
		t.Fatalf("Len = %d", q2.Len())
	}
	wantSequence(t, drain(q2, 100), 20, 30)
	if q2.Dropped() != 20 || q2.Len() != 0 {
		t.Errorf("dropped=%d len=%d, want 20 and 0", q2.Dropped(), q2.Len())
	}
	for _, f := range segmentFiles(t, dir) {
		if strings.Contains(f, ".tmp-") || (strings.HasPrefix(f, "seg-0") && strings.HasSuffix(f, segSuffix)) {
			t.Errorf("file left behind: %s", f)
		}
	}
}

func TestDiskFailureKeepsResultsInBoundedMemory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "queue")
	o := Options{Dir: dir, MaxResults: 10000, MemResults: 10, SegmentResults: 5}
	q := open(t, o)
	// The directory disappears: every segment write fails from now on.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	push(t, q, 0, 200)
	if q.Len() != 4*o.MemResults || len(q.mem) != q.Len() {
		t.Fatalf("len=%d mem=%d, want %d in memory", q.Len(), len(q.mem), 4*o.MemResults)
	}
	if q.Dropped() != 160 {
		t.Errorf("dropped = %d, want 160", q.Dropped())
	}
	if err := q.Flush(); err == nil {
		t.Error("Flush reported success without a directory")
	}
	wantSequence(t, drain(q, 1000), 160, 200)
}

func TestSegmentNames(t *testing.T) {
	name := segmentName(42, 500, 123456)
	seg, ok := parseSegmentName(name)
	if !ok || seg.seq != 42 || seg.count != 500 || seg.bytes != 123456 {
		t.Fatalf("round trip of %s: %+v %v", name, seg, ok)
	}
	for _, bad := range []string{
		"", "seg-.jsonl.gz", "seg-1-2-3.jsonl.gz", "seg-0000000000000001-0-10.jsonl.gz",
		"seg-0000000000000001-5-0.jsonl.gz", "seg-0000000000000001-5-99999999999.jsonl.gz",
		"seg-0000000000000001-5-10.jsonl", "x-0000000000000001-5-10.jsonl.gz", "seg-0000000000000001-5-10-7.jsonl.gz",
		"seg-000000000000000a-5-10.jsonl.gz", "seg-0000000000000001--5-10.jsonl.gz",
	} {
		if _, ok := parseSegmentName(bad); ok {
			t.Errorf("parseSegmentName(%q) accepted", bad)
		}
	}
}
