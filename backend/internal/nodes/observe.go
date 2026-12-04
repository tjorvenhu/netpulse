package nodes

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Reasons stored in node_name_history.reason.
const (
	ReasonRegistered     = "registered"
	ReasonLocationChange = "location_change"
	ReasonNetworkChange  = "network_change"
	ReasonManual         = "manual"
)

// DefaultRenameDebounce is how long a new location or network type must be
// observed without interruption before a node is renamed.
const DefaultRenameDebounce = 6 * time.Hour

// LocationCodeFunc maps a GeoIP result to the LOC component of a node name.
type LocationCodeFunc func(geoip.Info) string

// UnknownLocationCode is the LocationCodeFunc used until the naming package
// is wired in.
func UnknownLocationCode(geoip.Info) string { return UnknownLocation }

// Tracker applies what the controller observes about a node's address
// (location and network) to the node row, its history tables and its name.
type Tracker struct {
	// LocationCode supplies the LOC component. Nil means UnknownLocationCode.
	LocationCode LocationCodeFunc
	// RenameDebounce is the stability time before a rename. Zero renames at
	// once, a negative value selects DefaultRenameDebounce.
	RenameDebounce time.Duration
}

func (t *Tracker) locationCode(info geoip.Info) string {
	if t.LocationCode == nil {
		return UnknownLocation
	}
	return t.LocationCode(info)
}

func (t *Tracker) debounce() time.Duration {
	if t.RenameDebounce < 0 {
		return DefaultRenameDebounce
	}
	return t.RenameDebounce
}

// InitialNameKey returns the name key of a node that enrolls from an address
// with this GeoIP result.
func (t *Tracker) InitialNameKey(info geoip.Info, found bool) NameKey {
	if !found {
		return NewNameKey("", "", protocol.NetUnknown)
	}
	return NewNameKey(info.Country, t.locationCode(info), info.NetworkType)
}

// Observation is the public source address a node was just seen with and what
// GeoIP says about it.
type Observation struct {
	IP    netip.Addr
	Info  geoip.Info
	Found bool // GeoIP knew the address
	// Initial marks the observation at enrollment: history rows are written
	// but no change events, and nothing is renamed.
	Initial bool
	// Recheck applies GeoIP again to an unchanged address while the node
	// has no country. The built-in node enrolls before the location
	// databases of a new installation are loaded and keeps its address.
	Recheck bool
}

// ObservationResult says what Observe changed.
type ObservationResult struct {
	IPChanged       bool
	NetworkChanged  bool
	LocationChanged bool
	Renamed         bool
	Name            string // current name after the call
	PlanVersion     string // new plan version, "" when it was not bumped
}

type observed struct {
	name             string
	country          *string
	regionCode       string
	city             string
	networkType      string
	asn              *int64
	ipv4, ipv6       *netip.Addr
	prefixV4         *netip.Prefix
	prefixV6         *netip.Prefix
	locationOverride bool
	pendingKey       string
	pendingSince     *time.Time
}

