//go:build windows

package sysinfo

import (
	"strings"
	"testing"
)

func TestWindowsHostFacts(t *testing.T) {
	if got := timeSource(); got != "w32time" && got != "unknown" {
		t.Errorf("timeSource = %q", got)
	}
	family, version := osRelease()
	if family != "windows" || strings.Count(version, ".") != 2 {
		t.Errorf("osRelease = %q %q", family, version)
	}
	if totalMemory() <= 0 {
		t.Error("totalMemory is not positive")
	}
	if diskFree(t.TempDir()) < 0 {
		t.Error("diskFree failed")
	}
	if d, ok := processCPUTime(); !ok || d < 0 {
		t.Errorf("processCPUTime = %v %v", d, ok)
	}
	if rss, ok := processRSS(); !ok || rss <= 0 {
		t.Errorf("processRSS = %v %v", rss, ok)
	}
}
