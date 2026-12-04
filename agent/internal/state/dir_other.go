//go:build !windows

package state

import "os"

// mkdirPrivate creates the state directory with mode 0700.
func mkdirPrivate(dir string) error { return os.MkdirAll(dir, 0o700) }

// Exposed returns nothing outside Windows: every file in the directory is
// written with mode 0600, whatever the mode of the directory.
func Exposed(string) ([]string, error) { return nil, nil }
