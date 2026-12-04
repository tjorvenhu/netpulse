//go:build linux

// Package privs handles the one privilege the agent can make use of:
// CAP_NET_RAW, for raw ICMP sockets. It never asks for anything else and
// works without it.
package privs

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	capNetRaw = 13
	// _LINUX_CAPABILITY_VERSION_3: two 32-bit words per set.
	capVersion3 = 0x20080522
)

type capHeader struct {
	version uint32
	pid     int32
}

type capData struct {
	effective   uint32
	permitted   uint32
	inheritable uint32
}

// RaiseNetRaw makes CAP_NET_RAW effective when the process is permitted to
// hold it but does not yet. That is the case in a container image whose
// binary carries the capability as a permitted-only file capability: an
// unprivileged user then gets it exactly when the container was started with
// NET_RAW, and the binary still starts when it was not. Under systemd
// (AmbientCapabilities) the capability is effective from the start and the
// call does nothing.
//
// It reports whether the capability was raised by this call.
func RaiseNetRaw() (bool, error) {
	hdr := capHeader{version: capVersion3}
	var data [2]capData
	if _, _, errno := syscall.RawSyscall(syscall.SYS_CAPGET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0); errno != 0 {
		return false, fmt.Errorf("capget: %w", errno)
	}
	const bit = uint32(1) << capNetRaw
	if data[0].effective&bit != 0 || data[0].permitted&bit == 0 {
		return false, nil
	}
	data[0].effective |= bit
	// Capabilities belong to a thread. The Go runtime moves goroutines
	// between threads, so every thread has to change.
	if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0); errno != 0 {
		return false, fmt.Errorf("capset: %w", errno)
	}
	return true, nil
}
