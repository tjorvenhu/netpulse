//go:build !linux && !windows && !darwin

package sysinfo

import "time"

func processCPUTime() (time.Duration, bool) { return 0, false }
func processRSS() (int64, bool)             { return 0, false }
func totalMemory() int64                    { return 0 }
func diskFree(string) int64                 { return -1 }
func timeSource() string                    { return "unknown" }
func osRelease() (family, version string)   { return "", "" }
