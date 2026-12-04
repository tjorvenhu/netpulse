package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// PeeringDB imports facilities, Internet exchanges and networks.
//
// Limits (docs.peeringdb.com, checked 2026-12-03): 20 requests per minute
// without a key, 40 with one. The connector leaves 3.1 s between requests
// without a key and 1.6 s with one, pages with limit and skip, and after the
// first full run only asks for objects changed since the last run.
// Contact objects (poc) and contact fields are never requested or stored.
type PeeringDB struct {
	// BaseURL is the API root. Default https://www.peeringdb.com/api.
	BaseURL string
}

const (
	peeringDBKeyEnv  = "NETPULSE_PEERINGDB_API_KEY"
	peeringDBLicense = "PeeringDB Acceptable Use Policy"
)

func (PeeringDB) ID() string { return "peeringdb" }

func (PeeringDB) Describe() SourceInfo {
	return SourceInfo{
		Name:               "PeeringDB",
		Kind:               "registry",
		URL:                "https://www.peeringdb.com/",
		License:            peeringDBLicense,
		LicenseURL:         "https://www.peeringdb.com/aup",
		Attribution:        "Interconnection data from PeeringDB (https://www.peeringdb.com/)",
		CommercialUse:      CommercialRestricted,
		DefaultInterval:    24 * time.Hour,
		DefaultEnabled:     true,
		DefaultReason:      "Anonymous read access is documented and a local cache with a daily sync is the recommended pattern. Use is limited to Internet operational purposes.",
		Implemented:        true,
		MinRequestInterval: 3100 * time.Millisecond,
		SecretEnv:          []string{peeringDBKeyEnv},
	}
}

type peeringDBConfig struct {
	BaseURL  string   `json:"base_url"`
	PageSize int      `json:"page_size"`
	Objects  []string `json:"objects"` // subset of fac, ix, ixfac, net
	MaxPages int      `json:"max_pages"`
}

type pdbFac struct {
	ID              int64    `json:"id"`
	OrgName         string   `json:"org_name"`
	Name            string   `json:"name"`
	Website         string   `json:"website"`
	City            string   `json:"city"`
	Country         string   `json:"country"`
	State           string   `json:"state"`
	RegionContinent string   `json:"region_continent"`
	Latitude        *float64 `json:"latitude"`
	Longitude       *float64 `json:"longitude"`
	NetCount        int      `json:"net_count"`
	IXCount         int      `json:"ix_count"`
	Status          string   `json:"status"`
}

type pdbIX struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	NameLong        string `json:"name_long"`
	City            string `json:"city"`
	Country         string `json:"country"`
	RegionContinent string `json:"region_continent"`
	Website         string `json:"website"`
	NetCount        int    `json:"net_count"`
	FacCount        int    `json:"fac_count"`
	ProtoIPv6       bool   `json:"proto_ipv6"`
	Status          string `json:"status"`
}

type pdbIXFac struct {
	IXID   int64  `json:"ix_id"`
	FacID  int64  `json:"fac_id"`
	Status string `json:"status"`
}

type pdbNet struct {
	ID       int64  `json:"id"`
	ASN      int64  `json:"asn"`
	Name     string `json:"name"`
	Website  string `json:"website"`
	InfoType string `json:"info_type"`
	Status   string `json:"status"`
}

// PeeringDBNetworkType maps PeeringDB info_type to the platform's network
// type. NSP and Non-Profit say nothing about who sits behind the network, so
// they map to UNK. PeeringDB has no type for mobile networks.
func PeeringDBNetworkType(infoType string) string {
	switch strings.ToLower(strings.TrimSpace(infoType)) {
	case "cable/dsl/isp":
		return "RES"
	case "educational/research":
		return "EDU"
	case "content", "network services", "route server", "route collector":
		return "DC"
	case "enterprise", "government":
		return "ENT"
	}
	return "UNK"
}

