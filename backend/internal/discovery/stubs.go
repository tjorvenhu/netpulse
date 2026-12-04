package discovery

import (
	"context"
)

// Stub registers a source that is documented but deliberately not imported.
// The runner writes its external_sources row with the license metadata, keeps
// it disabled and answers SyncNow with ErrNotImplemented.
type Stub struct {
	id   string
	info SourceInfo
}

// NewStub returns a stub. Implemented and DefaultEnabled are forced to false.
func NewStub(id string, info SourceInfo) *Stub {
	info.Implemented = false
	info.DefaultEnabled = false
	return &Stub{id: id, info: info}
}

func (s *Stub) ID() string           { return s.id }
func (s *Stub) Describe() SourceInfo { return s.info }
func (s *Stub) Sync(context.Context, *SyncContext) (SyncStats, error) {
	return SyncStats{}, ErrNotImplemented
}
