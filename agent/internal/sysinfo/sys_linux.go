package sysinfo

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Linux reports process times in clock ticks of USER_HZ, which is 100 on
// every architecture Go supports.
const tick = 10 * time.Millisecond

func parseStatCPU(data []byte) (time.Duration, bool) {
	// The second field is the command in parentheses and may itself
	// contain spaces and parentheses: fields are counted after the last ')'.
	i := bytes.LastIndexByte(data, ')')
	if i < 0 {
		return 0, false
	}
	f := bytes.Fields(data[i+1:])
	if len(f) < 13 {
		return 0, false
	}
	utime, err1 := strconv.ParseInt(string(f[11]), 10, 64)
	stime, err2 := strconv.ParseInt(string(f[12]), 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return time.Duration(utime+stime) * tick, true
}

func processCPUTime() (time.Duration, bool) {
	if data, err := os.ReadFile("/proc/self/stat"); err == nil {
		if d, ok := parseStatCPU(data); ok {
			return d, true
		}
	}
	var ru unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), true
}

func parseStatmRSS(data []byte, pageSize int) (int64, bool) {
	f := bytes.Fields(data)
	if len(f) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseInt(string(f[1]), 10, 64)
	if err != nil {
		return 0, false
	}
	return pages * int64(pageSize), true
}

func processRSS() (int64, bool) {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	return parseStatmRSS(data, os.Getpagesize())
}

func parseMemTotal(data []byte) int64 {
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			f := strings.Fields(rest)
			if len(f) >= 1 {
				if kb, err := strconv.ParseInt(f[0], 10, 64); err == nil {
					return kb << 10
				}
			}
		}
	}
	return 0
}

// totalMemory returns the memory the agent can use: the host's RAM, or the
// cgroup limit of the container when that is lower.
func totalMemory() int64 {
	var total int64
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		total = parseMemTotal(data)
	}
	for _, path := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		limit, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
		if err == nil && limit > 0 && (total == 0 || limit < total) {
			total = limit
		}
	}
	return total
}

func diskFree(dir string) int64 {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

// timeSource names the time synchronisation service by the files it leaves
// in well-known places. It does not look at processes. Inside a container
// the host's service is not visible and the answer is "unknown".
func timeSource() string {
	switch {
	case exists("/run/chrony/chronyd.pid") || exists("/run/chronyd.pid") || exists("/var/run/chrony/chronyd.pid"):
		return "chrony"
	case exists("/run/systemd/timesync/synchronized"):
		return "systemd-timesyncd"
	case exists("/run/ntpd.pid") || exists("/var/run/ntpd.pid") || exists("/run/ntp/ntpd.pid"):
		return "ntp"
	}
	return "unknown"
}

func parseOSRelease(data []byte) (family, version string) {
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			family = cleanToken(v)
		case "VERSION_ID":
			version = cleanToken(v)
		}
	}
	return family, version
}

func osRelease() (family, version string) {
	for _, path := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		if data, err := os.ReadFile(path); err == nil {
			return parseOSRelease(data)
		}
	}
	return "", ""
}
