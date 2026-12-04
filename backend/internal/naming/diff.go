package naming

import (
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Change says how one field differs between two lookups. The distinction
// between Lost and Changed matters: a lookup that knows less than the one
// before (a database update dropped the city, the routing service was down)
// is no evidence that the node moved.
type Change uint8

const (
	Same    Change = iota // equal, or unknown on both sides
	Gained                // unknown before, known now
	Lost                  // known before, unknown now
	Changed               // known on both sides and different
)

func (c Change) String() string {
	switch c {
	case Gained:
		return "gained"
	case Lost:
		return "lost"
	case Changed:
		return "changed"
	}
	return "same"
}

// Changes is the result of Diff.
type Changes struct {
	Country Change
	Region  Change
	City    Change
	// LocationCode is also Lost when the code went from a metro area to the
	// subdivision around it without the city changing (FRA to HE because the
	// new lookup is less sure), and Gained in the opposite direction.
	LocationCode Change
	ASN          Change
	Prefix       Change
	NetworkType  Change

	// The location codes of the two sides, "UNK" if unknown, and what they
	// stand for.
	OldLocationCode string
	NewLocationCode string
	OldLevel        Level
	NewLevel        Level
}

// Field names returned by Changes.Fields.
const (
	FieldCountry      = "country"
	FieldRegion       = "region"
	FieldCity         = "city"
	FieldLocationCode = "location_code"
	FieldASN          = "asn"
	FieldPrefix       = "prefix"
	FieldNetworkType  = "network_type"
)

// Any reports whether any field differs, including fields that were lost or
// gained.
func (c Changes) Any() bool {
	return len(c.Fields()) > 0
}

// Fields lists the fields that differ, in a fixed order.
func (c Changes) Fields() []string {
	var out []string
	for _, f := range []struct {
		name   string
		change Change
	}{
		{FieldCountry, c.Country}, {FieldRegion, c.Region}, {FieldCity, c.City},
		{FieldLocationCode, c.LocationCode}, {FieldASN, c.ASN}, {FieldPrefix, c.Prefix},
		{FieldNetworkType, c.NetworkType},
	} {
		if f.change != Same {
			out = append(out, f.name)
		}
	}
	return out
}

// Moved reports whether the node is now somewhere else: country, region,
// city or location code are known on both sides and different. Another city
// name within the same metropolitan area is not a move: databases name
// districts and suburbs, and rename them from one edition to the next.
func (c Changes) Moved() bool {
	if c.Country == Changed || c.Region == Changed || c.LocationCode == Changed {
		return true
	}
	sameMetro := c.OldLevel == LevelMetro && c.NewLevel == LevelMetro && c.OldLocationCode == c.NewLocationCode
	return c.City == Changed && !sameMetro
}

// NetworkChanged reports whether the node is now in another network: ASN,
// prefix or network type are known on both sides and different.
func (c Changes) NetworkChanged() bool {
	return c.ASN == Changed || c.Prefix == Changed || c.NetworkType == Changed
}

// Rename reports whether the automatic name should be built again: one of
// its components (country, location code, network type) changed or became
// known. A component that was merely lost does not ask for a rename; the
// node keeps the more specific name it has.
func (c Changes) Rename() bool {
	for _, ch := range []Change{c.Country, c.LocationCode, c.NetworkType} {
		if ch == Changed || ch == Gained {
			return true
		}
	}
	return false
}

// Diff compares two lookups of the same node. Location codes are derived
// with the default thresholds.
func Diff(old, new geoip.Info) Changes {
	return DiffWith(old, new, Options{})
}

// DiffWith is Diff with other thresholds for the location code.
func DiffWith(old, new geoip.Info, opt Options) Changes {
	oldLoc, newLoc := Locate(old, opt), Locate(new, opt)
	c := Changes{
		OldLocationCode: oldLoc.Code, NewLocationCode: newLoc.Code,
		OldLevel: oldLoc.Level, NewLevel: newLoc.Level,
	}

	oldCountry, newCountry := knownCountry(old.Country), knownCountry(new.Country)
	c.Country = compare(oldCountry, newCountry, oldCountry == newCountry)
	c.Region = diffRegion(oldCountry, old, newCountry, new)
	c.City = diffCity(oldCountry, old, newCountry, new)
	c.LocationCode = compare(known(oldLoc.Code, UnknownLocation), known(newLoc.Code, UnknownLocation),
		oldLoc.Code == newLoc.Code)
	if c.LocationCode == Changed && oldCountry == newCountry && c.City != Changed && oldLoc.Level != newLoc.Level {
		// One side names the metro area, the other only a subdivision, and
		// the city names do not contradict each other. Unless the two
		// subdivisions are known to differ this is the same place described
		// more or less precisely, not a move.
		oldRegion, newRegion := sideRegion(oldCountry, old, oldLoc), sideRegion(newCountry, new, newLoc)
		if oldRegion == "" || newRegion == "" || oldRegion == newRegion {
			if oldLoc.Level == LevelMetro {
				c.LocationCode = Lost
			} else {
				c.LocationCode = Gained
			}
		}
	}

	c.ASN = compare(old.ASN != 0, new.ASN != 0, old.ASN == new.ASN)
	c.Prefix = compare(old.Prefix.IsValid(), new.Prefix.IsValid(), old.Prefix.Masked() == new.Prefix.Masked())
	oldType, newType := NormalizeNetworkType(old.NetworkType), NormalizeNetworkType(new.NetworkType)
	c.NetworkType = compare(oldType != protocol.NetUnknown, newType != protocol.NetUnknown, oldType == newType)
	return c
}

// sideRegion returns the subdivision code of one side: the one the lookup
// names, else the one the table knows for its metro area.
func sideRegion(country string, info geoip.Info, loc Result) string {
	if code := tables.regionOf(country, info); code != "" {
		return code
	}
	if loc.City != nil {
		return loc.City.Region
	}
	return ""
}

// compare builds a Change from "is the old side known", "is the new side
// known" and "are they equal".
func compare[T ~string | ~bool](old, new T, equal bool) Change {
	var zero T
	switch {
	case old == zero && new == zero:
		return Same
	case old == zero:
		return Gained
	case new == zero:
		return Lost
	case equal:
		return Same
	}
	return Changed
}

func known(value, placeholder string) string {
	if value == placeholder {
		return ""
	}
	return value
}

func knownCountry(s string) string {
	return known(NormalizeCountry(s), UnknownCountry)
}

func diffRegion(oldCountry string, old geoip.Info, newCountry string, new geoip.Info) Change {
	oldCode, newCode := tables.regionOf(oldCountry, old), tables.regionOf(newCountry, new)
	oldName, newName := geoip.NormalizePlace(old.RegionName), geoip.NormalizePlace(new.RegionName)
	oldKnown, newKnown := oldCode != "" || oldName != "", newCode != "" || newName != ""
	equal := false
	switch {
	case oldCountry != newCountry:
		// The same code in two countries is not the same region.
	case oldCode != "" && newCode != "":
		equal = oldCode == newCode
	case oldName != "" && newName != "":
		equal = oldName == newName
	default:
		// One side has only a code, the other only a name the table does
		// not know. They cannot be compared; do not report a change.
		equal = true
	}
	return compare(oldKnown, newKnown, equal)
}

// diffCity compares the city names. Two cities of the same name in different
// subdivisions compare equal here; the move shows in Region and LocationCode.
func diffCity(oldCountry string, old geoip.Info, newCountry string, new geoip.Info) Change {
	oldName, newName := geoip.NormalizePlace(old.City), geoip.NormalizePlace(new.City)
	equal := oldCountry == newCountry && oldName == newName
	if !equal && oldCountry == newCountry {
		// Two spellings of one city of the table ("München", "Munich").
		i, okOld := tables.byName[oldCountry+"\x00"+oldName]
		j, okNew := tables.byName[newCountry+"\x00"+newName]
		equal = okOld && okNew && i == j
	}
	return compare(oldName != "", newName != "", equal)
}
