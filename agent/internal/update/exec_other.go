//go:build !unix && !windows

package update

import (
	"context"
	"errors"
	"io"
)

// exeSuffix ends the file name of a slot binary.
const exeSuffix = ""

// Exec is not available on this platform: releases are only announced.
func Exec(context.Context, string, []string, []string, io.Writer, io.Writer) (int, error) {
	return 0, errors.New("update: starting a staged release is only supported on Linux and Windows")
}
