//go:build !unix

package update

import "errors"

// Exec is not available on this platform: releases are only announced.
func Exec(string, []string, []string) error {
	return errors.New("update: replacing the process is only supported on Linux")
}
