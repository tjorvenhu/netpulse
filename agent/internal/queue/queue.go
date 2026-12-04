// Package queue buffers measurement results until the controller has
// acknowledged them. The newest results stay in memory; when memory fills, or
// when an upload fails, or at shutdown, the oldest are written to segment
// files in the state directory. The buffer is bounded in count and bytes:
// when it is full the oldest results are dropped and counted.
package queue

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/gzip"

	"github.com/tjorvenhu/netpulse/agent/internal/state"
)

const (
	// MaxResultBytes bounds one encoded result. Nothing a module produces
	// comes close; a larger one is a bug and is refused.
	MaxResultBytes = 256 << 10

	defaultMemResults     = 1000
	defaultMemBytes       = 2 << 20
	defaultSegmentResults = 500
	segmentBytes          = 1 << 20
	maxSegmentRawBytes    = 16 << 20
	diskRetryAfter        = 30 * time.Second

	segPrefix = "seg-"
	segSuffix = ".jsonl.gz"
)

// ErrTooLarge is returned by Push for a result above MaxResultBytes.
var ErrTooLarge = errors.New("queue: result too large")

// Options configures a Queue.
type Options struct {
	// Dir holds the segment files. Empty keeps everything in memory.
	Dir string
	// MaxResults and MaxBytes bound memory and disk together.
	MaxResults int
	MaxBytes   int64
	// MemResults and MemBytes bound the part kept in memory before the
	// oldest results are spilled to disk. Zero selects the defaults.
	MemResults int
	MemBytes   int64
	// SegmentResults is the most results written to one segment file.
	SegmentResults int
	Logger         *slog.Logger
}

type item struct {
	seq  uint64
	data []byte
}

type segment struct {
	name  string
	seq   uint64
	count int
	bytes int64
}

// Queue is the result buffer. It is safe for concurrent use.
type Queue struct {
	opts Options

	mu        sync.Mutex
	segs      []segment // oldest first; everything on disk is older than mem
	mem       []item
	memBytes  int64
	diskCount int
	diskBytes int64
	nextItem  uint64
	nextSeg   uint64
	dropped   int64
	// diskRetry holds off further writes after a failed one.
	diskRetry time.Time
}

// Batch is a set of results handed out for upload. It stays in the queue
// until Ack.
type Batch struct {
	Results [][]byte

	segs    []string
	lastSeq uint64
	fromMem bool
}