func pdbPages[T any](ctx context.Context, sc *SyncContext, base, obj string, since int64, limit, maxPages int, hdr http.Header, fn func([]T) error) error {
	for page := 0; page < maxPages; page++ {
		q := url.Values{}
		q.Set("limit", strconv.Itoa(limit))
		q.Set("skip", strconv.Itoa(page*limit))
		q.Set("depth", "0")
		if since > 0 {
			q.Set("since", strconv.FormatInt(since, 10))
		}
		var env struct {
			Data []T `json:"data"`
		}
		if _, err := sc.HTTP.GetJSON(ctx, Request{URL: base + "/" + obj + "?" + q.Encode(), Header: hdr.Clone(), NoCache: true}, &env); err != nil {
			return err
		}
		if len(env.Data) > 0 {
			if err := fn(env.Data); err != nil {
				return err
			}
		}
		if len(env.Data) < limit {
			return nil
		}
	}
	return fmt.Errorf("discovery: peeringdb %s: more than %d pages", obj, maxPages)
}

func (p PeeringDB) Sync(ctx context.Context, sc *SyncContext) (SyncStats, error) {
	var stats SyncStats
	cfg := peeringDBConfig{BaseURL: p.BaseURL, PageSize: 500, MaxPages: 400, Objects: []string{"fac", "ix", "ixfac", "net"}}
	if err := sc.DecodeConfig(&cfg); err != nil {
		return stats, err
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://www.peeringdb.com/api"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.PageSize < 1 || cfg.PageSize > 2000 {
		cfg.PageSize = 500
	}
	hdr := http.Header{}
	if key := sc.Secret(peeringDBKeyEnv); key != "" {
		hdr.Set("Authorization", "Api-Key "+key)
		sc.HTTP.SetMinInterval(1600 * time.Millisecond)
	}
	stats.Detail("authenticated", hdr.Get("Authorization") != "")

	// Objects changed while the run is in flight are picked up by the next run.
	cursor := sc.Now().Add(-5 * time.Minute).Unix()
	failed := 0
	for _, obj := range cfg.Objects {
		var since int64
		if _, err := sc.State.Get(ctx, "since_"+obj, &since); err != nil {
			return stats, err
		}
		var err error
		switch obj {
		case "fac":
			err = pdbPages(ctx, sc, cfg.BaseURL, obj, since, cfg.PageSize, cfg.MaxPages, hdr, func(rows []pdbFac) error { return p.importFacs(ctx, sc, &stats, rows) })
		case "ix":
			err = pdbPages(ctx, sc, cfg.BaseURL, obj, since, cfg.PageSize, cfg.MaxPages, hdr, func(rows []pdbIX) error { return p.importIXs(ctx, sc, &stats, rows) })
		case "ixfac":
			err = pdbPages(ctx, sc, cfg.BaseURL, obj, since, cfg.PageSize, cfg.MaxPages, hdr, func(rows []pdbIXFac) error { return p.importIXFacs(ctx, sc, &stats, rows) })
		case "net":
			err = pdbPages(ctx, sc, cfg.BaseURL, obj, since, cfg.PageSize, cfg.MaxPages, hdr, func(rows []pdbNet) error { return p.importNets(ctx, sc, &stats, rows) })
		default:
			err = fmt.Errorf("unknown object %q", obj)
		}
		if err != nil {
			if ctx.Err() != nil {
				return stats, ctx.Err()
			}
			failed++
			stats.Warn("%s: %v", obj, err)
			var rl *RateLimitedError
			if errors.As(err, &rl) {
				break // come back with the next scheduled run
			}
			continue
		}
		if err := sc.State.Set(ctx, "since_"+obj, cursor); err != nil {
			return stats, err
		}
	}
	if failed > 0 && failed >= len(cfg.Objects) {
		return stats, fmt.Errorf("discovery: peeringdb: every object type failed: %s", strings.Join(stats.Warnings, "; "))
	}
	return stats, nil
}

func (PeeringDB) importFacs(ctx context.Context, sc *SyncContext, stats *SyncStats, rows []pdbFac) error {
	for _, f := range rows {
		if f.ID <= 0 || strings.TrimSpace(f.Name) == "" {
			stats.Warn("fac: record without id or name skipped")
			continue
		}
		e := Entity{
			Kind: "datacenter", Name: f.Name, Country: f.Country, Continent: ContinentCode(f.RegionContinent),
			RegionName: CleanText(f.State, 80), City: CleanText(f.City, 120), Website: NormalizeWebsite(f.Website),
			ExternalIDs: map[string]any{"peeringdb_fac": f.ID},
			Attributes:  map[string]any{"org_name": CleanText(f.OrgName, 200), "net_count": f.NetCount, "ix_count": f.IXCount},
			SourceRef:   "fac/" + strconv.FormatInt(f.ID, 10), License: peeringDBLicense, Inactive: f.Status == "deleted",
		}
		if f.Latitude != nil && f.Longitude != nil {
			e.Latitude, e.Longitude, e.GeoAccuracyKm = f.Latitude, f.Longitude, i64p(1)
		}
		r, err := sc.Store.UpsertEntity(ctx, sc.SourceID, e)
		if err != nil {
			return err
		}
		stats.add(r)
	}
	return nil
}

