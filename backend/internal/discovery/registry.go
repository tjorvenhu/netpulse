package discovery

// DefaultConnectors returns every connector of the platform, stubs included.
// Which of them run is decided by external_sources.enabled, see
// Runner.EnsureSources and docs/data-sources.md for the defaults.
func DefaultConnectors() []Connector {
	return []Connector{
		PeeringDB{},
		RIRStats{},
		RIPEstat{},
		IANA{},
		CloudRegions{},
		StatusPages{},
		NewIODAStub(),
		NewCloudflareRadarStub(),
	}
}
