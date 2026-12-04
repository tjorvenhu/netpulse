//go:build !unix && !windows

package measure

import (
	"syscall"

	"github.com/tjorvenhu/netpulse/protocol"
)

func classifyErrno(syscall.Errno) protocol.ErrorClass { return protocol.ErrNone }

const (
	ErrnoConnRefused = syscall.Errno(0)
	ErrnoConnReset   = syscall.Errno(0)
	ErrnoNetUnreach  = syscall.Errno(0)
	ErrnoHostUnreach = syscall.Errno(0)
	ErrnoTimedOut    = syscall.Errno(0)
	ErrnoNetDown     = syscall.Errno(0)
)
