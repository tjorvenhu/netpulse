//go:build !linux && !windows

package traceroute

import (
	"net/netip"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
)

const notImplemented = "traceroute is implemented for Linux and Windows only"

func openProber(*measure.Env, config, netip.Addr) (prober, error) {
	return nil, &errUnsupported{notImplemented}
}

func capabilities() Caps {
	return Caps{Missing: map[string]string{
		methodICMP: notImplemented, methodUDP: notImplemented, methodTCP: notImplemented,
	}}
}