// Observe applies one observation inside tx. It locks the node row.
//
// Rules:
//   - An address change alone updates the address and nothing else.
//   - A different ASN or announced prefix is a network change: history row in
//     node_networks, node event, new plan version.
//   - IPv4 is the primary family. IPv6 observations update the IPv6 address
//     and prefix only, unless the node has never been seen with IPv4. This
//     keeps a dual-stack node from flapping between two GeoIP answers.
//   - Location fields follow the primary family unless an operator corrected
//     the location (location_override).
//   - The name follows country, location code and network type, but only
//     after the new combination was stable for the debounce time. Unknown
//     values from GeoIP never replace known ones.
func (t *Tracker) Observe(ctx context.Context, tx pgx.Tx, out *Outbox, nodeID uuid.UUID, obs Observation, now time.Time) (ObservationResult, error) {
	var cur observed
	err := tx.QueryRow(ctx, `
		SELECT name, country, region_code, city, network_type, asn, ipv4, ipv6, prefix_v4, prefix_v6,
		       location_override, pending_name_key, pending_name_since
		FROM nodes WHERE id = $1 FOR UPDATE`, nodeID).Scan(
		&cur.name, &cur.country, &cur.regionCode, &cur.city, &cur.networkType, &cur.asn, &cur.ipv4, &cur.ipv6,
		&cur.prefixV4, &cur.prefixV6, &cur.locationOverride, &cur.pendingKey, &cur.pendingSince)
	if err != nil {
		return ObservationResult{}, fmt.Errorf("nodes: load node for observation: %w", err)
	}
	res := ObservationResult{Name: cur.name}
	ip := obs.IP.Unmap().WithZone("")
	if !ip.IsValid() {
		return res, t.renameIfDue(ctx, tx, out, nodeID, &cur, &res, obs.Initial, now)
	}
	info := obs.Info
	is4 := ip.Is4()
	curIP, curPrefix := cur.ipv6, cur.prefixV6
	ipCol, prefixCol, hasCol, version := "ipv6", "prefix_v6", "has_ipv6", 6
	if is4 {
		curIP, curPrefix = cur.ipv4, cur.prefixV4
		ipCol, prefixCol, hasCol, version = "ipv4", "prefix_v4", "has_ipv4", 4
	}
	primary := is4 || cur.ipv4 == nil
	sameIP := curIP != nil && *curIP == ip
	if sameIP && !(obs.Recheck && cur.country == nil) {
		return res, t.renameIfDue(ctx, tx, out, nodeID, &cur, &res, obs.Initial, now)
	}

	var u update
	if !sameIP {
		res.IPChanged = true
		u.set(ipCol, ip)
		u.set(hasCol, true)
		if !obs.Initial && curIP != nil {
			u.set("last_ip_change_at", now)
		}
	}

	if obs.Found {
		prefix := info.Prefix
		prefixChanged := prefix.IsValid() && (curPrefix == nil || *curPrefix != prefix.Masked())
		asnChanged := primary && info.ASN != 0 && (cur.asn == nil || uint32(*cur.asn) != info.ASN)
		res.NetworkChanged = prefixChanged || asnChanged
		if prefix.IsValid() {
			u.set(prefixCol, prefix.Masked())
		}
		networkType := cur.networkType
		if primary {
			if info.ASN != 0 {
				u.set("asn", int64(info.ASN))
				u.set("as_name", info.ASName)
				u.set("isp", info.ISP)
			}
			if info.NetworkType != "" && info.NetworkType != protocol.NetUnknown {
				networkType = string(NewNameKey("", "", info.NetworkType).NetworkType)
				u.set("network_type", networkType)
			}
		}
		if res.NetworkChanged || curIP == nil {
			var prefixArg any
			if prefix.IsValid() {
				prefixArg = prefix.Masked()
			}
			var asnArg any
			if info.ASN != 0 {
				asnArg = int64(info.ASN)
			}
			source := info.Source
			if info.NetworkTypeSource != "" {
				source = info.NetworkTypeSource
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO node_networks (id, node_id, observed_at, ip_version, ip, prefix, asn, as_name, isp, network_type, source)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
				platform.NewID(), nodeID, now, version, ip, prefixArg, asnArg, info.ASName, info.ISP, networkType, source); err != nil {
				return res, fmt.Errorf("nodes: insert network history: %w", err)
			}
		}
		if res.NetworkChanged && !obs.Initial {
			res.PlanVersion = NewPlanVersion()
			u.set("plan_version", res.PlanVersion)
			details := map[string]any{"ip_version": version, "asn": info.ASN, "as_name": info.ASName}
			if cur.asn != nil {
				details["previous_asn"] = *cur.asn
			}
			if err := RecordEvent(ctx, tx, out, bus.NodeEventNetwork, Event{
				NodeID: nodeID, Name: cur.name, At: now, Kind: KindNetworkChange,
				Message: "The node is now seen from another network.", Details: details,
			}); err != nil {
				return res, err
			}
		}

		if primary && !cur.locationOverride {
			if err := t.applyLocation(ctx, tx, out, nodeID, &cur, &u, &res, obs, now); err != nil {
				return res, err
			}
		}
		if primary {
			t.updateCandidate(&cur, &u, info, networkType, now)
		}
	}

	if err := u.exec(ctx, tx, nodeID, now); err != nil {
		return res, err
	}
	return res, t.renameIfDue(ctx, tx, out, nodeID, &cur, &res, obs.Initial, now)
}

