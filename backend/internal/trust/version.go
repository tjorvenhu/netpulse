package trust

import (
	"sort"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/rules"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Release is one row of agent_releases.
type Release struct {
	Version    string
	Channel    string
	Withdrawn  bool
	ReleasedAt time.Time
}

// staleReleaseAge: the newest release of the channel is this much newer than
// the installed one.
const staleReleaseAge = 180 * 24 * time.Hour

// VersionValue rates the installed agent version: 1 for the newest available
// release of the channel or the one before it, 0.5 for an older one that is
// not withdrawn and still speaks a supported protocol, 0 for a withdrawn or
// stale release. -1: unknown, the channel has no release.
func VersionValue(installed, channel string, protocolVersion int, releases []Release) float64 {
	var avail []Release
	var own *Release
	for i := range releases {
		r := releases[i]
		if r.Version == installed {
			own = &releases[i]
		}
		if r.Channel == channel && !r.Withdrawn {
			avail = append(avail, r)
		}
	}
	if len(avail) == 0 {
		return -1
	}
	sort.Slice(avail, func(i, j int) bool { return avail[i].ReleasedAt.After(avail[j].ReleasedAt) })
	newest := avail[0]
	if own != nil && own.Withdrawn {
		return 0
	}
	recent := avail[:min(2, len(avail))]
	for _, r := range recent {
		if r.Version == installed {
			return 1
		}
	}
	// A build that is not in the table (for example a development build)
	// is judged by its version number.
	if own == nil {
		if c, ok := rules.CompareVersions(installed, recent[len(recent)-1].Version); ok && c >= 0 {
			return 1
		}
	}
	if own != nil && newest.ReleasedAt.Sub(own.ReleasedAt) > staleReleaseAge {
		return 0
	}
	if protocolVersion < protocol.MinSupportedVersion {
		return 0
	}
	return 0.5
}
