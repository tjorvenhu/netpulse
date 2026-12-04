//go:build !windows

package main

import (
	"strings"
	"testing"
)

func TestServiceCommandOutsideWindows(t *testing.T) {
	out := invoke(t, t.Context(), nil, "service", "install")
	if out.code != exitUsage || !strings.Contains(out.stderr, "Windows") {
		t.Errorf("service install: code %d, stderr %q", out.code, out.stderr)
	}
}
