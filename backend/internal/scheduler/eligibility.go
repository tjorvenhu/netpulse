package scheduler

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Verdict codes of the negative explanation (why a node does not measure a
// target). They are stable: the admin UI keys translations on them.
const (
	VerdictAssigned            = "assigned"
	VerdictNodeUnknown         = "node_unknown"
	VerdictTargetUnknown       = "target_unknown"
	VerdictEmergencyStop       = "emergency_stop"
	VerdictTargetNotMeasurable = "target_not_measurable"
	VerdictNoPlan              = "no_plan_selects_target"
	VerdictPlanNotActive       = "plan_not_active"
	VerdictPlanSkipsTarget     = "plan_does_not_select_target"
	VerdictNodeNotEligible     = "node_not_eligible"
	VerdictUnsupportedType     = "unsupported_type"
	VerdictNoAddressFamily     = "no_address_family"
	VerdictOperatorDisallows   = "operator_disallows"
	VerdictTrustTooLow         = "trust_too_low"
	VerdictNodeSelector        = "node_selector"
	VerdictSelfMeasurement     = "self_measurement"
	VerdictTooFar              = "too_far"
	VerdictNodeBudget          = "node_budget_exhausted"
	VerdictTargetBudget        = "target_budget_exhausted"
	VerdictNotSampled          = "not_in_sample"
	VerdictSameNetwork         = "same_network_already_observing"
	VerdictBetterPerspectives  = "better_perspectives"
)

// verdictParamsInvalid is reported to callers as VerdictPlanSkipsTarget. It is
// kept apart internally so that a plan with broken params raises a warning.
const verdictParamsInvalid = "plan_params_invalid"

type verdict struct {
	code string
	text string
}

func (v verdict) ok() bool { return v.code == "" }

type availability int

const (
	availActive availability = iota // may get new assignments
	availKeep                       // keeps what it has, gets nothing new
	availGone                       // loses everything
)

var trustRank = map[string]int{"quarantined": 0, "pending": 1, "reduced": 2, "trusted": 3}

// silentAfter is how long a pending or quarantined node may go without a
// heartbeat before it counts as offline. The node monitor switches only
// online nodes to offline; these two statuses stay, so the scheduler reads
// the last heartbeat itself. Three heartbeat intervals and some slack.
const silentAfter = 5 * time.Minute

// nodeAvailability classifies a node. Offline and maintenance nodes keep
// their assignments for the grace period so that a short outage does not
// reshuffle the plan; after that their targets go to other nodes. Pending
// and quarantined nodes take part, with what trustAllows lets them measure.
func nodeAvailability(n *Node, now time.Time, grace time.Duration) (availability, verdict) {
	if n.TrustLevel == "revoked" {
		return availGone, verdict{VerdictNodeNotEligible, "Node trust level is revoked."}
	}
	withinGrace := n.InactiveSince.IsZero() || now.Sub(n.InactiveSince) <= grace
	switch protocol.NodeStatus(n.Status) {
	case protocol.NodeOnline, protocol.NodeDegraded:
	case protocol.NodePending, protocol.NodeQuarantined:
		if n.LastHeartbeat.IsZero() {
			return availGone, verdict{VerdictNodeNotEligible, fmt.Sprintf("Node is %s and has not sent a heartbeat yet.", n.Status)}
		}
		if silent := now.Sub(n.LastHeartbeat); silent > silentAfter {
			if silent <= silentAfter+grace {
				return availKeep, verdict{VerdictNodeNotEligible,
					fmt.Sprintf("Node is %s and silent: it keeps its assignments during the grace period and gets no new ones.", n.Status)}
			}
			return availGone, verdict{VerdictNodeNotEligible, fmt.Sprintf("Node is %s and has been silent for longer than the grace period of %s.", n.Status, grace)}
		}
	case protocol.NodeUpdating:
		return availKeep, verdict{VerdictNodeNotEligible, "Node is updating: it keeps its assignments and gets no new ones."}
	case protocol.NodeOffline, protocol.NodeMaintenance:
		if withinGrace {
			return availKeep, verdict{VerdictNodeNotEligible, fmt.Sprintf("Node is %s: it keeps its assignments during the grace period and gets no new ones.", n.Status)}
		}
		return availGone, verdict{VerdictNodeNotEligible, fmt.Sprintf("Node has been %s for longer than the grace period of %s.", n.Status, grace)}
	default: // revoked, retired, anything unknown
		return availGone, verdict{VerdictNodeNotEligible, fmt.Sprintf("Node status is %s.", n.Status)}
	}
	if n.Paused {
		return availKeep, verdict{VerdictNodeNotEligible, "Node is paused: it keeps its assignments and gets no new ones."}
	}
	switch n.Health {
	case "suspicious":
		return availKeep, verdict{VerdictNodeNotEligible, "Node health is suspicious: it gets no new assignments until that is cleared."}
	case "overloaded":
		return availKeep, verdict{VerdictNodeNotEligible, "Node reports overload: it gets no new assignments."}
	}
	return availActive, verdict{}
}

// supportsType checks the node's own capabilities for a measurement type with
// the given params.
func supportsType(caps *protocol.Capabilities, t protocol.MeasurementType, raw json.RawMessage) verdict {
	if !slices.Contains(caps.Types, t) {
		return verdict{VerdictUnsupportedType, fmt.Sprintf("Node does not offer the %s module.", t)}
	}
	missing := func(what string) verdict {
		return verdict{VerdictUnsupportedType, fmt.Sprintf("Node cannot run %s: %s is not available.", t, what)}
	}
	switch t {
	case protocol.TypePing:
		if !caps.ICMP && !caps.ICMPRaw && !caps.ICMPDatagram {
			return missing("ICMP echo")
		}
	case protocol.TypeTraceroute:
		var p protocol.TracerouteParams
		_ = json.Unmarshal(raw, &p)
		if p.Method == "tcp" {
			if !caps.TracerouteTCP {
				return missing("TCP traceroute")
			}
		} else {
			if !caps.Traceroute {
				return missing("traceroute")
			}
			method := p.Method
			if method == "" {
				method = "icmp"
			}
			switch {
			case caps.TracerouteMethods != nil:
				if !slices.Contains(caps.TracerouteMethods, method) {
					return missing(method + " traceroute")
				}
			case !caps.ICMPRaw:
				return missing("raw ICMP (needed to read the answers of the hops)")
			}
		}
	case protocol.TypeDNS:
		if !caps.DNS {
			return missing("DNS")
		}
		var p protocol.DNSParams
		_ = json.Unmarshal(raw, &p)
		switch p.Transport {
		case "", "udp":
			if !caps.UDP {
				return missing("UDP")
			}
		case "doq":
			if !caps.QUIC {
				return missing("QUIC")
			}
		default:
			if !caps.TCP {
				return missing("TCP")
			}
		}
	case protocol.TypeHTTP:
		var p protocol.HTTPParams
		_ = json.Unmarshal(raw, &p)
		if p.HTTPVersion == "3" {
			if !caps.QUIC {
				return missing("QUIC")
			}
		} else if !caps.TCP {
			return missing("TCP")
		}
	case protocol.TypeTCP, protocol.TypeTLS, protocol.TypeThroughput:
		if !caps.TCP {
			return missing("TCP")
		}
	case protocol.TypeNTP:
		if !caps.UDP {
			return missing("UDP")
		}
	case protocol.TypeQUIC:
		if !caps.QUIC {
			return missing("QUIC")
		}
	}
	return verdict{}
}

// operatorAllowsType checks what the node's operator and the node policies
// allow, independent of the target.
func operatorAllowsType(n *Node, t protocol.MeasurementType, bucket string) verdict {
	if len(n.LocalLimits.AllowedTypes) > 0 && !slices.Contains(n.LocalLimits.AllowedTypes, t) {
		return verdict{VerdictOperatorDisallows, fmt.Sprintf("The operator of the node does not allow %s measurements.", t)}
	}
	if len(n.PolicyAllowedTypes) > 0 && !slices.Contains(n.PolicyAllowedTypes, t) {
		return verdict{VerdictOperatorDisallows, fmt.Sprintf("A node policy does not allow %s measurements on this node.", t)}
	}
	if bucket == BucketNodeToNode && !n.LocalLimits.AllowNodeToNode {
		return verdict{VerdictOperatorDisallows, "The operator of the node does not allow node-to-node measurements."}
	}
	if t == protocol.TypeThroughput && !n.LocalLimits.AllowThroughput {
		return verdict{VerdictOperatorDisallows, "The operator of the node does not allow throughput measurements."}
	}
	if t == protocol.TypeThroughput && n.NetworkType == string(protocol.NetMobile) {
		return verdict{VerdictOperatorDisallows, "The node is on a mobile network, where throughput is never measured."}
	}
	return verdict{}
}

// throughputBudgetAllows checks that one run of a throughput task fits the
// daily throughput budget the node reports. A node that reports none (an
// agent without the module) gets no throughput task.
func throughputBudgetAllows(n *Node, t protocol.MeasurementType, raw json.RawMessage) verdict {
	if t != protocol.TypeThroughput {
		return verdict{}
	}
	run := throughputRunBytes(raw)
	if budget := int64(n.LocalLimits.ThroughputMBDay) << 20; budget < run {
		return verdict{VerdictOperatorDisallows, fmt.Sprintf("The node's throughput budget of %d MiB a day is smaller than one run of %d MiB.",
			n.LocalLimits.ThroughputMBDay, (run+(1<<20)-1)>>20)}
	}
	return verdict{}
}

// throughputRunBytes is the most one throughput run moves.
func throughputRunBytes(raw json.RawMessage) int64 {
	var p protocol.ThroughputParams
	_ = json.Unmarshal(raw, &p)
	if p.MaxBytes <= 0 {
		return protocol.ThroughputDefaultSize
	}
	return p.MaxBytes
}

// operatorAllowsCategory checks the category lists of operator and policies.
func operatorAllowsCategory(n *Node, category string) verdict {
	if slices.Contains(n.LocalLimits.DeniedCategories, category) {
		return verdict{VerdictOperatorDisallows, fmt.Sprintf("The operator of the node denies the target category %s.", category)}
	}
	if len(n.LocalLimits.AllowedCategories) > 0 && !slices.Contains(n.LocalLimits.AllowedCategories, category) {
		return verdict{VerdictOperatorDisallows, fmt.Sprintf("The operator of the node only allows other target categories than %s.", category)}
	}
	if slices.Contains(n.PolicyDeniedCategories, category) {
		return verdict{VerdictOperatorDisallows, fmt.Sprintf("A node policy denies the target category %s on this node.", category)}
	}
	return verdict{}
}

// referenceTarget reports a target of category reference or anchor. With the
// plans of bucket global_reference they make up the reference work that
// every node except a revoked one gets (docs/trust.md, "Reference
// measurements").
func referenceTarget(t *Target) bool { return t.Category == "reference" || t.Category == "anchor" }

// trustAllows applies the node's trust level to a plan and a target.
// Reference work is open to every level except revoked. Beyond it, a
// quarantined node gets nothing, a pending node only plans whose min_trust
// names pending, and a trusted or reduced node every plan whose min_trust it
// reaches (docs/trust.md, "Levels").
func trustAllows(n *Node, pl *MeasurementPlan, reference bool) verdict {
	if (reference || pl.Bucket == BucketGlobalReference) && n.TrustLevel != "revoked" {
		return verdict{}
	}
	min := pl.NodeSelector.MinTrust
	switch n.TrustLevel {
	case "quarantined":
		return verdict{VerdictTrustTooLow, "A quarantined node measures reference targets only."}
	case "pending":
		if min != "pending" {
			return verdict{VerdictTrustTooLow, "A pending node measures reference targets and plans with min_trust pending only."}
		}
		return verdict{}
	case "trusted", "reduced":
		if min == "" || trustRank[n.TrustLevel] >= trustRank[min] {
			return verdict{}
		}
	}
	return verdict{VerdictTrustTooLow, fmt.Sprintf("The plan needs trust level %s, the node has %s.", min, n.TrustLevel)}
}

// matchesNodeSelector applies a plan's node selector, except min_trust,
// which trustAllows applies.
func matchesNodeSelector(n *Node, sel *NodeSelector) verdict {
	if len(sel.Countries) > 0 && !slices.Contains(sel.Countries, n.Country) {
		return verdict{VerdictNodeSelector, "The plan is limited to other countries than the node's."}
	}
	if len(sel.NetworkTypes) > 0 && !slices.Contains(sel.NetworkTypes, n.NetworkType) {
		return verdict{VerdictNodeSelector, fmt.Sprintf("The plan is limited to other network types than %s.", n.NetworkType)}
	}
	if sel.RequireIPv6 && !n.HasIPv6 {
		return verdict{VerdictNodeSelector, "The plan needs nodes with IPv6."}
	}
	if len(sel.GroupIDs) > 0 {
		hit := false
		for _, g := range sel.GroupIDs {
			if slices.Contains(n.GroupIDs, g) {
				hit = true
				break
			}
		}
		if !hit {
			return verdict{VerdictNodeSelector, "The node is not a member of the node groups the plan is limited to."}
		}
	}
	return verdict{}
}

// matchesTargetSelector applies a plan's target selector (see TargetSelector).
func matchesTargetSelector(t *Target, sel *TargetSelector) bool {
	if len(sel.Categories) > 0 && !slices.Contains(sel.Categories, t.Category) {
		return false
	}
	if len(sel.TargetIDs) > 0 && !slices.Contains(sel.TargetIDs, t.ID) {
		return false
	}
	if len(sel.Countries) > 0 && !slices.Contains(sel.Countries, t.Country) {
		return false
	}
	if len(sel.Tags) > 0 {
		hit := false
		for _, tag := range sel.Tags {
			if slices.Contains(t.Tags, tag) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}
