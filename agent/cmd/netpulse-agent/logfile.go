package main

import (
	"os"
	"sync"
)

// rotatingFile is the log of the Windows service, which has no console and
// no journal: lines appended to a file that becomes <file>.1 once it passes
// max bytes. One older file is kept, so the log never takes more than twice
// max.
type rotatingFile struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func openRotating(path string, max int64) (*rotatingFile, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	r := &rotatingFile{path: path, max: max, f: f}
	if st, err := f.Stat(); err == nil {
		r.size = st.Size()
	}
	return r, nil
}

// Write appends p. A write is never split across two files.
func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.size > 0 && r.size+int64(len(p)) > r.max {
		r.rotate()
	}
	if r.f == nil {
		return 0, os.ErrClosed
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

// rotate moves the file aside. When that fails (someone holds it open
// without sharing it) the same file grows on, and the next attempt comes
// after another max bytes.
func (r *rotatingFile) rotate() {
	if r.f == nil {
		return
	}
	r.f.Close()
	r.f = nil
	_ = os.Rename(r.path, r.path+".1")
	if f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		r.f, r.size = f, 0
	}
}

// Close closes the file.
func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}
