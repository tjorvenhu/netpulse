package main

import (
	"bytes"
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestFootprint measures what the agent costs. It builds the real binary,
// runs it as a separate process against the fake controller with a plan of
// 100 tasks against targets on loopback, and reports the CPU time and memory
// of that process. The numbers in agent/README.md come from this test.
//
//	NETPULSE_BENCH=1 NETPULSE_BENCH_DURATION=3m go test -run TestFootprint -v -timeout 15m ./cmd/netpulse-agent/
func TestFootprint(t *testing.T) {
	if os.Getenv("NETPULSE_BENCH") != "1" {
		t.Skip("set NETPULSE_BENCH=1 to run the footprint measurement (takes minutes)")
	}
	duration := 3 * time.Minute
	if s := os.Getenv("NETPULSE_BENCH_DURATION"); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil {
			t.Fatalf("NETPULSE_BENCH_DURATION: %v", err)
		}
		duration = d
	}
	profile := os.Getenv("NETPULSE_BENCH_PROFILE")
	if profile == "" {
		profile = "balanced"
	}

	bin := filepath.Join(t.TempDir(), "netpulse-agent")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-tags", "netpulse_testhooks", "-trimpath", "-ldflags", "-s -w -X main.version=bench", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	binInfo, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}

	// Targets on loopback: a TCP listener, an HTTP server with a 16 KiB
	// answer and a TLS server. Ping goes to 127.0.0.1 itself.
	body := bytes.Repeat([]byte("netpulse "), 16<<10/9)
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) })
	tcpTarget := modtest.Listen(t, nil)
	httpTarget := httptest.NewServer(handler)
	defer httpTarget.Close()
	tlsTarget := httptest.NewTLSServer(handler)
	defer tlsTarget.Close()
	portOf := func(raw string) int {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		p, _ := strconv.Atoi(u.Port())
		return p
	}

	var tasks []protocol.Task
	add := func(n int, typ protocol.MeasurementType, port int, params string) {
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("%s-%02d", typ, i)
			tasks = append(tasks, protocol.Task{
				ID: id, Type: typ, ConfigVersion: 1, IntervalSec: protocol.MinTaskIntervalSec, TimeoutMs: 5000,
				Bucket: "regional", Params: []byte(params),
				Target: protocol.Target{ID: "target-" + id, Host: "127.0.0.1", Port: port, Category: "anchor", Anchor: true},
			})
		}
	}
	add(40, protocol.TypeTCP, tcpTarget.Port(), `{}`)
	add(30, protocol.TypeHTTP, portOf(httpTarget.URL), `{"scheme":"http"}`)
	add(20, protocol.TypeTLS, portOf(tlsTarget.URL), `{}`)
	add(10, protocol.TypePing, 0, `{}`)

	// The certificate of the TLS target becomes the only trusted root of the
	// agent process, so that the handshakes verify. Go reads SSL_CERT_FILE
	// on Unix only; on Windows the TLS results are tls_cert_invalid.
	rootFile := filepath.Join(t.TempDir(), "root.pem")
	rootPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsTarget.Certificate().Raw})
	if err := os.WriteFile(rootFile, rootPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	ctl := testcontroller.New()
	defer ctl.Close()
	// A short heartbeat until the plan is picked up, so that the start-up
	// phase without measurements stays short. The real interval follows.
	ctl.SetIntervals(5, 10)
	stateDir := t.TempDir()
	var stderr syncBuffer
	cmd := exec.Command(bin, "run", "--config", emptyConfig(t))
	cmd.Env = []string{
		"NETPULSE_CONTROLLER=" + ctl.URL, "NETPULSE_ALLOW_INSECURE_CONTROLLER=1", "NETPULSE_STATE_DIR=" + stateDir,
		"NETPULSE_ALLOW_PRIVATE_CIDRS=127.0.0.0/8", "NETPULSE_ALLOW_LOOPBACK=1", "NETPULSE_TEST_ANCHOR_ANY_PORT=1", "NETPULSE_PROFILE=" + profile, "NETPULSE_LOG_LEVEL=warn",
		"SSL_CERT_FILE=" + rootFile,
	}
	// Go on Windows needs SystemRoot to open sockets.
	for _, keep := range []string{"SystemRoot", "SYSTEMROOT"} {
		if v := os.Getenv(keep); v != "" {
			cmd.Env = append(cmd.Env, keep+"="+v)
		}
	}
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	stopped := false
	defer func() {
		if !stopped {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()

	waitFor(t, "enrollment of the agent process", func() bool { return len(ctl.NodeIDs()) == 1 })
	id := ctl.NodeIDs()[0]
	ctl.SetPlan(id, protocol.Plan{Version: "bench", Tasks: tasks})
	waitFor(t, "the agent to fetch the plan", func() bool { return ctl.Node(id).PlanFetches >= 1 })
	ctl.SetIntervals(30, 10)
	planAt := time.Now()

	ctx, cancel := context.WithTimeout(t.Context(), duration)
	<-ctx.Done()
	cancel()

	graceful := stopProcess(cmd.Process) == nil
	if !graceful {
		cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	stopped = true
	wall, measuring := time.Since(started), time.Since(planAt)
	ps := cmd.ProcessState
	if graceful && waitErr != nil {
		t.Errorf("the agent exited with %v\n%s", waitErr, stderr.String())
	}

	n := ctl.Node(id)
	type tally struct{ total, ok int }
	byType := map[protocol.MeasurementType]*tally{}
	classes := map[string]int{}
	for _, r := range n.Results {
		ty := byType[r.Type]
		if ty == nil {
			ty = &tally{}
			byType[r.Type] = ty
		}
		ty.total++
		if r.Success {
			ty.ok++
		} else {
			classes[string(r.Type)+"/"+string(r.ErrorClass)]++
		}
	}
	var rss, cpu []float64
	var goroutines, skipped int
	var traffic int64
	for _, hb := range n.Heartbeats {
		if hb.PlanVersion != "bench" {
			continue
		}
		rss = append(rss, hb.Metrics.MemoryRSSMB)
		cpu = append(cpu, hb.Metrics.CPUPercent)
		goroutines = max(goroutines, hb.Metrics.Goroutines)
		skipped = int(hb.Metrics.MeasurementsSkip)
		traffic = max(traffic, hb.Metrics.TrafficBytesHour)
	}
	slices.Sort(rss)
	slices.Sort(cpu)
	median := func(v []float64) float64 {
		if len(v) == 0 {
			return 0
		}
		return v[len(v)/2]
	}
	last := func(v []float64) float64 {
		if len(v) == 0 {
			return 0
		}
		return v[len(v)-1]
	}
	cpuTime := ps.UserTime() + ps.SystemTime()

	t.Logf("platform            %s/%s, %d CPUs, %s, profile %s", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version(), profile)
	t.Logf("binary              %.1f MB (stripped, static)", float64(binInfo.Size())/(1<<20))
	t.Logf("plan                %d tasks, every %d s: 40 tcp, 30 http (16 KiB body), 20 tls, 10 ping (5 echo requests each)", len(tasks), protocol.MinTaskIntervalSec)
	t.Logf("wall time           %s process lifetime, %s of it with the plan in effect (graceful stop: %v)",
		wall.Round(time.Second), measuring.Round(time.Second), graceful)
	t.Logf("results uploaded    %d in %d batches, %d duplicates, %d skipped runs", len(n.Results), n.Batches, n.Duplicates, skipped)
	for _, typ := range []protocol.MeasurementType{protocol.TypeTCP, protocol.TypeHTTP, protocol.TypeTLS, protocol.TypePing} {
		if ty := byType[typ]; ty != nil {
			t.Logf("  %-5s             %d results, %d successful", typ, ty.total, ty.ok)
		} else {
			t.Logf("  %-5s             no results", typ)
		}
	}
	for class, count := range classes {
		t.Logf("  failures          %s: %d", class, count)
	}
	t.Logf("measurement rate    %.2f per second", float64(len(n.Results))/measuring.Seconds())
	t.Logf("CPU time            %s user + %s system = %s, %.2f %% of one core on average",
		ps.UserTime().Round(time.Millisecond), ps.SystemTime().Round(time.Millisecond), cpuTime.Round(time.Millisecond),
		100*cpuTime.Seconds()/wall.Seconds())
	if peak := peakRSSBytes(ps); peak > 0 {
		t.Logf("peak RSS (kernel)   %.1f MB", float64(peak)/(1<<20))
	} else {
		t.Logf("peak RSS (kernel)   not available on this platform")
	}
	t.Logf("heartbeats          %d with the plan in effect", len(rss))
	t.Logf("RSS (self-reported) median %.1f MB, highest %.1f MB", median(rss), last(rss))
	t.Logf("CPU (self-reported) median %.2f %%, highest %.2f %% of one core per heartbeat interval", median(cpu), last(cpu))
	t.Logf("goroutines          at most %d at a heartbeat", goroutines)
	t.Logf("measurement traffic %d bytes counted in the hour", traffic)
	if len(n.Results) == 0 {
		t.Errorf("no results arrived\n%s", stderr.String())
	}
	if warnings := strings.TrimSpace(stderr.String()); warnings != "" {
		lines := strings.Split(warnings, "\n")
		t.Logf("agent log (warn and above): %d lines, first:\n%s", len(lines), strings.Join(lines[:min(len(lines), 5)], "\n"))
	}
}
