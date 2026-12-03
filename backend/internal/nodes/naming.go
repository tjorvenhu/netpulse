// Package nodes holds the node domain logic of the controller: automatic
// names, name changes, location and network observations, node events and the
// state machine that marks nodes offline, degraded and online.
package nodes

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// UnknownCountry and UnknownLocation are the name components of a node whose
// address could not be located.
const (
	UnknownCountry  = "XX"
	UnknownLocation = "UNK"
)

// NameKey is the part of a node name that says where and in what kind of
// network the node is: CC-LOC-TYPE. The running number follows it.
type NameKey struct {
	Country     string
	Location    string
	NetworkType string
}

var (
	countryPattern  = regexp.MustCompile(`^[A-Z]{2}$`)
	locationPattern = regexp.MustCompile(`^[A-Z0-9]{2,5}$`)
	namePattern     = regexp.MustCompile(`^([A-Z]{2})-([A-Z0-9]{2,5})-(DC|RES|MOB|ENT|EDU|UNK)-(\d{3,})$`)
)

// NewNameKey normalizes the three components. Anything that is not a valid
// component becomes its unknown value, so a name is always well formed.
func NewNameKey(country, location string, networkType protocol.NetworkType) NameKey {
	k := NameKey{
		Country:     strings.ToUpper(strings.TrimSpace(country)),
		Location:    strings.ToUpper(strings.TrimSpace(location)),
		NetworkType: strings.ToUpper(strings.TrimSpace(string(networkType))),
	}
	if !countryPattern.MatchString(k.Country) {
		k.Country = UnknownCountry
	}
	if !locationPattern.MatchString(k.Location) {
		k.Location = UnknownLocation
	}
	switch protocol.NetworkType(k.NetworkType) {
	case protocol.NetDatacenter, protocol.NetResidential, protocol.NetMobile, protocol.NetEnterprise, protocol.NetEducation:
	default:
		k.NetworkType = string(protocol.NetUnknown)
	}
	return k
}

// String returns CC-LOC-TYPE.
func (k NameKey) String() string { return k.Country + "-" + k.Location + "-" + k.NetworkType }

// FormatName returns CC-LOC-TYPE-NNN. The number has at least three digits.
func FormatName(k NameKey, seq int) string { return fmt.Sprintf("%s-%03d", k.String(), seq) }

// ParseName splits an automatic node name into its key and running number.
func ParseName(name string) (NameKey, int, bool) {
	m := namePattern.FindStringSubmatch(name)
	if m == nil {
		return NameKey{}, 0, false
	}
	seq := 0
	for _, c := range m[4] {
		seq = seq*10 + int(c-'0')
	}
	return NameKey{Country: m[1], Location: m[2], NetworkType: m[3]}, seq, true
}

// ValidName reports whether name has the form CC-LOC-TYPE-NNN.
func ValidName(name string) bool { return namePattern.MatchString(name) }

// AllocateName takes the next running number of a key. The upsert is atomic,
// so concurrent registrations in the same place never get the same number.
// Inside a transaction the number is returned to the sequence on rollback.
func AllocateName(ctx context.Context, q platform.Querier, k NameKey) (string, error) {
	var seq int
	err := q.QueryRow(ctx, `
		INSERT INTO node_name_sequences (country, location_code, network_type) VALUES ($1, $2, $3)
		ON CONFLICT (country, location_code, network_type)
		DO UPDATE SET next_seq = node_name_sequences.next_seq + 1
		RETURNING next_seq - 1`, k.Country, k.Location, k.NetworkType).Scan(&seq)
	if err != nil {
		return "", fmt.Errorf("nodes: allocate name %s: %w", k, err)
	}
	return FormatName(k, seq), nil
}

const nameConstraint = "nodes_name_key"

// maxNameAttempts bounds the retries when allocated names are already taken
// (only possible when names were written by hand).
const maxNameAttempts = 25

// WithAllocatedName allocates a name and calls use with it inside a
// savepoint. The unique constraint on nodes.name is the final guard: when use
// hits it, the savepoint is rolled back, the number stays consumed and the
// next one is tried.
func WithAllocatedName(ctx context.Context, tx pgx.Tx, k NameKey, use func(ctx context.Context, tx pgx.Tx, name string) error) (string, error) {
	for attempt := 0; attempt < maxNameAttempts; attempt++ {
		name, err := AllocateName(ctx, tx, k)
		if err != nil {
			return "", err
		}
		sp, err := tx.Begin(ctx)
		if err != nil {
			return "", fmt.Errorf("nodes: savepoint: %w", err)
		}
		err = use(ctx, sp, name)
		if err == nil {
			if err := sp.Commit(ctx); err != nil {
				return "", fmt.Errorf("nodes: release savepoint: %w", err)
			}
			return name, nil
		}
		_ = sp.Rollback(ctx)
		if !IsUniqueViolation(err, nameConstraint) {
			return "", err
		}
	}
	return "", fmt.Errorf("nodes: no free name for %s after %d attempts", k, maxNameAttempts)
}

// IsUniqueViolation reports whether err is a unique violation, of the named
// constraint if one is given.
func IsUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return false
	}
	return constraint == "" || pgErr.ConstraintName == constraint
}

const publicIDAlphabet = "abcdefghijklmnopqrstuvwxyz234567"

// NewPublicID returns the anonymized public identifier of a node. It is
// random and derived from nothing that identifies the node or its operator.
func NewPublicID() string { return "np-" + platform.RandomString(10, publicIDAlphabet) }

const claimAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // no 0/O, 1/I/L

// NewClaimCode returns a one-time claim code: 8 groups of 4 readable
// characters.
func NewClaimCode() string {
	raw := platform.RandomString(32, claimAlphabet)
	groups := make([]string, 0, 8)
	for i := 0; i < len(raw); i += 4 {
		groups = append(groups, raw[i:i+4])
	}
	return strings.Join(groups, "-")
}

// HashClaimCode returns the value stored in node_claims.code_hash. Input is
// normalized (trimmed, upper case), so a code typed in lower case matches.
func HashClaimCode(code string) []byte {
	return platform.HashToken(strings.ToUpper(strings.TrimSpace(code)))
}
