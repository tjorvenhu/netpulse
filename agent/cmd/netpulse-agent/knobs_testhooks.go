//go:build netpulse_testhooks

package main

import (
	"slices"

	"github.com/tjorvenhu/netpulse/agent/internal/engine"
)

// buildKnobs reads test knobs from the environment. Only a binary built with
// -tags netpulse_testhooks has this code; TestFootprint builds one so that its
// anchors can listen on random loopback ports.
func buildKnobs(environ []string) engine.TestKnobs {
	return engine.TestKnobs{AnchorAnyPort: slices.Contains(environ, "NETPULSE_TEST_ANCHOR_ANY_PORT=1")}
}
