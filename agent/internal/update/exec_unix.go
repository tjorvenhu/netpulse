//go:build unix

package update

import (
	"context"
	"io"
	"syscall"
)

// exeSuffix ends the file name of a slot binary.
const exeSuffix = ""

// Exec replaces the running process with the slot binary at path, with the
// same arguments and environment. The process ID stays, so the service
// manager keeps supervising it. It returns only on failure. ctx, stdout and
// stderr are not used: the new program keeps the open files of the process.
func Exec(_ context.Context, path string, args, env []string, _, _ io.Writer) (int, error) {
	return 0, syscall.Exec(path, append([]string{path}, args...), env)
}
