package queue

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

// FuzzReadSegment reads a segment file of the result buffer whose content
// and name are arbitrary: what a crash, a full disk or another program can
// leave in the state directory. Whatever is read back matches the name and
// stays within the bounds. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzer on a schedule.
func FuzzReadSegment(f *testing.F) {
	gz := func(s string) []byte {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		_, _ = zw.Write([]byte(s))
		_ = zw.Close()
		return b.Bytes()
	}
	f.Add(gz(`{"id":"a"}`+"\n"+`{"id":"b"}`+"\n"), segmentName(1, 2, 22))
	f.Add(gz(`{"id":"a"}`+"\n"+`{"id":"b"}`), segmentName(7, 2, 21))
	f.Add(gz("\n\n\n"), segmentName(2, 3, 3))
	f.Add(gz(`{"id":"a"}`), segmentName(3, 2, 10))
	f.Add([]byte("not gzip"), segmentName(4, 1, 8))
	f.Add(gz(`x`)[:10], segmentName(5, 1, 1))
	f.Add(gz(`{}`), "seg-0000000000000001-1-2.jsonl.gz.tmp")
	f.Add(gz(`{}`), "seg-1-1-2.jsonl.gz")
	f.Add(gz(`{}`), "seg-0000000000000001--1-2.jsonl.gz")
	// A name that announces more results than bytes: the preallocation must
	// follow the bytes, not the announced count.
	f.Add(gz(`{}`+"\n"), segmentName(6, 1<<40, 3))

	f.Fuzz(func(t *testing.T, content []byte, name string) {
		seg, ok := parseSegmentName(name)
		if !ok {
			return
		}
		if seg.count <= 0 || int64(seg.count) > seg.bytes || seg.bytes > maxSegmentRawBytes || segmentName(seg.seq, seg.count, seg.bytes) != name {
			t.Fatalf("name %q parsed as %+v", name, seg)
		}
		path := filepath.Join(t.TempDir(), "segment")
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		results, err := readSegment(path, seg)
		if err != nil {
			return
		}
		if len(results) != seg.count {
			t.Fatalf("%d results, name says %d", len(results), seg.count)
		}
		for _, r := range results {
			if len(r) == 0 || len(r) > MaxResultBytes || bytes.IndexByte(r, '\n') >= 0 {
				t.Fatalf("result of %d bytes: %q", len(r), r)
			}
		}
	})
}
