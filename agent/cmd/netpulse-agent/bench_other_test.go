//go:build !unix

package main

import (
	"errors"
	"os"
)

// There is no signal to ask a Windows console process to stop from here; the
// caller kills it.
func stopProcess(*os.Process) error { return errors.ErrUnsupported }

func peakRSSBytes(*os.ProcessState) int64 { return 0 }
