//go:build !linux

package netclass

import "runtime"

// Detect classifies the link of the host. Outside Linux the agent has no way
// to tell without privileges or system libraries.
func Detect(bool) Verdict {
	return Unknown("no detection on " + runtime.GOOS)
}
