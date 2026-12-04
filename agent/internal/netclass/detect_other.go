//go:build !linux && !windows

package netclass

import "runtime"

// Detect classifies the link of the host. Outside Linux and Windows the agent
// has no way to tell without cgo or external tools.
func Detect(bool) Verdict {
	return Unknown("no detection on " + runtime.GOOS)
}
