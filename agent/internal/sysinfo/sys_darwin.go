package sysinfo

import (
	"time"

	"golang.org/x/sys/unix"
)

func processCPUTime() (time.Duration, bool) {
	var ru unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), true
}

// The resident set size needs the Mach task API, which is not reachable
// without cgo. The caller falls back to the Go runtime's figure.
func processRSS() (int64, bool) { return 0, false }

func totalMemory() int64 {
	v, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0
	}
	return int64(v)
}

func diskFree(dir string) int64 {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func timeSource() string { return "unknown" }

func osRelease() (family, version string) {
	v, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return "macos", ""
	}
	return "macos", cleanToken(v)
}
