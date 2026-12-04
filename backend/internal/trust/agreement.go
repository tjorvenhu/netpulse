package trust

// WindowClass is a set of reference windows of one node that share the
// facts the verdict depends on. One window is one reference target,
// measurement type and IP version over reference_window_sec.
type WindowClass struct {
	Peers    int // trusted nodes other than this one that measured in the window
	PeerASNs int // distinct ASNs among them
	// Expect is the expected outcome from the peers' success share p: 1
	// success (p >= expect_success_share), -1 failure (p <=
	// expect_failure_share), 0 unclear. The query computes it.
	Expect int
	// Own is the majority of the node's own results: 1 success, -1 failure,
	// 0 a tie.
	Own int
	// Impossible: the fastest successful result of the node was below the
	// latency floor between node and target.
	Impossible bool
	Count      int
}

// JudgeWindow decides whether a window is usable and whether the node agreed.
// An impossible latency turns an agreement on success into a disagreement.
func JudgeWindow(c WindowClass, cfg Config) (usable, agree, impossible bool) {
	if c.Peers < cfg.MinPeers || c.PeerASNs < cfg.MinPeerASNs || c.Expect == 0 {
		return false, false, false
	}
	switch c.Expect {
	case 1:
		if c.Own == 1 && c.Impossible {
			return true, false, true
		}
		return true, c.Own == 1, false
	default:
		return true, c.Own == -1, false
	}
}

// Tally adds up the classes of one node.
func Tally(classes []WindowClass, cfg Config) (usable, agreeing, impossible int) {
	for _, c := range classes {
		u, a, imp := JudgeWindow(c, cfg)
		if u {
			usable += c.Count
		}
		if a {
			agreeing += c.Count
		}
		if imp {
			impossible += c.Count
		}
	}
	return usable, agreeing, impossible
}
