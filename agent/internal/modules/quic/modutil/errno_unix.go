//go:build unix

package modutil

import (
	"errors"
	"syscall"

	"github.com/tjorvenhu/netpulse/protocol"
)

func classifyErrno(err error) protocol.ErrorClass {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return protocol.ErrNone
	}
	switch errno {
	case syscall.ECONNREFUSED:
		return protocol.ErrConnRefused
	case syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE:
		return protocol.ErrConnReset
	case syscall.ENETUNREACH:
		return protocol.ErrNetUnreachable
	case syscall.EHOSTUNREACH, syscall.EHOSTDOWN:
		return protocol.ErrHostUnreachable
	case syscall.ENETDOWN, syscall.EADDRNOTAVAIL:
		return protocol.ErrLocalNetwork
	case syscall.ETIMEDOUT:
		return protocol.ErrTimeout
	}
	return protocol.ErrNone
}

// IsRefused reports whether err is a "connection refused" socket error. On a
// connected UDP socket it means an ICMP port unreachable came back.
func IsRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED)
}
