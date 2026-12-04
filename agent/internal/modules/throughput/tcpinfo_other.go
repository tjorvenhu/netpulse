//go:build !linux

package throughput

import "net"

// tcpRetransmits is not available without privileges outside Linux.
func tcpRetransmits([]net.Conn) *int64 { return nil }
