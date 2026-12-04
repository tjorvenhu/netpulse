package sysinfo

import (
	"testing"
	"time"
)

func TestParseProcFiles(t *testing.T) {
	// A command name with spaces and parentheses must not shift the fields.
	stat := []byte("4242 (net pulse) (x)) S 1 4242 4242 0 -1 4194560 1500 0 3 0 250 125 0 0 20 0 9 0 12345 1234567 890 18446744073709551615 1 1 0 0 0 0 0 0 0 0 0 0 17 3 0 0 0 0 0\n")
	if d, ok := parseStatCPU(stat); !ok || d != 3750*time.Millisecond {
		t.Errorf("parseStatCPU = %v %v, want 3.75s", d, ok)
	}
	for _, bad := range []string{"", "1 (x", "1 (x) S 1 2", "1 (x) S 1 2 3 4 5 6 7 8 9 10 a b"} {
		if _, ok := parseStatCPU([]byte(bad)); ok {
			t.Errorf("parseStatCPU(%q) accepted", bad)
		}
	}
	if rss, ok := parseStatmRSS([]byte("30000 2500 900 300 0 5000 0\n"), 4096); !ok || rss != 2500*4096 {
		t.Errorf("parseStatmRSS = %d %v", rss, ok)
	}
	if _, ok := parseStatmRSS([]byte("x"), 4096); ok {
		t.Error("parseStatmRSS accepted garbage")
	}
	meminfo := []byte("MemTotal:       16303428 kB\nMemFree:         1234 kB\n")
	if got := parseMemTotal(meminfo); got != 16303428<<10 {
		t.Errorf("parseMemTotal = %d", got)
	}
	if got := parseMemTotal([]byte("nothing")); got != 0 {
		t.Errorf("parseMemTotal(garbage) = %d", got)
	}
	family, version := parseOSRelease([]byte("NAME=\"Debian GNU/Linux\"\nID=debian\nVERSION_ID=\"13\"\nPRETTY_NAME=\"x\"\n"))
	if family != "debian" || version != "13" {
		t.Errorf("parseOSRelease = %q %q", family, version)
	}
}

func TestLiveProcfs(t *testing.T) {
	if _, ok := processCPUTime(); !ok {
		t.Error("process CPU time not readable")
	}
	if rss, ok := processRSS(); !ok || rss < 1<<20 {
		t.Errorf("process RSS = %d %v", rss, ok)
	}
	if totalMemory() < 64<<20 {
		t.Errorf("total memory = %d", totalMemory())
	}
	if family, _ := osRelease(); family == "" {
		t.Error("os family not found")
	}
}
