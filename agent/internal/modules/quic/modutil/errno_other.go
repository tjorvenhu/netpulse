//go:build !unix && !windows

package modutil

import "github.com/tjorvenhu/netpulse/protocol"

func classifyErrno(error) protocol.ErrorClass { return protocol.ErrNone }

// IsRefused reports whether err is a "connection refused" socket error.
func IsRefused(error) bool { return false }