// Open reads the segments left by an earlier run.
func Open(opts Options) (*Queue, error) {
	if opts.MaxResults <= 0 {
		opts.MaxResults = 20000
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 64 << 20
	}
	if opts.MemResults <= 0 {
		opts.MemResults = defaultMemResults
	}
	if opts.MemBytes <= 0 {
		opts.MemBytes = defaultMemBytes
	}
	if opts.SegmentResults <= 0 {
		opts.SegmentResults = defaultSegmentResults
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	q := &Queue{opts: opts, nextSeg: 1}
	if opts.Dir == "" {
		return q, nil
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("queue: %w", err)
	}
	entries, err := os.ReadDir(opts.Dir)
	if err != nil {
		return nil, fmt.Errorf("queue: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if strings.Contains(name, ".tmp-") {
			os.Remove(filepath.Join(opts.Dir, name))
			continue
		}
		seg, ok := parseSegmentName(name)
		if !ok {
			continue
		}
		q.segs = append(q.segs, seg)
		q.diskCount += seg.count
		q.diskBytes += seg.bytes
		q.nextSeg = max(q.nextSeg, seg.seq+1)
	}
	sort.Slice(q.segs, func(i, j int) bool { return q.segs[i].seq < q.segs[j].seq })
	q.enforce()
	return q, nil
}

func segmentName(seq uint64, count int, raw int64) string {
	return fmt.Sprintf("%s%016d-%d-%d%s", segPrefix, seq, count, raw, segSuffix)
}

func parseSegmentName(name string) (segment, bool) {
	if !strings.HasPrefix(name, segPrefix) || !strings.HasSuffix(name, segSuffix) {
		return segment{}, false
	}
	s := segment{name: name}
	core := strings.TrimSuffix(strings.TrimPrefix(name, segPrefix), segSuffix)
	if n, err := fmt.Sscanf(core, "%d-%d-%d", &s.seq, &s.count, &s.bytes); err != nil || n != 3 {
		return segment{}, false
	}
	// Every result has at least one byte, so a name that announces more
	// results than bytes was not written by Push.
	if s.count <= 0 || s.bytes <= 0 || s.bytes > maxSegmentRawBytes || int64(s.count) > s.bytes || name != segmentName(s.seq, s.count, s.bytes) {
		return segment{}, false
	}
	return s, true
}

// Push adds one encoded result. When the buffer is full the oldest results
// make room.
func (q *Queue) Push(data []byte) error {
	if len(data) == 0 || len(data) > MaxResultBytes {
		q.mu.Lock()
		q.dropped++
		q.mu.Unlock()
		return ErrTooLarge
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.nextItem++
	q.mem = append(q.mem, item{seq: q.nextItem, data: data})
	q.memBytes += int64(len(data))
	if len(q.mem) > q.opts.MemResults || q.memBytes > q.opts.MemBytes {
		q.spill(false)
	}
	q.enforce()
	return nil
}

// spill writes the oldest results in memory to segment files: one segment, or
// all of memory when all is set.
func (q *Queue) spill(all bool) error {
	if q.opts.Dir == "" || len(q.mem) == 0 {
		return nil
	}
	if !all && time.Now().Before(q.diskRetry) {
		return nil
	}
	for len(q.mem) > 0 {
		n, raw := 0, int64(0)
		for n < len(q.mem) && n < q.opts.SegmentResults && (n == 0 || raw+int64(len(q.mem[n].data)) <= segmentBytes) {
			raw += int64(len(q.mem[n].data))
			n++
		}
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		for _, it := range q.mem[:n] {
			zw.Write(it.data)
			zw.Write([]byte{'\n'})
		}
		if err := zw.Close(); err != nil {
			return err
		}
		seg := segment{name: segmentName(q.nextSeg, n, raw), seq: q.nextSeg, count: n, bytes: raw}
		if err := state.WriteFileAtomic(filepath.Join(q.opts.Dir, seg.name), buf.Bytes(), 0o600); err != nil {
			q.diskRetry = time.Now().Add(diskRetryAfter)
			q.opts.Logger.Warn("result queue: cannot write to disk, keeping results in memory", "error", err.Error())
			return fmt.Errorf("queue: %w", err)
		}
		q.nextSeg++
		q.segs = append(q.segs, seg)
		q.diskCount += n
		q.diskBytes += raw
		q.mem = append(q.mem[:0:0], q.mem[n:]...)
		q.memBytes -= raw
		if !all {
			break
		}
	}
	return nil
}

func (q *Queue) dropOldest() {
	if len(q.segs) > 0 {
		seg := q.segs[0]
		q.removeSegment(0)
		q.dropped += int64(seg.count)
		return
	}
	q.memBytes -= int64(len(q.mem[0].data))
	q.mem[0].data = nil
	q.mem = q.mem[1:]
	q.dropped++
}

func (q *Queue) removeSegment(i int) {
	seg := q.segs[i]
	os.Remove(filepath.Join(q.opts.Dir, seg.name))
	q.segs = append(q.segs[:i], q.segs[i+1:]...)
	q.diskCount -= seg.count
	q.diskBytes -= seg.bytes
}

// enforce applies the bounds by dropping the oldest results.
func (q *Queue) enforce() {
	// Memory alone is bounded too: when the disk does not take segments,
	// the queue must not grow in RAM up to the on-disk limits.
	memCap := q.opts.MaxResults
	if q.opts.Dir != "" {
		memCap = min(memCap, 4*q.opts.MemResults)
	}
	for len(q.mem) > memCap {
		q.memBytes -= int64(len(q.mem[0].data))
		q.mem = q.mem[1:]
		q.dropped++
	}
	for q.diskCount+len(q.mem) > 0 &&
		(q.diskCount+len(q.mem) > q.opts.MaxResults || q.diskBytes+q.memBytes > q.opts.MaxBytes) {
		q.dropOldest()
	}
}

// Len returns the number of buffered results.
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.diskCount + len(q.mem)
}

// Bytes returns the encoded size of the buffered results.
func (q *Queue) Bytes() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.diskBytes + q.memBytes
}

