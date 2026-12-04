package discovery

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// IODA reads the outage events of IODA (Internet Outage Detection and
// Analysis, Georgia Tech) from the public API v2 into external_signals.
//
// One request series per entity type: GET /outages/events?from&until
// &entityType&format=codf&limit&page, paged until a page is not full. The API
// returns every event that overlaps the window with its real start (checked
// 2026-12-04: starts are not clipped to "from"), and an event that is still
// going on ends exactly at "until" with overlaps_window true. Such an event is
// stored without an end. The external id is location, datasource, method and
// start, which stay the same while the event grows.
//
// Default off: IODA publishes no terms of use, and every response says "All
// Rights Reserved". An operator who has permission enables the source.
type IODA struct{}

func (IODA) ID() string { return "ioda" }

func (IODA) Describe() SourceInfo {
	return SourceInfo{
		Name:               "IODA (Internet Outage Detection and Analysis)",
		Kind:               "outage",
		URL:                "https://api.ioda.inetintel.cc.gatech.edu/v2/",
		License:            "No published terms. API responses state: Copyright Georgia Tech Research Corporation, All Rights Reserved",
		LicenseURL:         "https://ioda.inetintel.cc.gatech.edu/",
		Attribution:        "Outage signals from IODA, Georgia Tech Internet Intelligence Lab (https://ioda.inetintel.cc.gatech.edu/)",
		CommercialUse:      CommercialUnknown,
		DefaultInterval:    time.Hour,
		DefaultEnabled:     false,
		DefaultReason:      "Implemented but off: no published terms that permit automated third-party use. Enable only with permission from IODA (ioda-info@cc.gatech.edu).",
		Implemented:        true,
		MinRequestInterval: 2 * time.Second,
	}
}

type iodaConfig struct {
	BaseURL       string   `json:"base_url"`
	EntityTypes   []string `json:"entity_types"` // country, asn, region
	LookbackHours int      `json:"lookback_hours"`
	PageSize      int      `json:"page_size"`
	MaxPages      int      `json:"max_pages"`
	MinScore      float64  `json:"min_score"`
	RetentionDays int      `json:"retention_days"`
}

const DefaultIODABaseURL = "https://api.ioda.inetintel.cc.gatech.edu/v2"

