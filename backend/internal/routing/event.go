package routing

import (
	"net/netip"
	"strconv"
	"time"
)

// Clock is the injectable time source of the package.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// EventType is the kind of a routing event.
type EventType uint8

const (
	// Announcement is one prefix announced in a BGP UPDATE.
	Announcement EventType = iota + 1
	// Withdrawal is one prefix withdrawn in a BGP UPDATE.
	Withdrawal
)

// String returns the value stored in routing_events.type.
func (t EventType) String() string {
	switch t {
	case Announcement:
		return "announcement"
	case Withdrawal:
		return "withdrawal"
	}
	return "unknown"
}

// Community is a standard BGP community (RFC 1997) as RIS Live delivers it:
// a pair of ASN and value.
type Community [2]uint32

// String renders the usual "asn:value" notation.
func (c Community) String() string {
	return strconv.FormatUint(uint64(c[0]), 10) + ":" + strconv.FormatUint(uint64(c[1]), 10)
}

// Event is one prefix of one BGP UPDATE as seen by one peer of one collector.
// Path and Communities are shared between the events of one UPDATE and must
// not be modified.
type Event struct {
	At time.Time
	// Source is the value of routing_events.source. Empty means RIS Live.
	// Events of SourceRouteViews come from archive files: they arrive in
	// batches long after they happened (see Event.archived).
	Source    string
	Collector string // short name, e.g. "rrc00" or "route-views2"
	PeerASN   uint32
	PeerIP    netip.Addr
	Type      EventType
	Prefix    netip.Prefix

	// OriginASN is the last element of the AS path. It is 0 for withdrawals,
	// for an empty path and when the path ends in an AS_SET (OriginIsSet).
	OriginASN uint32
	// Path is the AS path with AS_SETs flattened in place.
	Path []uint32
	// PathLen counts an AS_SET as one hop, as BGP does.
	PathLen     int
	PathHasSet  bool
	OriginIsSet bool
	Communities []Community
	NextHop     string

	// Set by the classifier, not by the parser.
	Watched bool         // equal to or more specific than a watchlist prefix
	Watch   netip.Prefix // the covering watchlist prefix, valid if Watched
	Global  bool         // collector belongs to the global tier
	RPKI    RPKIStatus
}

// archived reports whether the event was read from an archive file. Its
// arrival time says nothing about when it happened, so detectors that count
// events per unit of arrival time (withdrawal rates, churn) leave it out.
func (e *Event) archived() bool { return e.Source == SourceRouteViews }

// source returns the value of routing_events.source.
func (e *Event) source() string {
	if e.Source == "" {
		return SourceRISLive
	}
	return e.Source
}

// IPVersion returns 4 or 6.
func (e *Event) IPVersion() uint8 {
	if e.Prefix.Addr().Is4() {
		return 4
	}
	return 6
}

// PeerState says that the BGP session between a collector and one of its
// peers changed. It is built from RIS_PEER_STATE, OPEN and NOTIFICATION
// messages.
type PeerState struct {
	At        time.Time
	Collector string
	PeerASN   uint32
	PeerIP    netip.Addr
	// State is connected, up or down for RIS_PEER_STATE, PeerOpen for a BGP
	// OPEN and PeerNotification for a BGP NOTIFICATION.
	State string
	// Code and Subcode of a NOTIFICATION (RFC 4271 section 4.5).
	Code    int
	Subcode int
}

const (
	PeerOpen         = "open"
	PeerNotification = "notification"
)

// resetsRoutes reports whether the routes learned from the peer are void.
//
// A session that went down or was opened again starts with an empty table. A
// NOTIFICATION ends the session it was sent on, except for the two Cease
// subcodes that reject a second connection while the first one stays up
// (RFC 4486: 5 connection rejected, 7 connection collision resolution).
func (p *PeerState) resetsRoutes() bool {
	switch p.State {
	case "down", PeerOpen:
		return true
	case PeerNotification:
		return !(p.Code == 6 && (p.Subcode == 5 || p.Subcode == 7))
	}
	return false
}

// peerKey identifies one BGP session of a collector.
type peerKey struct {
	collector string
	peer      netip.Addr
}
