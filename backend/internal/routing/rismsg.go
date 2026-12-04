package routing

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// RIS Live message types (server to client), see docs/architecture/routing.md.
const (
	risTypeMessage     = "ris_message"
	risTypeError       = "ris_error"
	risTypeSubscribeOK = "ris_subscribe_ok"
	risTypePong        = "pong"
	risTypeRRCList     = "ris_rrc_list"
)

// Message is one decoded RIS Live server message.
type Message struct {
	// Type is the RIS Live envelope type: ris_message, ris_error,
	// ris_subscribe_ok, pong or ris_rrc_list.
	Type string
	// BGPType is the type of a ris_message: UPDATE, RIS_PEER_STATE, OPEN,
	// NOTIFICATION or KEEPALIVE.
	BGPType string
	// Events holds one entry per withdrawn and per announced prefix of an
	// UPDATE, withdrawals first, as BGP processes them.
	Events []Event
	// PeerState is set for RIS_PEER_STATE, OPEN and NOTIFICATION.
	PeerState *PeerState
	// Error is the human-readable text of a ris_error.
	Error string
	// Subscription is the filter echoed by ris_subscribe_ok.
	Subscription json.RawMessage
	// SkippedPrefixes counts prefixes of an UPDATE that could not be parsed.
	SkippedPrefixes int
}

type wireEnvelope struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// flexUint accepts a JSON number or a JSON string holding a number. RIS Live
// sends peer_asn as a string.
type flexUint uint32

func (f *flexUint) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(b, `"`)
	if len(b) == 0 || string(b) == "null" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseUint(string(b), 10, 32)
	if err != nil {
		return fmt.Errorf("not an ASN: %q", b)
	}
	*f = flexUint(v)
	return nil
}

type wireAnnouncement struct {
	NextHop  string   `json:"next_hop"`
	Prefixes []string `json:"prefixes"`
}

type wireRIS struct {
	Timestamp     float64            `json:"timestamp"`
	Peer          string             `json:"peer"`
	PeerASN       flexUint           `json:"peer_asn"`
	Host          string             `json:"host"`
	Type          string             `json:"type"`
	Path          []json.RawMessage  `json:"path"`
	Community     [][]uint32         `json:"community"`
	Announcements []wireAnnouncement `json:"announcements"`
	Withdrawals   []string           `json:"withdrawals"`
	State         string             `json:"state"`
	Notification  *wireNotification  `json:"notification"`
}

type wireNotification struct {
	Code    int `json:"code"`
	Subcode int `json:"subcode"`
}

type wireError struct {
	Message string `json:"message"`
}

type wireSubscribeOK struct {
	Subscription json.RawMessage `json:"subscription"`
}

// ParseMessage decodes one RIS Live server message. An error means the
// message as a whole is unusable. Single prefixes that do not parse are
// skipped and counted in SkippedPrefixes.
func ParseMessage(raw []byte) (Message, error) {
	var env wireEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Message{}, fmt.Errorf("routing: decode envelope: %w", err)
	}
	msg := Message{Type: env.Type}
	switch env.Type {
	case risTypeMessage:
		var w wireRIS
		if err := json.Unmarshal(env.Data, &w); err != nil {
			return msg, fmt.Errorf("routing: decode ris_message: %w", err)
		}
		msg.BGPType = w.Type
		switch w.Type {
		case "UPDATE":
			return parseUpdate(msg, &w)
		case "RIS_PEER_STATE", "OPEN", "NOTIFICATION":
			peer, err := netip.ParseAddr(w.Peer)
			if err != nil {
				return msg, fmt.Errorf("routing: peer address %q: %w", w.Peer, err)
			}
			ps := &PeerState{
				At:        risTime(w.Timestamp),
				Collector: collectorName(w.Host),
				PeerASN:   uint32(w.PeerASN),
				PeerIP:    peer.Unmap(),
				State:     w.State,
			}
			switch w.Type {
			case "OPEN":
				ps.State = PeerOpen
			case "NOTIFICATION":
				ps.State = PeerNotification
				if w.Notification != nil {
					ps.Code, ps.Subcode = w.Notification.Code, w.Notification.Subcode
				}
			}
			msg.PeerState = ps
		}
		return msg, nil
	case risTypeError:
		var e wireError
		if err := json.Unmarshal(env.Data, &e); err != nil || e.Message == "" {
			// Keep whatever the server sent so that it shows up in the log.
			msg.Error = strings.TrimSpace(string(env.Data))
			return msg, nil
		}
		msg.Error = e.Message
		return msg, nil
	case risTypeSubscribeOK:
		var ok wireSubscribeOK
		if err := json.Unmarshal(env.Data, &ok); err != nil {
			return msg, fmt.Errorf("routing: decode ris_subscribe_ok: %w", err)
		}
		msg.Subscription = ok.Subscription
		return msg, nil
	case risTypePong, risTypeRRCList:
		return msg, nil
	case "":
		return msg, errors.New("routing: message without type")
	}
	// Unknown types are not an error: the protocol may grow.
	return msg, nil
}

