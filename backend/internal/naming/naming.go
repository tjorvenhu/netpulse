// Package naming builds and reads the automatic names of nodes
// (CC-LOC-TYPE-NNN, e.g. DE-FRA-DC-001), derives the location component from
// a geoip.Info and tells which fields changed between two lookups.
//
// Everything here is a pure function of its arguments and of two tables
// compiled into the binary. The running number is allocated elsewhere
// (table node_name_sequences).
package naming

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Placeholders for components that are not known.
const (
	UnknownCountry  = "XX"
	UnknownLocation = "UNK"
)

// Component is one part of a node name.
type Component string

const (
	Country  Component = "country"
	Location Component = "location"
	Type     Component = "type"
	Sequence Component = "sequence"
)

// Scheme is the pattern of node names. The zero value is the default pattern
// CC-LOC-TYPE-NNN, so a settings row that leaves fields empty stays valid.
type Scheme struct {
	// Separator stands between the components: one to three characters out
	// of "-", "_" and ".". Empty means "-".
	Separator string `json:"separator,omitempty"`
	// Order lists all four components, each once. Empty means country,
	// location, type, sequence.
	Order []Component `json:"order,omitempty"`
	// SequenceWidth is the number of digits the running number is padded to,
	// 1 to 9. Zero means 3. Larger numbers are written in full.
	SequenceWidth int `json:"sequence_width,omitempty"`
}

// Default is the pattern CC-LOC-TYPE-NNN.
var Default = Scheme{}

var defaultOrder = []Component{Country, Location, Type, Sequence}

func (s Scheme) separator() string {
	if s.Separator == "" {
		return "-"
	}
	return s.Separator
}

func (s Scheme) order() []Component {
	if len(s.Order) == 0 {
		return defaultOrder
	}
	return s.Order
}

func (s Scheme) width() int {
	if s.SequenceWidth == 0 {
		return 3
	}
	return s.SequenceWidth
}

// Validate reports whether names of this scheme can be read back
// unambiguously.
func (s Scheme) Validate() error {
	sep := s.separator()
	if len(sep) > 3 || strings.Trim(sep, "-_.") != "" {
		return fmt.Errorf("naming: separator %q: use one to three of '-', '_' and '.'", s.Separator)
	}
	order := s.order()
	if len(order) != len(defaultOrder) {
		return fmt.Errorf("naming: order has %d components, want all of %v", len(order), defaultOrder)
	}
	seen := map[Component]bool{}
	for _, c := range order {
		switch c {
		case Country, Location, Type, Sequence:
		default:
			return fmt.Errorf("naming: unknown component %q", c)
		}
		if seen[c] {
			return fmt.Errorf("naming: component %q listed twice", c)
		}
		seen[c] = true
	}
	if w := s.width(); w < 1 || w > 9 {
		return fmt.Errorf("naming: sequence width %d, want 1 to 9", s.SequenceWidth)
	}
	return nil
}

// Name is a node name taken apart.
type Name struct {
	Country  string // ISO 3166-1 alpha-2 or "XX"
	Location string // metro or subdivision code or "UNK"
	Type     protocol.NetworkType
	Seq      int
}

// ErrInvalidName is returned by Parse for a string that is not a canonical
// node name of the scheme.
var ErrInvalidName = errors.New("naming: not a valid node name")

// Format builds a name in the default pattern, e.g.
// Format("DE", "FRA", protocol.NetDatacenter, 1) = "DE-FRA-DC-001".
//
// Arguments that are not valid are replaced, never passed through: a country
// that is not two letters becomes "XX", a location code that is not two to
// four letters and digits becomes "UNK", a network type outside the protocol
// becomes "UNK", a negative number becomes 0. Lower case is accepted and
// written in upper case.
func Format(country, locationCode string, nt protocol.NetworkType, seq int) string {
	return Default.Format(country, locationCode, nt, seq)
}

// Format builds a name in this scheme. A scheme that does not pass Validate
// is treated as the default scheme, so the result can always be parsed by
// one of the two.
func (s Scheme) Format(country, locationCode string, nt protocol.NetworkType, seq int) string {
	if s.Validate() != nil {
		s = Default
	}
	if seq < 0 {
		seq = 0
	}
	parts := make([]string, 0, len(defaultOrder))
	for _, c := range s.order() {
		switch c {
		case Country:
			parts = append(parts, NormalizeCountry(country))
		case Location:
			parts = append(parts, NormalizeLocationCode(locationCode))
		case Type:
			parts = append(parts, string(NormalizeNetworkType(nt)))
		case Sequence:
			parts = append(parts, fmt.Sprintf("%0*d", s.width(), seq))
		}
	}
	return strings.Join(parts, s.separator())
}

