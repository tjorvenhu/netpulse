//go:build !linux && !windows

// Package privs handles the one privilege the agent can make use of:
// CAP_NET_RAW, for raw ICMP sockets. Capabilities are a Linux concept; on
// other systems there is nothing to do.
package privs

// RaiseNetRaw does nothing outside Linux.
func RaiseNetRaw() (bool, error) { return false, nil }