func (PeeringDB) importIXs(ctx context.Context, sc *SyncContext, stats *SyncStats, rows []pdbIX) error {
	for _, x := range rows {
		if x.ID <= 0 || strings.TrimSpace(x.Name) == "" {
			stats.Warn("ix: record without id or name skipped")
			continue
		}
		r, err := sc.Store.UpsertEntity(ctx, sc.SourceID, Entity{
			Kind: "ixp", Name: x.Name, Country: x.Country, Continent: ContinentCode(x.RegionContinent),
			City: CleanText(x.City, 120), Website: NormalizeWebsite(x.Website),
			// The exchange record has no coordinates. They come from its facilities (importIXFacs).
			KeepLocation: true,
			ExternalIDs:  map[string]any{"peeringdb_ix": x.ID},
			Attributes: map[string]any{"name_long": CleanText(x.NameLong, 200), "net_count": x.NetCount,
				"fac_count": x.FacCount, "ipv6": x.ProtoIPv6},
			SourceRef: "ix/" + strconv.FormatInt(x.ID, 10), License: peeringDBLicense, Inactive: x.Status == "deleted",
		})
		if err != nil {
			return err
		}
		stats.add(r)
	}
	return nil
}

// importIXFacs gives an exchange without coordinates the position of one of
// its facilities. Accuracy 25 km: an exchange spans several buildings of one
// metro area.
func (PeeringDB) importIXFacs(ctx context.Context, sc *SyncContext, stats *SyncStats, rows []pdbIXFac) error {
	for _, l := range rows {
		if l.Status == "deleted" || l.IXID <= 0 || l.FacID <= 0 {
			continue
		}
		ix, err := sc.Store.FindEntity(ctx, "ixp", "peeringdb_ix", l.IXID)
		if err != nil {
			return err
		}
		if ix == nil || ix.Latitude != nil {
			continue
		}
		fac, err := sc.Store.FindEntity(ctx, "datacenter", "peeringdb_fac", l.FacID)
		if err != nil {
			return err
		}
		if fac == nil || fac.Latitude == nil || fac.Longitude == nil {
			continue
		}
		changed, err := sc.Store.FillEntityLocation(ctx, sc.SourceID, ix.ID, *fac.Latitude, *fac.Longitude, 25,
			"peeringdb_fac:"+strconv.FormatInt(l.FacID, 10))
		if err != nil {
			return err
		}
		if changed {
			stats.Updated++
		}
	}
	return nil
}

func (PeeringDB) importNets(ctx context.Context, sc *SyncContext, stats *SyncStats, rows []pdbNet) error {
	var as []ASRow
	var asns []int64
	var types []string
	for _, n := range rows {
		if n.ASN <= 0 || n.ASN > 4294967295 {
			stats.Warn("net: record without a valid asn skipped")
			continue
		}
		stats.Seen++
		if n.Status == "deleted" {
			continue // the autonomous system still exists, only its PeeringDB record is gone
		}
		as = append(as, ASRow{ASN: n.ASN, Name: CleanText(n.Name, 200), Website: NormalizeWebsite(n.Website),
			PeeringDBID: strconv.FormatInt(n.ID, 10), PeeringDBInfoType: CleanText(n.InfoType, 60)})
		asns = append(asns, n.ASN)
		types = append(types, PeeringDBNetworkType(n.InfoType))
	}
	created, updated, err := sc.Store.UpsertASNs(ctx, sc.SourceID, []string{"name", "website", "peeringdb_id", "peeringdb_info_type"}, as)
	if err != nil {
		return err
	}
	typed, err := sc.Store.SetNetworkTypes(ctx, asns, types)
	if err != nil {
		return err
	}
	stats.Created += created
	stats.Updated += updated
	if stats.Details == nil {
		stats.Details = map[string]any{}
	}
	prev, _ := stats.Details["network_types_set"].(int)
	stats.Details["network_types_set"] = prev + typed
	return nil
}

func i64p(v int64) *int64 { return &v }