func (t *Tracker) applyLocation(ctx context.Context, tx pgx.Tx, out *Outbox, nodeID uuid.UUID, cur *observed, u *update, res *ObservationResult, obs Observation, now time.Time) error {
	info := obs.Info
	country := strings.ToUpper(strings.TrimSpace(info.Country))
	if !countryPattern.MatchString(country) {
		// GeoIP knows the network but not the place: keep what we have.
		return nil
	}
	curCountry := ""
	if cur.country != nil {
		curCountry = *cur.country
	}
	changed := curCountry != country || cur.regionCode != info.RegionCode || cur.city != info.City
	if !changed && !obs.Initial {
		u.set("geo_updated_at", now)
		return nil
	}
	var lat, lon, accuracy any
	if info.HasCoordinates {
		lat, lon = info.Latitude, info.Longitude
	}
	if info.AccuracyKm > 0 {
		accuracy = info.AccuracyKm
	}
	var continent any
	if len(info.Continent) == 2 {
		continent = strings.ToUpper(info.Continent)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO node_locations (id, node_id, observed_at, country, continent, region_code, region_name, city,
		                            latitude, longitude, accuracy_km, confidence, source, timezone)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		platform.NewID(), nodeID, now, country, continent, info.RegionCode, info.RegionName, info.City,
		lat, lon, accuracy, float32(info.Confidence), info.Source, info.Timezone); err != nil {
		return fmt.Errorf("nodes: insert location history: %w", err)
	}
	u.set("country", country)
	u.set("continent", continent)
	u.set("region_code", info.RegionCode)
	u.set("region_name", info.RegionName)
	u.set("city", info.City)
	u.set("latitude", lat)
	u.set("longitude", lon)
	u.set("geo_accuracy_km", accuracy)
	u.set("geo_confidence", float32(info.Confidence))
	u.set("geo_source", info.Source)
	u.set("geo_updated_at", now)
	u.set("timezone", info.Timezone)
	if changed && !obs.Initial {
		res.LocationChanged = true
		return RecordEvent(ctx, tx, out, bus.NodeEventLocation, Event{
			NodeID: nodeID, Name: cur.name, At: now, Kind: KindLocationChange,
			Message: "The estimated location of the node changed.",
			Details: map[string]any{"country": country, "previous_country": curCountry, "city": info.City, "previous_city": cur.city, "source": info.Source},
		})
	}
	return nil
}

// updateCandidate maintains pending_name_key: the name key the node would get
// from this observation, if it differs from its current name.
func (t *Tracker) updateCandidate(cur *observed, u *update, info geoip.Info, networkType string, now time.Time) {
	curKey, _, ok := ParseName(cur.name)
	if !ok {
		return // hand-written name: never renamed automatically
	}
	cand := curKey
	if !cur.locationOverride {
		if country := strings.ToUpper(strings.TrimSpace(info.Country)); countryPattern.MatchString(country) {
			loc := NewNameKey(country, t.locationCode(info), "").Location
			switch {
			case country != curKey.Country:
				cand.Country, cand.Location = country, loc
			case loc != UnknownLocation:
				cand.Location = loc
			}
		}
	}
	if networkType != string(protocol.NetUnknown) {
		cand.NetworkType = networkType
	}
	switch {
	case cand == curKey:
		if cur.pendingKey != "" {
			u.set("pending_name_key", "")
			u.set("pending_name_since", nil)
			cur.pendingKey, cur.pendingSince = "", nil
		}
	case cur.pendingKey != cand.String():
		u.set("pending_name_key", cand.String())
		u.set("pending_name_since", now)
		cur.pendingKey = cand.String()
		since := now
		cur.pendingSince = &since
	}
}

func (t *Tracker) renameIfDue(ctx context.Context, tx pgx.Tx, out *Outbox, nodeID uuid.UUID, cur *observed, res *ObservationResult, initial bool, now time.Time) error {
	if initial || cur.pendingKey == "" || cur.pendingSince == nil || now.Sub(*cur.pendingSince) < t.debounce() {
		return nil
	}
	key, ok := parseNameKey(cur.pendingKey)
	if !ok {
		_, err := tx.Exec(ctx, "UPDATE nodes SET pending_name_key = '', pending_name_since = NULL WHERE id = $1", nodeID)
		return err
	}
	curKey, _, _ := ParseName(cur.name)
	reason := ReasonNetworkChange
	if key.Country != curKey.Country || key.Location != curKey.Location {
		reason = ReasonLocationChange
	}
	name, err := rename(ctx, tx, out, nodeID, cur.name, key, reason, now)
	if err != nil {
		return err
	}
	res.Renamed = true
	res.Name = name
	return nil
}

