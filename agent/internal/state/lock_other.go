//go:build !unix && !windows

package state

// Platforms without advisory file locks run without the guard against a
// second process.
type lockFile struct{}

func acquireLock(string) (*lockFile, error) { return &lockFile{}, nil }
func (l *lockFile) release() error          { return nil }
