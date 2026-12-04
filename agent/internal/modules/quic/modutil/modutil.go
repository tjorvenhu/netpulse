// Package modutil holds the helpers shared by the dns, traceroute, ntp and
// quic modules: strict parameter decoding, target address selection through
// the Guard, error classification and a Guard-pinned UDP socket.
//
// It lives below modules/quic only because that directory belongs to the same
// work package; nothing in here depends on QUIC.
package modutil

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// MaxDetail is the longest ErrorDetail the protocol accepts.
const MaxDetail = 200

// DecodeParams decodes module params strictly: unknown fields and trailing
// data are errors. Empty or null params leave v at its zero value.
func DecodeParams(raw json.RawMessage, v any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("params: %w", err)
	}
	if dec.More() {
		return errors.New("params: trailing data")
	}
	return nil
}

// CheckIPVersion validates Target.IPVersion.
func CheckIPVersion(v int) error {
	if v != 0 && v != 4 && v != 6 {
		return fmt.Errorf("target: ip_version %d is not 0, 4 or 6", v)
	}
	return nil
}

// CheckHostSyntax validates the syntax of a target host: an IP literal
// without zone or a DNS hostname. Whether the address is allowed is decided
// by the Guard at run time, because operator exemptions are not known here.
func CheckHostSyntax(host string) error {
	if host == "" {
		return errors.New("target: host is empty")
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.Zone() != "" {
			return errors.New("target: scoped addresses are not allowed")
		}
		return nil
	}
	return CheckHostname(host)
}

// CheckHostname validates a DNS hostname in presentation format (LDH labels,
// underscore tolerated, IDNs as A-labels).
func CheckHostname(name string) error {
	n := strings.TrimSuffix(name, ".")
	if n == "" || len(n) > 253 {
		return errors.New("hostname: empty or longer than 253 characters")
	}
	for _, label := range strings.Split(n, ".") {
		if len(label) == 0 || len(label) > 63 {
			return errors.New("hostname: label empty or longer than 63 characters")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("hostname: label starts or ends with a hyphen")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			switch {
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
			default:
				return errors.New("hostname: character outside letters, digits, hyphen and underscore")
			}
		}
	}
	return nil
}

// IsIPLiteral reports whether host is an IP address.
func IsIPLiteral(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil
}

// PickAddr resolves the target through the Guard and selects the address to
// measure. Target.IPVersion pins the family; 0 means "either, prefer what the
// node has". A failure comes with the error class to report.
func PickAddr(ctx context.Context, env *measure.Env, target protocol.Target) (netip.Addr, protocol.ErrorClass, error) {
	if env == nil || env.Guard == nil {
		return netip.Addr{}, protocol.ErrInternal, errors.New("no guard configured")
	}
	// Both flags false means the runtime did not detect connectivity yet;
	// the attempt itself then shows what works.
	known := env.HasIPv4 || env.HasIPv6
	switch target.IPVersion {
	case 4:
		if known && !env.HasIPv4 {
			return netip.Addr{}, protocol.ErrLocalNetwork, errors.New("node has no IPv4 connectivity")
		}
	case 6:
		if known && !env.HasIPv6 {
			return netip.Addr{}, protocol.ErrLocalNetwork, errors.New("node has no IPv6 connectivity")
		}
	}
	addrs, err := env.Guard.Resolve(ctx, target.Host, target.IPVersion)
	if err != nil {
		return netip.Addr{}, Classify(err, protocol.ErrDNSOther), err
	}
	for _, a := range addrs {
		a = a.Unmap()
		if !known || (a.Is4() && env.HasIPv4) || (a.Is6() && env.HasIPv6) {
			return a, protocol.ErrNone, nil
		}
	}
	return netip.Addr{}, protocol.ErrNoAddress, errors.New("target has no address in a family this node can reach")
}

// IPVersion returns 4 or 6 for addr.
func IPVersion(addr netip.Addr) int {
	if addr.Unmap().Is4() {
		return 4
	}
	return 6
}

// Budget returns the deadline of a run: the context deadline if there is
// one, otherwise now plus timeout, otherwise now plus fallback.
func Budget(ctx context.Context, timeout, fallback time.Duration) time.Time {
	if d, ok := ctx.Deadline(); ok {
		return d
	}
	if timeout > 0 {
		return time.Now().Add(timeout)
	}
	return time.Now().Add(fallback)
}

// Ms converts a duration to milliseconds with microsecond resolution.
func Ms(d time.Duration) float64 {
	return math.Round(float64(d)/float64(time.Microsecond)) / 1000
}

// Detail turns free text into an ErrorDetail: one line, printable, at most
// MaxDetail bytes.
func Detail(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		if b.Len()+utf8.RuneLen(r) > MaxDetail {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ErrDetail is Detail for an error value.
func ErrDetail(err error) string {
	if err == nil {
		return ""
	}
	return Detail(err.Error())
}

// Fail fills the failure fields of a result that already carries its typed
// detail.
func Fail(res *protocol.Result, class protocol.ErrorClass, detail string) {
	res.Success = false
	res.ErrorClass = class
	res.ErrorDetail = Detail(detail)
}

// IsBlocked reports whether err is a policy refusal.
func IsBlocked(err error) bool { return netguard.IsBlocked(err) }
