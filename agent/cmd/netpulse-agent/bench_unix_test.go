//go:build unix

package main

import (
	"os"
	"runtime"
	"syscall"
)

func stopProcess(p *os.Process) error { return p.Signal(syscall.SIGTERM) }

// peakRSSBytes returns the largest resident set the kernel recorded for the
// finished process.
func peakRSSBytes(ps *os.ProcessState) int64 {
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return int64(ru.Maxrss) // bytes
	}
	return int64(ru.Maxrss) << 10 // kilobytes
}
