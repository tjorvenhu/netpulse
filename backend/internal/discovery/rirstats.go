package discovery

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// RIRStats reads the NRO combined extended delegation file and records the
// registry and the registration country of every assigned AS number.
//
// The file has about 780,000 lines. It is streamed from the on-disk cache and
// written in batches. One conditional request per run, at most one download
// per day (the file is produced daily).
type RIRStats struct {
	URL string
}

const nroStatsURL = "https://ftp.ripe.net/pub/stats/ripencc/nro-stats/latest/nro-delegated-stats"

func (RIRStats) ID() string { return "rir_stats" }

func (RIRStats) Describe() SourceInfo {
	return SourceInfo{
		Name:               "RIR delegation statistics (NRO combined extended file)",
		Kind:               "statistics",
		URL:                nroStatsURL,
		License:            "No common license. Conditions differ per registry (see docs/data-sources.md)",
		LicenseURL:         "https://www.nro.net/about/rirs/statistics/",
		Attribution:        "AS number registrations from the delegation statistics of AFRINIC, APNIC, ARIN, LACNIC and RIPE NCC",
		CommercialUse:      CommercialUnknown,
		DefaultInterval:    24 * time.Hour,
		DefaultEnabled:     true,
		DefaultReason:      "No credentials. The exchange format defines the -latest file name to permit automatic fetching in system jobs. One download per day.",
		Implemented:        true,
		MinRequestInterval: 5 * time.Second,
	}
}

type rirStatsConfig struct {
	URL string `json:"url"`
	// MinCompleteRatio is the share of the announced asn records that must
	// be present, as protection against a truncated download. Default 0.9.
	MinCompleteRatio *float64 `json:"min_complete_ratio"`
	BatchSize        int      `json:"batch_size"`
}

var rirNames = map[string]bool{"afrinic": true, "apnic": true, "arin": true, "lacnic": true, "ripencc": true}

// ParseDelegationStats streams an extended delegation file and calls emit for
// every AS number that is assigned or allocated. It returns the number of asn
// records the header announces, the asn records read and the malformed lines.
func ParseDelegationStats(r io.Reader, emit func(asn int64, country, registry string) error) (announced, records, malformed int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	sawHeader := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "|")
		if !sawHeader {
			// Version line: 2|registry|serial|records|startdate|enddate|UTCoffset
			if len(f) < 7 || !strings.HasPrefix(f[0], "2") {
				return 0, 0, 0, fmt.Errorf("%w: delegation file does not start with a version 2 header", ErrMalformedSource)
			}
			sawHeader = true
			continue
		}
		if len(f) >= 6 && f[1] == "*" && f[len(f)-1] == "summary" {
			if f[2] == "asn" {
				announced, _ = strconv.Atoi(f[4])
			}
			continue
		}
		if len(f) < 7 {
			malformed++
			continue
		}
		if f[2] != "asn" {
			continue
		}
		records++
		start, err1 := strconv.ParseInt(f[3], 10, 64)
		count, err2 := strconv.ParseInt(f[4], 10, 64)
		if err1 != nil || err2 != nil || start < 0 || count < 1 || start+count-1 > 4294967295 {
			malformed++
			continue
		}
		if f[6] != "assigned" && f[6] != "allocated" {
			continue
		}
		reg := strings.ToLower(f[0])
		if !rirNames[reg] || count > 100000 {
			continue
		}
		for i := int64(0); i < count; i++ {
			if err := emit(start+i, f[1], reg); err != nil {
				return announced, records, malformed, err
			}
		}
	}
	if err := sc.Err(); err != nil {
		return announced, records, malformed, fmt.Errorf("%w: %v", ErrMalformedSource, err)
	}
	if !sawHeader {
		return 0, 0, 0, fmt.Errorf("%w: empty delegation file", ErrMalformedSource)
	}
	return announced, records, malformed, nil
}

func (c RIRStats) Sync(ctx context.Context, sc *SyncContext) (SyncStats, error) {
	var stats SyncStats
	cfg := rirStatsConfig{URL: c.URL, BatchSize: 5000}
	if err := sc.DecodeConfig(&cfg); err != nil {
		return stats, err
	}
	if cfg.URL == "" {
		cfg.URL = nroStatsURL
	}
	if cfg.BatchSize < 1 || cfg.BatchSize > 20000 {
		cfg.BatchSize = 5000
	}
	ratio := 0.9
	if cfg.MinCompleteRatio != nil {
		ratio = *cfg.MinCompleteRatio
	}
	resp, err := sc.HTTP.Get(ctx, Request{URL: cfg.URL, MaxBytes: 512 << 20})
	if err != nil {
		return stats, err
	}
	defer resp.Body.Close()
	if resp.Unchanged {
		stats.Detail("not_modified", true)
		return stats, nil
	}

	// Pass 1 validates the whole file before a single row is written.
	announced, records, malformed, err := ParseDelegationStats(resp.Body, func(int64, string, string) error { return nil })
	if err != nil {
		return stats, err
	}
	if records == 0 || float64(malformed) > 0.01*float64(records+malformed) {
		return stats, fmt.Errorf("%w: %d asn records, %d malformed lines", ErrMalformedSource, records, malformed)
	}
	if announced > 0 && float64(records) < ratio*float64(announced) {
		return stats, fmt.Errorf("%w: header announces %d asn records, file has %d (truncated download)", ErrMalformedSource, announced, records)
	}
	seeker, ok := resp.Body.(io.Seeker)
	if !ok {
		return stats, fmt.Errorf("discovery: delegation file body is not seekable")
	}
	if _, err := seeker.Seek(0, io.SeekStart); err != nil {
		return stats, fmt.Errorf("discovery: rewind delegation file: %w", err)
	}

	batch := make([]ASRow, 0, cfg.BatchSize)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		created, updated, err := sc.Store.UpsertASNs(ctx, sc.SourceID, []string{"country", "rir"}, batch)
		stats.Created += created
		stats.Updated += updated
		batch = batch[:0]
		return err
	}
	_, _, _, err = ParseDelegationStats(resp.Body, func(asn int64, cc, reg string) error {
		stats.Seen++
		batch = append(batch, ASRow{ASN: asn, Country: cc, RIR: reg})
		if len(batch) == cap(batch) {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	if err != nil {
		return stats, err
	}
	stats.Detail("asn_records", records)
	stats.Detail("asn_records_announced", announced)
	if malformed > 0 {
		stats.Detail("malformed_lines", malformed)
	}
	return stats, resp.Commit()
}
