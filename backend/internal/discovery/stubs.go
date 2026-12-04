package discovery

import (
	"context"
	"time"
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

// NewIODAStub: no connector. IODA publishes no terms of use, and every API
// response says "All Rights Reserved" (checked 2026-12-03). Written permission
// from ioda-info@cc.gatech.edu is needed first. See docs/data-sources.md.
func NewIODAStub() *Stub {
	return NewStub("ioda", SourceInfo{
		Name:            "IODA (Internet Outage Detection and Analysis)",
		Kind:            "outage",
		URL:             "https://api.ioda.inetintel.cc.gatech.edu/v2/",
		License:         "No published terms. API responses state: Copyright Georgia Tech Research Corporation, All Rights Reserved",
		LicenseURL:      "https://ioda.inetintel.cc.gatech.edu/",
		Attribution:     "",
		CommercialUse:   CommercialUnknown,
		DefaultInterval: time.Hour,
		DefaultReason:   "Not implemented: no published terms that permit automated third-party use.",
	})
}

// NewCloudflareRadarStub: no connector. Radar data is CC BY-NC 4.0, so it
// must not feed a commercial feature, and the API needs a token. The row
// exists so the license is on record, and it stays disabled.
func NewCloudflareRadarStub() *Stub {
	return NewStub("cloudflare_radar", SourceInfo{
		Name:            "Cloudflare Radar",
		Kind:            "outage",
		URL:             "https://api.cloudflare.com/client/v4/radar/",
		License:         "CC BY-NC 4.0",
		LicenseURL:      "https://developers.cloudflare.com/radar/",
		Attribution:     "Source: Cloudflare Radar (CC BY-NC 4.0)",
		CommercialUse:   CommercialForbidden,
		DefaultInterval: time.Hour,
		SecretEnv:       []string{"NETPULSE_CLOUDFLARE_RADAR_TOKEN"},
		RequiresSecret:  true,
		DefaultReason:   "Not implemented: non-commercial license and a token is required. Never enabled.",
	})
}
