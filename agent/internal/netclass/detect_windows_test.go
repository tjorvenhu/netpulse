//go:build windows

package netclass

import "testing"

// TestDetectWindows runs the real detection. Its outcome depends on the
// machine, so it only checks that the calls work and the verdict explains
// itself.
func TestDetectWindows(t *testing.T) {
	v := Detect(false)
	t.Logf("verdict: %+v", v)
	if v.Reason == "" {
		t.Errorf("verdict without reason: %+v", v)
	}
	if _, err := defaultAdapter(); err != nil {
		t.Logf("default adapter: %v", err)
	}
	if _, err := connectionCost(); err != nil {
		t.Errorf("connection cost: %v", err)
	}
	if v := Detect(true); v.Known {
		t.Errorf("container: %+v", v)
	}
}
