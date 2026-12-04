//go:build unix

package measure

import (
	"syscall"

	"github.com/tjorvenhu/netpulse/protocol"
)

func classifyErrno(e syscall.Errno) protocol.ErrorClass {
	switch e {
	case syscall.ECONNREFUSED:
		return protocol.ErrConnRefused
	case syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE:
		return protocol.ErrConnReset
	case syscall.ENETUNREACH:
		return protocol.ErrNetUnreachable
	case syscall.EHOSTUNREACH, syscall.EHOSTDOWN:
		return protocol.ErrHostUnreachable
	case syscall.ETIMEDOUT:
		return protocol.ErrTimeout
	case syscall.ENETDOWN, syscall.EADDRNOTAVAIL:
		return protocol.ErrLocalNetwork
	}
	return protocol.ErrNone
}

// Platform errnos behind the error classes, exported for classification tests.
const (
	ErrnoConnRefused = syscall.ECONNREFUSED
	ErrnoConnReset   = syscall.ECONNRESET
	ErrnoNetUnreach  = syscall.ENETUNREACH
	ErrnoHostUnreach = syscall.EHOSTUNREACH
	ErrnoTimedOut    = syscall.ETIMEDOUT
	ErrnoNetDown     = syscall.ENETDOWN
)