// FormatName is Format for a Name.
func (s Scheme) FormatName(n Name) string {
	return s.Format(n.Country, n.Location, n.Type, n.Seq)
}

// Parse takes a name of the default pattern apart. It accepts exactly what
// Format produces: upper case, known network type, number padded to three
// digits and not further.
func Parse(name string) (Name, error) {
	return Default.Parse(name)
}

// Parse takes a name of this scheme apart.
func (s Scheme) Parse(name string) (Name, error) {
	if err := s.Validate(); err != nil {
		return Name{}, err
	}
	order := s.order()
	parts := strings.Split(name, s.separator())
	if len(parts) != len(order) {
		return Name{}, fmt.Errorf("%w: %q has %d components, want %d", ErrInvalidName, name, len(parts), len(order))
	}
	var n Name
	for i, c := range order {
		part := parts[i]
		switch c {
		case Country:
			if !ValidCountry(part) {
				return Name{}, fmt.Errorf("%w: %q: country %q is not two upper-case letters", ErrInvalidName, name, part)
			}
			n.Country = part
		case Location:
			if !ValidLocationCode(part) {
				return Name{}, fmt.Errorf("%w: %q: location code %q is not two to four upper-case letters and digits", ErrInvalidName, name, part)
			}
			n.Location = part
		case Type:
			if !ValidNetworkType(protocol.NetworkType(part)) {
				return Name{}, fmt.Errorf("%w: %q: unknown network type %q", ErrInvalidName, name, part)
			}
			n.Type = protocol.NetworkType(part)
		case Sequence:
			seq, ok := parseSequence(part, s.width())
			if !ok {
				return Name{}, fmt.Errorf("%w: %q: number %q is not padded to %d digits", ErrInvalidName, name, part, s.width())
			}
			n.Seq = seq
		}
	}
	return n, nil
}

// parseSequence reads a running number in its canonical form: exactly width
// digits, or more digits without a leading zero.
func parseSequence(s string, width int) (int, bool) {
	if len(s) < width || len(s) > 18 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	if len(s) > width && s[0] == '0' {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// Valid reports whether name is a canonical node name of the default pattern.
func Valid(name string) bool {
	_, err := Parse(name)
	return err == nil
}

// Valid reports whether name is a canonical node name of this scheme.
func (s Scheme) Valid(name string) bool {
	_, err := s.Parse(name)
	return err == nil
}

// ValidCountry reports whether s is two upper-case letters. "XX" is valid: it
// is the placeholder for an unknown country. Whether the code is assigned in
// ISO 3166-1 is not checked.
func ValidCountry(s string) bool {
	return len(s) == 2 && isUpper(s[0]) && isUpper(s[1])
}

// ValidLocationCode reports whether s is two to four upper-case letters and
// digits. "UNK" is valid: it is the placeholder for an unknown location.
func ValidLocationCode(s string) bool {
	if len(s) < 2 || len(s) > 4 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isUpper(s[i]) && !isDigit(s[i]) {
			return false
		}
	}
	return true
}

// ValidNetworkType reports whether nt is one of the types of the protocol.
func ValidNetworkType(nt protocol.NetworkType) bool {
	switch nt {
	case protocol.NetDatacenter, protocol.NetResidential, protocol.NetMobile,
		protocol.NetEnterprise, protocol.NetEducation, protocol.NetUnknown:
		return true
	}
	return false
}

// NormalizeCountry returns the country in upper case, or "XX" if it is not
// two letters.
func NormalizeCountry(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !ValidCountry(s) {
		return UnknownCountry
	}
	return s
}

// NormalizeLocationCode returns the code in upper case, or "UNK" if it is not
// two to four letters and digits.
func NormalizeLocationCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !ValidLocationCode(s) {
		return UnknownLocation
	}
	return s
}

// NormalizeNetworkType returns the type in upper case, or UNK if the protocol
// does not know it.
func NormalizeNetworkType(nt protocol.NetworkType) protocol.NetworkType {
	nt = protocol.NetworkType(strings.ToUpper(strings.TrimSpace(string(nt))))
	if !ValidNetworkType(nt) {
		return protocol.NetUnknown
	}
	return nt
}

func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }
