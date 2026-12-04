//go:build unix

package update

import "syscall"

// Exec replaces the running process with the slot binary at path, with the
// same arguments and environment. The process ID stays, so the service
// manager keeps supervising it. It returns only on failure.
func Exec(path string, args, env []string) error {
	return syscall.Exec(path, append([]string{path}, args...), env)
}
