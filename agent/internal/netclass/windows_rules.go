package netclass

import (
	"strconv"
	"strings"
)

// Connection cost flags of the Windows Network List Manager
// (NLM_CONNECTION_COST in netlistmgr.h).
const (
	CostUnrestricted         = 0x1
	CostFixed                = 0x2
	CostVariable             = 0x4
	CostOverDataLimit        = 0x10000
	CostCongested            = 0x20000
	CostRoaming              = 0x40000
	CostApproachingDataLimit = 0x80000
)

// Interface types of the IP helper API (ipifcons.h).
const (
	ifTypePPP     = 23
	ifTypeWWANPP  = 243
	ifTypeWWANPP2 = 244
)

// Adapter is what the Windows detection reads about the interface that
// carries the default route.
type Adapter struct {
	Type        uint32
	Description string
}

// tetherDescriptions are parts of the driver descriptions of phones that share
// their mobile connection over USB.
var tetherDescriptions = []string{"remote ndis", "apple mobile device ethernet"}

// adapterReason returns why an adapter counts as mobile, or "".
func adapterReason(a Adapter) string {
	switch a.Type {
	case ifTypeWWANPP, ifTypeWWANPP2:
		return "mobile broadband adapter"
	case ifTypePPP:
		return "point-to-point adapter (modem or dial-up)"
	}
	d := strings.ToLower(a.Description)
	for _, t := range tetherDescriptions {
		if strings.Contains(d, t) {
			return "USB tethering adapter"
		}
	}
	return ""
}

// ClassifyWindows combines the adapter of the default route with the
// connection cost Windows reports. A mobile adapter decides alone. Otherwise
// the cost decides: Windows marks mobile broadband, phone hotspots that
// announce themselves and connections the user set to metered as fixed or
// variable cost. Without a cost the agent cannot tell, because a Wi-Fi
// hotspot of a phone looks like any other Wi-Fi adapter.
func ClassifyWindows(adapter Adapter, adapterErr error, cost uint32, costErr error) Verdict {
	if adapterErr == nil {
		if why := adapterReason(adapter); why != "" {
			return Verdict{Known: true, Mobile: true, Reason: "default route via " + why}
		}
	}
	if costErr != nil {
		return Unknown("connection cost unavailable")
	}
	switch {
	case cost&(CostFixed|CostVariable|CostOverDataLimit|CostRoaming|CostApproachingDataLimit) != 0:
		return Verdict{Known: true, Mobile: true, Reason: "Windows marks the connection as metered (cost 0x" + strconv.FormatUint(uint64(cost), 16) + ")"}
	case cost&CostUnrestricted != 0:
		return Verdict{Known: true, Reason: "Windows reports an unmetered connection"}
	}
	return Unknown("Windows reports no connection cost")
}
