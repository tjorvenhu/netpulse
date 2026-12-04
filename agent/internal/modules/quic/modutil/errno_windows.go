//go:build windows

package modutil

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/tjorvenhu/netpulse/protocol"
)

func classifyErrno(err error) protocol.ErrorClass {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return protocol.ErrNone
	}
	switch errno {
	case windows.WSAECONNREFUSED:
		return protocol.ErrConnRefused
	case windows.WSAECONNRESET, windows.WSAECONNABORTED:
		return protocol.ErrConnReset
	case windows.WSAENETUNREACH:
		return protocol.ErrNetUnreachable
	case windows.WSAEHOSTUNREACH, windows.WSAEHOSTDOWN:
		return protocol.ErrHostUnreachable
	case windows.WSAENETDOWN, windows.WSAEADDRNOTAVAIL:
		return protocol.ErrLocalNetwork
	case windows.WSAETIMEDOUT:
		return protocol.ErrTimeout
	}
	return protocol.ErrNone
}

// IsRefused reports whether err is a "connection refused" socket error. On a
// connected UDP socket Windows reports an ICMP port unreachable as
// WSAECONNRESET.
func IsRefused(err error) bool {
	return errors.Is(err, windows.WSAECONNREFUSED) || errors.Is(err, windows.WSAECONNRESET)
}