func (c *iodaConfig) normalize() error {
	if c.BaseURL == "" {
		c.BaseURL = DefaultIODABaseURL
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if len(c.EntityTypes) == 0 {
		c.EntityTypes = []string{"country", "asn"}
	}
	for _, t := range c.EntityTypes {
		if t != "country" && t != "asn" && t != "region" {
			return fmt.Errorf("discovery: ioda entity type %q is not country, asn or region", t)
		}
	}
	if c.LookbackHours < 1 || c.LookbackHours > 24*14 {
		c.LookbackHours = 24
	}
	if c.PageSize < 10 || c.PageSize > 5000 {
		c.PageSize = 500
	}
	if c.MaxPages < 1 || c.MaxPages > 200 {
		c.MaxPages = 20
	}
	if c.RetentionDays < 1 {
		c.RetentionDays = 90
	}
	return nil
}

type iodaEvent struct {
	Location       string   `json:"location"`
	LocationName   string   `json:"location_name"`
	Start          *int64   `json:"start"`
	Duration       *int64   `json:"duration"`
	Method         string   `json:"method"`
	Datasource     string   `json:"datasource"`
	Score          *float64 `json:"score"`
	OverlapsWindow bool     `json:"overlaps_window"`
}

type iodaEventsResponse struct {
	Type      string      `json:"type"`
	Error     any         `json:"error"`
	Data      []iodaEvent `json:"data"`
	Copyright string      `json:"copyright"`
}

// iodaScope maps an IODA location ("country/BW", "asn/10439", "region/4858",
// "geoasn/6167-4420") to a scope.
func iodaScope(location string) (scopeType, code, country string, asn int64, ok bool) {
	kind, code, found := strings.Cut(location, "/")
	if !found || code == "" {
		return "", "", "", 0, false
	}
	switch kind {
	case "country":
		c := normalizeCountry(code)
		return "country", c, c, 0, c != ""
	case "asn":
		n, err := strconv.ParseInt(code, 10, 64)
		return "asn", code, "", n, err == nil && n > 0 && n <= math.MaxUint32
	case "region":
		return "region", code, "", 0, true
	case "geoasn":
		a, _, _ := strings.Cut(code, "-")
		n, err := strconv.ParseInt(a, 10, 64)
		return "asn_region", code, "", n, err == nil && n > 0 && n <= math.MaxUint32
	}
	return "", "", "", 0, false
}

func iodaSignal(e iodaEvent, until int64, ref string) (ExternalSignal, bool) {
	scope, code, country, asn, ok := iodaScope(e.Location)
	if !ok || e.Start == nil || *e.Start <= 0 || e.Duration == nil || *e.Duration < 0 {
		return ExternalSignal{}, false
	}
	start := time.Unix(*e.Start, 0).UTC()
	sig := ExternalSignal{
		ExternalID: e.Location + "|" + e.Datasource + "|" + e.Method + "|" + strconv.FormatInt(*e.Start, 10),
		SignalType: SignalOutage, ScopeType: scope, ScopeCode: code, ScopeName: e.LocationName, Country: country, ASN: asn,
		Title: e.LocationName, Datasource: e.Datasource, Score: e.Score, StartedAt: start, SourceRef: ref,
		Raw: map[string]any{"location": e.Location, "method": e.Method, "duration": *e.Duration, "overlaps_window": e.OverlapsWindow},
	}
	if e.Score != nil && (math.IsNaN(*e.Score) || math.IsInf(*e.Score, 0)) {
		sig.Score = nil
	}
	// An event that reaches the end of the window is still going on.
	if end := *e.Start + *e.Duration; !(e.OverlapsWindow && end >= until) {
		t := time.Unix(end, 0).UTC()
		sig.EndedAt = &t
	}
	if kind, c, _ := strings.Cut(e.Location, "/"); kind == "country" || kind == "asn" || kind == "region" {
		// The dashboard of IODA, not an API URL.
		sig.URL = "https://ioda.inetintel.cc.gatech.edu/" + kind + "/" + url.PathEscape(c)
	}
	return sig, true
}

func (c IODA) Sync(ctx context.Context, sc *SyncContext) (SyncStats, error) {
	var stats SyncStats
	cfg := iodaConfig{}
	if err := sc.DecodeConfig(&cfg); err != nil {
		return stats, err
	}
	if err := cfg.normalize(); err != nil {
		return stats, err
	}
	now := sc.Now().UTC()
	until := now.Unix()
	from := now.Add(-time.Duration(cfg.LookbackHours) * time.Hour).Unix()
	info := c.Describe()
	var all []ExternalSignal
	var complete []string
	filtered := map[string]bool{}
	for _, et := range cfg.EntityTypes {
		sigs, full, err := c.fetchType(ctx, sc, &stats, cfg, et, from, until, filtered)
		if err != nil {
			return stats, err
		}
		all = append(all, sigs...)
		if full {
			complete = append(complete, et) // entity type and scope type have the same name
		} else {
			stats.Warn("%s: more than %d pages of events, the oldest are kept and ongoing events are not ended by absence", et, cfg.MaxPages)
		}
	}
	stats.Detail("signals", len(all))
	// Absence ends a signal only for entity types whose listing was complete.
	return stats, reconcileSignals(ctx, sc, &stats, info, all, filtered, complete, len(complete) > 0, time.Duration(cfg.RetentionDays)*24*time.Hour)
}

func (IODA) fetchType(ctx context.Context, sc *SyncContext, stats *SyncStats, cfg iodaConfig, entityType string, from, until int64, filtered map[string]bool) ([]ExternalSignal, bool, error) {
	var out []ExternalSignal
	skipped, below := 0, 0
	for page := 0; page < cfg.MaxPages; page++ {
		q := url.Values{}
		q.Set("from", strconv.FormatInt(from, 10))
		q.Set("until", strconv.FormatInt(until, 10))
		q.Set("entityType", entityType)
		q.Set("format", "codf")
		q.Set("limit", strconv.Itoa(cfg.PageSize))
		q.Set("page", strconv.Itoa(page))
		ref := cfg.BaseURL + "/outages/events?" + q.Encode()
		var resp iodaEventsResponse
		if _, err := sc.HTTP.GetJSON(ctx, Request{URL: ref, MaxBytes: 32 << 20, NoCache: true}, &resp); err != nil {
			return nil, false, err
		}
		if resp.Error != nil {
			return nil, false, fmt.Errorf("%w: ioda answered with an error: %v", ErrMalformedSource, clip(fmt.Sprint(resp.Error), 200))
		}
		if resp.Type != "outages.events" {
			return nil, false, fmt.Errorf("%w: ioda response type %q", ErrMalformedSource, clip(resp.Type, 60))
		}
		for _, e := range resp.Data {
			sig, ok := iodaSignal(e, until, ref)
			if !ok {
				skipped++
				continue
			}
			if cfg.MinScore > 0 && (sig.Score == nil || *sig.Score < cfg.MinScore) {
				below++
				filtered[sig.ExternalID] = true
				continue
			}
			out = append(out, sig)
		}
		if len(resp.Data) < cfg.PageSize {
			if skipped > 0 {
				stats.Warn("%s: %d events without a usable location, start or duration skipped", entityType, skipped)
			}
			stats.Detail(entityType+"_below_min_score", below)
			return out, true, nil
		}
	}
	return out, false, nil
}
