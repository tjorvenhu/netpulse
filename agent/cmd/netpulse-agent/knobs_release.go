//go:build !netpulse_testhooks

package main

import "github.com/tjorvenhu/netpulse/agent/internal/engine"

// buildKnobs returns the test knobs of the binary. A release build has none.
func buildKnobs([]string) engine.TestKnobs { return engine.TestKnobs{} }
