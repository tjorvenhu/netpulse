package ingest

import "time"

// QualityThreshold is the value below which a row is stored but left out of
// the rollups (the materialized views filter on quality >= 50).
const QualityThreshold = 50

// QualityInput is everything the quality score of one result depends on.
type QualityInput struct {
	Trust       string        // nodes.trust_level at processing time
	Status      string        // nodes.status at processing time
	Health      string        // nodes.health at processing time
	ClockOffset time.Duration // agent clock minus controller clock when the batch arrived
	Lateness    time.Duration // received_at minus corrected started_at
}

// Quality scores a result from 0 to 100. It starts at 100 and only goes down.
// The rules are documented in docs/architecture/data-quality.md: keep the two
// in step.
func Quality(in QualityInput) uint8 {
	if in.Trust == "quarantined" || in.Trust == "revoked" || in.Status == "quarantined" || in.Status == "revoked" {
		return 0
	}
	q := 100
	switch in.Trust {
	case "pending":
		q -= 20
	case "reduced":
		q -= 40
	}
	offset := in.ClockOffset
	if offset < 0 {
		offset = -offset
	}
	switch {
	case offset >= 60*time.Second:
		q -= 50
	case offset >= 10*time.Second:
		q -= 25
	case offset >= 2*time.Second:
		q -= 10
	}
	switch {
	case in.Lateness >= 6*time.Hour:
		q -= 30
	case in.Lateness >= time.Hour:
		q -= 15
	case in.Lateness >= 10*time.Minute:
		q -= 5
	}
	switch in.Health {
	case "suspicious":
		q -= 60
	case "measurements_failing":
		q -= 30
	case "overloaded":
		q -= 15
	case "stale_config":
		q -= 10
	}
	if q < 0 {
		q = 0
	}
	return uint8(q)
}