func parseUpdate(msg Message, w *wireRIS) (Message, error) {
	peer, err := netip.ParseAddr(w.Peer)
	if err != nil {
		return msg, fmt.Errorf("routing: peer address %q: %w", w.Peer, err)
	}
	peer = peer.Unmap()
	path, pathLen, hasSet, originIsSet, err := flattenPath(w.Path)
	if err != nil {
		return msg, err
	}
	var origin uint32
	if n := len(path); n > 0 && !originIsSet {
		origin = path[n-1]
	}
	var communities []Community
	if len(w.Community) > 0 {
		communities = make([]Community, 0, len(w.Community))
		for _, c := range w.Community {
			if len(c) == 2 {
				communities = append(communities, Community{c[0], c[1]})
			}
		}
	}

	n := len(w.Withdrawals)
	for i := range w.Announcements {
		n += len(w.Announcements[i].Prefixes)
	}
	at := risTime(w.Timestamp)
	collector := collectorName(w.Host)
	msg.Events = make([]Event, 0, n)
	base := Event{At: at, Collector: collector, PeerASN: uint32(w.PeerASN), PeerIP: peer}
	for _, p := range w.Withdrawals {
		prefix, err := parsePrefix(p)
		if err != nil {
			msg.SkippedPrefixes++
			continue
		}
		e := base
		e.Type = Withdrawal
		e.Prefix = prefix
		msg.Events = append(msg.Events, e)
	}
	for i := range w.Announcements {
		a := &w.Announcements[i]
		for _, p := range a.Prefixes {
			prefix, err := parsePrefix(p)
			if err != nil {
				msg.SkippedPrefixes++
				continue
			}
			e := base
			e.Type = Announcement
			e.Prefix = prefix
			e.OriginASN = origin
			e.Path = path
			e.PathLen = pathLen
			e.PathHasSet = hasSet
			e.OriginIsSet = originIsSet
			e.Communities = communities
			e.NextHop = a.NextHop
			msg.Events = append(msg.Events, e)
		}
	}
	return msg, nil
}

// flattenPath turns the RIS Live path (ASNs and AS_SETs as nested arrays)
// into a flat list. An AS_SET counts as one hop in pathLen.
func flattenPath(raw []json.RawMessage) (path []uint32, pathLen int, hasSet, originIsSet bool, err error) {
	if len(raw) == 0 {
		return nil, 0, false, false, nil
	}
	path = make([]uint32, 0, len(raw))
	for i, el := range raw {
		el = bytes.TrimSpace(el)
		if len(el) > 0 && el[0] == '[' {
			var set []uint32
			if err := json.Unmarshal(el, &set); err != nil {
				return nil, 0, false, false, fmt.Errorf("routing: AS_SET in path: %w", err)
			}
			hasSet = true
			if i == len(raw)-1 {
				originIsSet = true
			}
			path = append(path, set...)
			pathLen++
			continue
		}
		v, perr := strconv.ParseUint(string(el), 10, 32)
		if perr != nil {
			return nil, 0, false, false, fmt.Errorf("routing: path element %q: %w", el, perr)
		}
		path = append(path, uint32(v))
		pathLen++
	}
	return path, pathLen, hasSet, originIsSet, nil
}

// parsePrefix accepts what RIS Live sends, including the uncompressed IPv6
// form of withdrawals ("2a12:ca42:0:0:0:0:0:0/32"), and returns the canonical
// masked prefix.
func parsePrefix(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	if p.Addr().Is4In6() {
		a := p.Addr().Unmap()
		bits := p.Bits() - 96
		if bits < 0 {
			return netip.Prefix{}, fmt.Errorf("routing: prefix %q", s)
		}
		p = netip.PrefixFrom(a, bits)
	}
	return p.Masked(), nil
}

// collectorName shortens "rrc00.ripe.net" to "rrc00". Subscriptions use the
// short name, messages carry the host name.
func collectorName(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if i := strings.IndexByte(host, '.'); i > 0 {
		return host[:i]
	}
	return host
}

func risTime(ts float64) time.Time {
	if ts <= 0 || math.IsNaN(ts) || math.IsInf(ts, 0) {
		return time.Time{}
	}
	return time.UnixMilli(int64(math.Round(ts * 1000))).UTC()
}