// Dropped returns how many results were dropped since the queue was opened.
func (q *Queue) Dropped() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dropped
}

func readSegment(path string, seg segment) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out := make([][]byte, 0, min(seg.count, 4096)) // the count comes from a file name
	br := bufio.NewReaderSize(io.LimitReader(zr, maxSegmentRawBytes+int64(seg.count)+1), 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 1 {
			if line[len(line)-1] == '\n' {
				line = line[:len(line)-1]
			}
			if len(line) > MaxResultBytes {
				return nil, errors.New("result too large")
			}
			out = append(out, line)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if len(out) != seg.count {
		return nil, fmt.Errorf("holds %d results, name says %d", len(out), seg.count)
	}
	return out, nil
}

// Next returns the oldest results, at most maxResults and maxBytes (encoded
// size), or nil when the queue is empty. A segment file is handed out whole,
// so one batch can exceed maxResults by less than Options.SegmentResults.
// Until Ack the same results are returned again.
func (q *Queue) Next(maxResults int, maxBytes int64) *Batch {
	q.mu.Lock()
	defer q.mu.Unlock()
	b := &Batch{}
	var raw int64
	for i := 0; i < len(q.segs); {
		seg := q.segs[i]
		if len(b.Results) > 0 && (len(b.Results)+seg.count > maxResults || raw+seg.bytes > maxBytes) {
			break
		}
		results, err := readSegment(filepath.Join(q.opts.Dir, seg.name), seg)
		if err != nil {
			q.opts.Logger.Warn("result queue: dropping unreadable segment", "segment", seg.name, "results", seg.count, "error", err.Error())
			q.removeSegment(i)
			q.dropped += int64(seg.count)
			continue
		}
		b.Results = append(b.Results, results...)
		b.segs = append(b.segs, seg.name)
		raw += seg.bytes
		i++
	}
	if len(b.Results) > 0 {
		return b
	}
	for _, it := range q.mem {
		if len(b.Results) > 0 && (len(b.Results) >= maxResults || raw+int64(len(it.data)) > maxBytes) {
			break
		}
		b.Results = append(b.Results, it.data)
		b.lastSeq = it.seq
		raw += int64(len(it.data))
	}
	if len(b.Results) == 0 {
		return nil
	}
	b.fromMem = true
	return b
}

// Ack removes a batch: the controller has taken it, including the results it
// rejected, which it would reject again.
func (q *Queue) Ack(b *Batch) {
	if b == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, name := range b.segs {
		for i := range q.segs {
			if q.segs[i].name == name {
				q.removeSegment(i)
				break
			}
		}
	}
	if b.fromMem {
		n := 0
		for n < len(q.mem) && q.mem[n].seq <= b.lastSeq {
			q.memBytes -= int64(len(q.mem[n].data))
			n++
		}
		q.mem = append(q.mem[:0:0], q.mem[n:]...)
	}
}

// DiskUsage counts what lies in a queue directory without opening the queue,
// for commands that report on an agent that may be running.
func DiskUsage(dir string) (segments, results int, rawBytes int64, err error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, 0, nil
	}
	if err != nil {
		return 0, 0, 0, fmt.Errorf("queue: %w", err)
	}
	for _, e := range entries {
		if seg, ok := parseSegmentName(e.Name()); ok {
			segments++
			results += seg.count
			rawBytes += seg.bytes
		}
	}
	return segments, results, rawBytes, nil
}

// Flush writes everything that is in memory to disk, so that it survives a
// restart. Called when an upload fails and at shutdown.
func (q *Queue) Flush() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	err := q.spill(true)
	q.enforce()
	return err
}