func parseNameKey(s string) (NameKey, bool) {
	k, _, ok := ParseName(s + "-000")
	return k, ok
}

// ErrNodeNotFound is returned when a node ID does not exist.
var ErrNodeNotFound = errors.New("nodes: node not found")

// Rename gives a node a new automatic name for key and keeps the old one in
// node_name_history. It is the controlled path for every name change: used by
// the tracker after the debounce time and by operators who correct a location
// (reason ReasonManual). It does nothing when the node already has a name of
// that key. The node ID never changes.
func Rename(ctx context.Context, tx pgx.Tx, out *Outbox, nodeID uuid.UUID, key NameKey, reason string, now time.Time) (oldName, newName string, err error) {
	err = tx.QueryRow(ctx, "SELECT name FROM nodes WHERE id = $1 FOR UPDATE", nodeID).Scan(&oldName)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNodeNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("nodes: load node for rename: %w", err)
	}
	key = NewNameKey(key.Country, key.Location, protocol.NetworkType(key.NetworkType))
	if curKey, _, ok := ParseName(oldName); ok && curKey == key {
		_, err := tx.Exec(ctx, "UPDATE nodes SET pending_name_key = '', pending_name_since = NULL WHERE id = $1", nodeID)
		return oldName, oldName, err
	}
	newName, err = rename(ctx, tx, out, nodeID, oldName, key, reason, now)
	return oldName, newName, err
}

func rename(ctx context.Context, tx pgx.Tx, out *Outbox, nodeID uuid.UUID, oldName string, key NameKey, reason string, now time.Time) (string, error) {
	newName, err := WithAllocatedName(ctx, tx, key, func(ctx context.Context, sp pgx.Tx, name string) error {
		_, err := sp.Exec(ctx, `
			UPDATE nodes SET name = $2, location_code = $3, pending_name_key = '', pending_name_since = NULL, updated_at = $4
			WHERE id = $1`, nodeID, name, key.Location, now)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("nodes: rename: %w", err)
	}
	if _, err := tx.Exec(ctx, "UPDATE node_name_history SET valid_to = $2 WHERE node_id = $1 AND valid_to IS NULL", nodeID, now); err != nil {
		return "", fmt.Errorf("nodes: close name history: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO node_name_history (id, node_id, name, valid_from, reason) VALUES ($1, $2, $3, $4, $5)`,
		platform.NewID(), nodeID, newName, now, reason); err != nil {
		return "", fmt.Errorf("nodes: insert name history: %w", err)
	}
	if err := RecordEvent(ctx, tx, out, bus.NodeEventRenamed, Event{
		NodeID: nodeID, Name: newName, At: now, Kind: KindRenamed,
		Message: fmt.Sprintf("Renamed from %s to %s.", oldName, newName),
		Details: map[string]any{"from": oldName, "to": newName, "reason": reason},
	}); err != nil {
		return "", err
	}
	return newName, nil
}

// update collects column assignments for one UPDATE of the node row.
type update struct {
	cols []string
	args []any
}

func (u *update) set(col string, v any) {
	for i, c := range u.cols {
		if c == col {
			u.args[i] = v
			return
		}
	}
	u.cols = append(u.cols, col)
	u.args = append(u.args, v)
}

func (u *update) exec(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, now time.Time) error {
	if len(u.cols) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("UPDATE nodes SET updated_at = $2")
	args := []any{nodeID, now}
	for i, c := range u.cols {
		args = append(args, u.args[i])
		fmt.Fprintf(&b, ", %s = $%d", c, len(args))
	}
	b.WriteString(" WHERE id = $1")
	if _, err := tx.Exec(ctx, b.String(), args...); err != nil {
		return fmt.Errorf("nodes: update node: %w", err)
	}
	return nil
}
