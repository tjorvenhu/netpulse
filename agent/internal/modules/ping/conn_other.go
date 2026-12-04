//go:build !linux

package ping

import (
	"net"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// openDatagram opens an unprivileged ICMP socket where the platform has one
// (macOS). Elsewhere the call fails and the module falls back to raw sockets.
func openDatagram(v6 bool) (net.PacketConn, *ipv4.PacketConn, *ipv6.PacketConn, error) {
	network, addr := "udp4", "0.0.0.0"
	if v6 {
		network, addr = "udp6", "::"
	}
	pc, err := icmp.ListenPacket(network, addr)
	if err != nil {
		return nil, nil, nil, err
	}
	return pc, pc.IPv4PacketConn(), pc.IPv6PacketConn(), nil
}
