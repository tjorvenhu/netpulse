package discovery

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RIPEstat enriches the autonomous systems that have nodes or targets with the
// holder name and the number of announced IPv4 and IPv6 prefixes.
//
// Rules of usage (checked 2026-12-03): at most 8 concurrent requests per
// address, registration above 1000 requests per day, a sourceapp identifier.
// The connector sends one request at a time, two requests per AS number, and
// handles at most max_per_run AS numbers per run: 40 by default, which is 320
// requests per day at the default interval of six hours.
type RIPEstat struct {
	BaseURL string
}

func (RIPEstat) ID() string { return "ripestat" }

func (RIPEstat) Describe() SourceInfo {
	return SourceInfo{
		Name:               "RIPEstat Data API",
		Kind:               "enrichment",
		URL:                "https://stat.ripe.net/docs/data-api/ripestat-data-api",
		License:            "RIPEstat Service Terms and Conditions",
		LicenseURL:         "https://www.ripe.net/about-us/legal/ripestat-service-terms-and-conditions/",
		Attribution:        "Routing data from RIPEstat, RIPE NCC (https://stat.ripe.net/)",
		CommercialUse:      CommercialRestricted,
		DefaultInterval:    6 * time.Hour,
		DefaultEnabled:     true,
		DefaultReason:      "No credentials. The terms cover access by automated means. The run is bounded far below the documented limits.",
		Implemented:        true,
		MinRequestInterval: 500 * time.Millisecond,
	}
}

type ripeStatConfig struct {
	BaseURL   string `json:"base_url"`
	SourceApp string `json:"sourceapp"`
	MaxPerRun int    `json:"max_per_run"`
	// RefreshAfterSec is how long an enrichment stays fresh. Default 7 days.
	RefreshAfterSec int64 `json:"refresh_after_sec"`
}

type ripeStatEnvelope[T any] struct {
	Status         string `json:"status"`
	DataCallStatus string `json:"data_call_status"`
	Data           T      `json:"data"`
}

type ripeASOverview struct {
	Holder    *string `json:"holder"`
	Announced bool    `json:"announced"`
}

type ripeRoutingStatus struct {
	AnnouncedSpace struct {
		V4 struct {
			Prefixes *int `json:"prefixes"`
		} `json:"v4"`
		V6 struct {
			Prefixes *int `json:"prefixes"`
		} `json:"v6"`
	} `json:"announced_space"`
}

func ripeCall[T any](ctx context.Context, sc *SyncContext, cfg ripeStatConfig, call string, asn int64, stats *SyncStats) (T, error) {
	var env ripeStatEnvelope[T]
	q := url.Values{}
	q.Set("resource", "AS"+strconv.FormatInt(asn, 10))
	q.Set("sourceapp", cfg.SourceApp)
	u := cfg.BaseURL + "/" + call + "/data.json?" + q.Encode()
	if _, err := sc.HTTP.GetJSON(ctx, Request{URL: u, NoCache: true}, &env); err != nil {
		return env.Data, err
	}
	if env.Status != "ok" {
		return env.Data, fmt.Errorf("%w: ripestat %s answered status %q", ErrMalformedSource, call, env.Status)
	}
	if strings.HasPrefix(env.DataCallStatus, "deprecated") {
		if stats.Details == nil || stats.Details["deprecated_"+call] == nil {
			stats.Detail("deprecated_"+call, env.DataCallStatus)
			stats.Warn("ripestat data call %s is %s", call, env.DataCallStatus)
		}
	}
	return env.Data, nil
}

