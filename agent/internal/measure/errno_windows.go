package measure

import (
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/tjorvenhu/netpulse/protocol"
)

func classifyErrno(e syscall.Errno) protocol.ErrorClass {
	switch e {
	case windows.WSAECONNREFUSED:
		return protocol.ErrConnRefused
	case windows.WSAECONNRESET, windows.WSAECONNABORTED:
		return protocol.ErrConnReset
	case windows.WSAENETUNREACH:
		return protocol.ErrNetUnreachable
	case windows.WSAEHOSTUNREACH, windows.WSAEHOSTDOWN:
		return protocol.ErrHostUnreachable
	case windows.WSAETIMEDOUT:
		return protocol.ErrTimeout
	case windows.WSAENETDOWN, windows.WSAEADDRNOTAVAIL:
		return protocol.ErrLocalNetwork
	}
	return protocol.ErrNone
}

// Platform errnos behind the error classes, exported for classification tests.
const (
	ErrnoConnRefused = windows.WSAECONNREFUSED
	ErrnoConnReset   = windows.WSAECONNRESET
	ErrnoNetUnreach  = windows.WSAENETUNREACH
	ErrnoHostUnreach = windows.WSAEHOSTUNREACH
	ErrnoTimedOut    = windows.WSAETIMEDOUT
	ErrnoNetDown     = windows.WSAENETDOWN
)
