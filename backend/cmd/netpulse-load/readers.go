package main

import (
	"bufio"
	"context"
	"io"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"
)

// readerPaths are the public pages a visitor's browser asks for: the overview
// with its globe, the incident list, the status page, the service list. The
// server caches each for 5 to 30 seconds.
var readerPaths = []string{
	"/api/v1/overview",
	"/api/v1/globe",
	"/api/v1/incidents",
	"/api/v1/status",
	"/api/v1/services",
	"/api/v1/countries",
}

// readerPrefix holds the X-Forwarded-For addresses of readers and streams,
// apart from the agents' prefix. Each reader is its own visitor, so the
// per-address limit of the public API applies per reader, as on a real site.
var readerPrefix = netip.MustParsePrefix("198.19.0.0/16")

type readerStats struct {
	sseOpen, sseEvents, sseBytes, sseDrops atomic.Int64
	sseMaxOpen                             atomic.Int64
}

func readerClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: newTransport()}
}

func reader(ctx context.Context, o options, i int, rec *recorder, ph *phase, _ *readerStats) {
	hc := readerClient()
	xff := xffAddr(readerPrefix, i).String()
	n := i
	for ctx.Err() == nil {
		path := readerPaths[n%len(readerPaths)]
		n++
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.URL+path, nil)
		if err != nil {
			return
		}
		req.Header.Set("X-Forwarded-For", xff)
		req.Header.Set("Accept", "application/json")
		start := time.Now()
		resp, err := hc.Do(req)
		status := 0
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			status = resp.StatusCode
		}
		if ctx.Err() != nil {
			return
		}
		rec.observe("public "+path, time.Since(start), status, ph.recording.Load())
		// Jitter keeps the readers from falling into step: in step, all of
		// them wait for the same cache refill and the latencies show the
		// build time instead of what a visitor sees.
		if !sleep(ctx, time.Duration(float64(o.ReaderPause)*(0.5+rand.Float64()))) {
			return
		}
	}
}

// stream holds one event stream open, like a browser tab with the globe. It
// reconnects after the retry hint when the server drops it.
func stream(ctx context.Context, o options, i int, rec *recorder, ph *phase, st *readerStats) {
	hc := &http.Client{Transport: newTransport()} // no timeout: the stream is long-lived
	xff := xffAddr(readerPrefix, 30000+i).String()
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.URL+"/api/v1/stream", nil)
		if err != nil {
			return
		}
		req.Header.Set("X-Forwarded-For", xff)
		req.Header.Set("Accept", "text/event-stream")
		start := time.Now()
		resp, err := hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			rec.observe("sse connect", time.Since(start), 0, ph.recording.Load())
			sleep(ctx, 5*time.Second)
			continue
		}
		rec.observe("sse connect", time.Since(start), resp.StatusCode, ph.recording.Load())
		if resp.StatusCode != http.StatusOK {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			sleep(ctx, 5*time.Second)
			continue
		}
		open := st.sseOpen.Add(1)
		for {
			m := st.sseMaxOpen.Load()
			if open <= m || st.sseMaxOpen.CompareAndSwap(m, open) {
				break
			}
		}
		retry := 15 * time.Second
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			if ph.recording.Load() {
				st.sseBytes.Add(int64(len(line) + 1))
				if strings.HasPrefix(line, "event:") {
					st.sseEvents.Add(1)
				}
			}
			if v, ok := strings.CutPrefix(line, "retry:"); ok {
				if d, err := time.ParseDuration(strings.TrimSpace(v) + "ms"); err == nil && d > 0 {
					retry = d
				}
			}
		}
		resp.Body.Close()
		st.sseOpen.Add(-1)
		if ctx.Err() != nil {
			return
		}
		if ph.recording.Load() {
			st.sseDrops.Add(1)
		}
		sleep(ctx, retry)
	}
}