func (c RIPEstat) Sync(ctx context.Context, sc *SyncContext) (SyncStats, error) {
	var stats SyncStats
	cfg := ripeStatConfig{BaseURL: c.BaseURL, SourceApp: "netpulse-discovery", MaxPerRun: 40, RefreshAfterSec: 7 * 86400}
	if err := sc.DecodeConfig(&cfg); err != nil {
		return stats, err
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://stat.ripe.net/data"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.MaxPerRun < 1 || cfg.MaxPerRun > 200 {
		cfg.MaxPerRun = 40
	}

	asns, err := sc.Store.ASNsInUse(ctx)
	if err != nil {
		return stats, err
	}
	enriched := map[string]int64{}
	if _, err := sc.State.Get(ctx, "enriched", &enriched); err != nil {
		return stats, err
	}
	now := sc.Now().Unix()
	var due []int64
	inUse := map[string]bool{}
	for _, a := range asns {
		key := strconv.FormatInt(a, 10)
		inUse[key] = true
		if now-enriched[key] >= cfg.RefreshAfterSec {
			due = append(due, a)
		}
	}
	for k := range enriched {
		if !inUse[k] {
			delete(enriched, k) // the state does not grow with AS numbers that are gone
		}
	}
	sort.Slice(due, func(i, j int) bool {
		ei, ej := enriched[strconv.FormatInt(due[i], 10)], enriched[strconv.FormatInt(due[j], 10)]
		if ei != ej {
			return ei < ej
		}
		return due[i] < due[j]
	})
	stats.Detail("asns_in_use", len(asns))
	stats.Detail("asns_due", len(due))
	if len(due) > cfg.MaxPerRun {
		due = due[:cfg.MaxPerRun]
	}

	failed := 0
	var rows, nameOnly []ASRow
	var nameASNs []int64
	var names []string
	for _, asn := range due {
		ov, err := ripeCall[ripeASOverview](ctx, sc, cfg, "as-overview", asn, &stats)
		var rs ripeRoutingStatus
		countsMissing := false
		if err == nil {
			rs, err = ripeCall[ripeRoutingStatus](ctx, sc, cfg, "routing-status", asn, &stats)
			// RIPEstat cannot compute routing-status for the largest networks
			// in time (AS13335 takes more than 90 s, a small AS half a
			// second). The name from as-overview is still worth keeping; the
			// prefix counts keep their old value.
			if err != nil && ctx.Err() == nil && slowAnswer(err) {
				countsMissing, err = true, nil
				stats.Detail("routing_status_timeouts", append(detailInts(stats.Details["routing_status_timeouts"]), asn))
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return stats, ctx.Err()
			}
			failed++
			stats.Warn("AS%d: %v", asn, err)
			var rl *RateLimitedError
			if errors.As(err, &rl) {
				break
			}
			continue
		}
		stats.Seen++
		row := ASRow{ASN: asn}
		if ov.Holder != nil {
			row.OrgName = CleanText(*ov.Holder, 200)
		}
		if p := rs.AnnouncedSpace.V4.Prefixes; p != nil {
			row.PrefixesV4 = strconv.Itoa(*p)
		}
		if p := rs.AnnouncedSpace.V6.Prefixes; p != nil {
			row.PrefixesV6 = strconv.Itoa(*p)
		}
		if countsMissing {
			nameOnly = append(nameOnly, row)
		} else {
			rows = append(rows, row)
		}
		// The holder starts with the registered AS name: "RIPE-NCC-AS Reseaux IP Europeens ...".
		if words := strings.Fields(row.OrgName); len(words) > 0 {
			nameASNs = append(nameASNs, asn)
			names = append(names, words[0])
		}
		enriched[strconv.FormatInt(asn, 10)] = now
	}
	created, updated, err := sc.Store.UpsertASNs(ctx, sc.SourceID, []string{"org_name", "prefixes_v4", "prefixes_v6"}, rows)
	if err != nil {
		return stats, err
	}
	stats.Created, stats.Updated = created, updated
	created, updated, err = sc.Store.UpsertASNs(ctx, sc.SourceID, []string{"org_name"}, nameOnly)
	if err != nil {
		return stats, err
	}
	stats.Created, stats.Updated = stats.Created+created, stats.Updated+updated
	filled, err := sc.Store.FillASNames(ctx, nameASNs, names)
	if err != nil {
		return stats, err
	}
	stats.Detail("names_filled", filled)
	if err := sc.State.Set(ctx, "enriched", enriched); err != nil {
		return stats, err
	}
	if failed > 0 && len(rows)+len(nameOnly) == 0 {
		return stats, fmt.Errorf("discovery: ripestat: every request failed: %s", stats.Warnings[0])
	}
	return stats, nil
}

// slowAnswer reports a request that ran into a time limit, as opposed to one
// the source refused or answered wrongly.
func slowAnswer(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout()
}

func detailInts(v any) []int64 {
	list, _ := v.([]int64)
	return list
}
