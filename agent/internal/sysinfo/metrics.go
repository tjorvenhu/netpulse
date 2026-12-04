// Package sysinfo finds out what the agent needs to know about its own
// process and host: resource use of the process, and the capabilities the
// controller needs to assign measurements.
//
// It deliberately collects nothing that identifies the operator: no
// hostname, no user names, no process list, no interface names, no MAC
// addresses, no Wi-Fi names.
package sysinfo

import (
	"math"
	"runtime"
	"sync"
	"time"
)

// Sampler measures CPU share and memory of the agent process.
type Sampler struct {
	now func() time.Time

	mu      sync.Mutex
	lastCPU time.Duration
	lastAt  time.Time
}

// NewSampler returns a sampler. The first sample covers the time since
// start.
func NewSampler(now func() time.Time, start time.Time) *Sampler {
	if now == nil {
		now = time.Now
	}
	return &Sampler{now: now, lastAt: start}
}

// Sample returns the CPU time used since the previous sample as a percentage
// of one core, and the resident memory in MB. A value the platform cannot
// provide is zero for CPU and the Go runtime's own figure for memory.
func (s *Sampler) Sample() (cpuPercent, rssMB float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if cpu, ok := processCPUTime(); ok {
		if wall := now.Sub(s.lastAt); wall > 0 && cpu >= s.lastCPU {
			cpuPercent = math.Round(float64(cpu-s.lastCPU)/float64(wall)*10000) / 100
		}
		s.lastCPU, s.lastAt = cpu, now
	}
	rss, ok := processRSS()
	if !ok {
		rss = runtimeMemory()
	}
	return cpuPercent, math.Round(float64(rss)/(1<<20)*100) / 100
}

// runtimeMemory is the fallback where the OS figure is not available without
// cgo: memory the Go runtime holds from the OS. It misses memory outside the
// runtime, which a pure Go binary barely has.
func runtimeMemory() int64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.Sys - m.HeapReleased)
}
