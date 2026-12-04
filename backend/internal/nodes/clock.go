package nodes

import "time"

// ClockCorrectionThreshold is the smallest clock offset that is corrected.
// The offset is measured as agent request timestamp minus controller receive
// time, which includes the one-way network delay. Below the threshold it
// cannot be told apart from that delay, so timestamps are left untouched.
const ClockCorrectionThreshold = time.Second

// ClockCorrection returns what to subtract from an agent timestamp to bring
// it onto the controller clock, given nodes.clock_offset_ms (agent minus
// controller).
func ClockCorrection(offsetMs int64) time.Duration {
	d := time.Duration(offsetMs) * time.Millisecond
	if d < ClockCorrectionThreshold && d > -ClockCorrectionThreshold {
		return 0
	}
	return d
}
