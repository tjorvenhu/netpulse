package engine

import (
	"errors"
	"io/fs"
	"os"
)

// forgetEnrollmentToken runs after a successful enrollment. The token is
// not needed again: the node key identifies the node from now on. A token
// file (NETPULSE_ENROLLMENT_TOKEN_FILE, in the state directory when the
// installer wrote it) is deleted. A token in the configuration cannot be:
// the file belongs to root, so the operator is told to remove the line.
func (e *Engine) forgetEnrollmentToken() {
	if e.cfg.EnrollmentToken == "" {
		return
	}
	path := e.cfg.EnrollmentTokenFile
	if path == "" {
		e.log.Warn("the enrollment token is no longer needed: remove NETPULSE_ENROLLMENT_TOKEN from the configuration")
		return
	}
	switch err := os.Remove(path); {
	case err == nil:
		e.log.Info("enrollment token file deleted, the node key identifies the node from now on", "file", path)
	case errors.Is(err, fs.ErrNotExist):
	default:
		e.log.Warn("the enrollment token is no longer needed, but its file could not be deleted: delete it by hand", "file", path, "error", err.Error())
	}
}
