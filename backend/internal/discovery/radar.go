package discovery

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// CloudflareRadar reads the outage annotations of Cloudflare Radar
// (GET /radar/annotations/outages) and, optionally, its traffic anomalies
// (GET /radar/traffic_anomalies) into external_signals.
//
// The API needs a token (NETPULSE_CLOUDFLARE_RADAR_TOKEN, sent as a Bearer
// token, never stored). Without it the runner does not start the source and
// reports it as not configured; the connector never produces data of its own.
//
// An annotation names several locations and networks. It becomes one signal
// per location and one per network, so that correlation can match by country
// or ASN; the external id is the annotation id plus the scope. A missing
// endDate means ongoing. Traffic anomalies are automatic detections: only those
// Radar verified (status TP or VERIFIED) are kept unless include_unverified is
// set.
//
// The data is CC BY-NC 4.0. It must not feed a commercial feature, so the
// source is off by default.
type CloudflareRadar struct{}

const RadarTokenEnv = "NETPULSE_CLOUDFLARE_RADAR_TOKEN"

func (CloudflareRadar) ID() string { return "cloudflare_radar" }

func (CloudflareRadar) Describe() SourceInfo {
	return SourceInfo{
		Name:               "Cloudflare Radar",
		Kind:               "outage",
		URL:                "https://api.cloudflare.com/client/v4/radar/",
		License:            "CC BY-NC 4.0",
		LicenseURL:         "https://developers.cloudflare.com/radar/",
		Attribution:        "Source: Cloudflare Radar (CC BY-NC 4.0)",
		CommercialUse:      CommercialForbidden,
		DefaultInterval:    time.Hour,
		DefaultEnabled:     false,
		DefaultReason:      "Implemented but off: a token is required, and the license (CC BY-NC 4.0) forbids commercial use.",
		Implemented:        true,
		MinRequestInterval: time.Second,
		SecretEnv:          []string{RadarTokenEnv},
		RequiresSecret:     true,
	}
}

type radarConfig struct {
	BaseURL           string `json:"base_url"`
	DateRangeDays     int    `json:"date_range_days"`
	PageSize          int    `json:"page_size"`
	MaxPages          int    `json:"max_pages"`
	TrafficAnomalies  *bool  `json:"traffic_anomalies"`
	IncludeUnverified bool   `json:"include_unverified"`
	RetentionDays     int    `json:"retention_days"`
}

const DefaultRadarBaseURL = "https://api.cloudflare.com/client/v4/radar"

func (c *radarConfig) normalize() {
	if c.BaseURL == "" {
		c.BaseURL = DefaultRadarBaseURL
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.DateRangeDays < 1 || c.DateRangeDays > 364 {
		c.DateRangeDays = 14
	}
	if c.PageSize < 10 || c.PageSize > 1000 {
		c.PageSize = 100
	}
	if c.MaxPages < 1 || c.MaxPages > 100 {
		c.MaxPages = 10
	}
	if c.TrafficAnomalies == nil {
		t := true
		c.TrafficAnomalies = &t
	}
	if c.RetentionDays < 1 {
		c.RetentionDays = 90
	}
}

type radarLocation struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type radarASN struct {
	ASN      string        `json:"asn"`
	Name     string        `json:"name"`
	Location radarLocation `json:"location"`
}

type radarAnnotation struct {
	ID               string          `json:"id"`
	DataSource       string          `json:"dataSource"`
	Description      string          `json:"description"`
	EventType        string          `json:"eventType"`
	Scope            string          `json:"scope"`
	StartDate        string          `json:"startDate"`
	EndDate          *string         `json:"endDate"`
	LinkedURL        string          `json:"linkedUrl"`
	Locations        []string        `json:"locations"`
	LocationsDetails []radarLocation `json:"locationsDetails"`
	ASNs             []int64         `json:"asns"`
	ASNsDetails      []radarASN      `json:"asnsDetails"`
	Outage           struct {
		OutageCause string `json:"outageCause"`
		OutageType  string `json:"outageType"`
	} `json:"outage"`
}

type radarAnomaly struct {
	UUID            string         `json:"uuid"`
	Status          string         `json:"status"`
	Type            string         `json:"type"`
	StartDate       string         `json:"startDate"`
	EndDate         *string        `json:"endDate"`
	OutageID        string         `json:"outageId"`
	ASNDetails      *radarASN      `json:"asnDetails"`
	LocationDetails *radarLocation `json:"locationDetails"`
	OriginDetails   *struct {
		Name   string `json:"name"`
		Origin string `json:"origin"`
	} `json:"originDetails"`
	VisibleInDataSources []string `json:"visibleInDataSources"`
}

type radarEnvelope[T any] struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result T `json:"result"`
}

func radarTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func radarEnd(s *string) (*time.Time, bool) {
	if s == nil || *s == "" {
		return nil, true
	}
	t, ok := radarTime(*s)
	if !ok {
		return nil, false
	}
	return &t, true
}

func parseASN(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "AS"), 10, 64)
	if err != nil || n <= 0 || n > math.MaxUint32 {
		return 0
	}
	return n
}

// annotationSignals splits one annotation into one signal per location and
// per network. An annotation with neither gives one signal of scope other.
func annotationSignals(a radarAnnotation, ref string) ([]ExternalSignal, bool) {
	start, ok := radarTime(a.StartDate)
	end, endOK := radarEnd(a.EndDate)
	if a.ID == "" || !ok || !endOK {
		return nil, false
	}
	base := ExternalSignal{
		SignalType: SignalOutage, Title: a.Description, Cause: a.Outage.OutageCause, OutageType: a.Outage.OutageType,
		Datasource: a.DataSource, StartedAt: start, EndedAt: end, URL: a.LinkedURL, SourceRef: ref,
		Raw: map[string]any{"annotation_id": a.ID, "event_type": a.EventType, "scope": a.Scope, "locations": a.Locations, "asns": a.ASNs},
	}
	names := map[string]string{}
	for _, l := range a.LocationsDetails {
		names[normalizeCountry(l.Code)] = l.Name
	}
	var out []ExternalSignal
	seen := map[string]bool{}
	for _, l := range a.Locations {
		cc := normalizeCountry(l)
		if cc == "" || seen[cc] {
			continue
		}
		seen[cc] = true
		s := base
		s.ExternalID, s.Country, s.ScopeCode = "outage:"+a.ID+":"+cc, cc, cc
		s.ScopeType, s.ScopeName = "country", names[cc]
		if a.Outage.OutageType == "REGIONAL" {
			s.ScopeType = "region"
			if a.Scope != "" {
				s.ScopeName = a.Scope
			}
		}
		out = append(out, s)
	}
	details := map[int64]radarASN{}
	for _, d := range a.ASNsDetails {
		if n := parseASN(d.ASN); n > 0 {
			details[n] = d
		}
	}
	asns := append([]int64(nil), a.ASNs...)
	for n := range details {
		asns = append(asns, n)
	}
	for _, n := range asns {
		key := "AS" + strconv.FormatInt(n, 10)
		if n <= 0 || n > math.MaxUint32 || seen[key] {
			continue
		}
		seen[key] = true
		s := base
		s.ExternalID, s.ScopeType, s.ScopeCode, s.ASN = "outage:"+a.ID+":"+key, "asn", strconv.FormatInt(n, 10), n
		if d, ok := details[n]; ok {
			s.ScopeName, s.Country = d.Name, d.Location.Code
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		s := base
		s.ExternalID, s.ScopeType, s.ScopeName = "outage:"+a.ID, "other", a.Scope
		out = append(out, s)
	}
	return out, true
}

func anomalySignal(a radarAnomaly, ref string) (ExternalSignal, bool) {
	start, ok := radarTime(a.StartDate)
	end, endOK := radarEnd(a.EndDate)
	if a.UUID == "" || !ok || !endOK {
		return ExternalSignal{}, false
	}
	s := ExternalSignal{
		ExternalID: "anomaly:" + a.UUID, SignalType: SignalTrafficAnomaly, Status: a.Status, StartedAt: start, EndedAt: end,
		Datasource: strings.Join(a.VisibleInDataSources, ","), SourceRef: ref,
		Raw: map[string]any{"type": a.Type, "outage_id": a.OutageID},
	}
	switch {
	case a.Type == "LOCATION" && a.LocationDetails != nil && normalizeCountry(a.LocationDetails.Code) != "":
		s.ScopeType, s.ScopeCode, s.ScopeName = "country", normalizeCountry(a.LocationDetails.Code), a.LocationDetails.Name
		s.Country = s.ScopeCode
	case a.Type == "AS" && a.ASNDetails != nil && parseASN(a.ASNDetails.ASN) > 0:
		s.ASN = parseASN(a.ASNDetails.ASN)
		s.ScopeType, s.ScopeCode, s.ScopeName = "asn", strconv.FormatInt(s.ASN, 10), a.ASNDetails.Name
		s.Country = a.ASNDetails.Location.Code
	case a.Type == "ORIGIN" && a.OriginDetails != nil && a.OriginDetails.Origin != "":
		s.ScopeType, s.ScopeCode, s.ScopeName = "origin", a.OriginDetails.Origin, a.OriginDetails.Name
	default:
		return ExternalSignal{}, false
	}
	s.Title = s.ScopeName
	return s, true
}

func (c CloudflareRadar) Sync(ctx context.Context, sc *SyncContext) (SyncStats, error) {
	var stats SyncStats
	token := strings.TrimSpace(sc.Secret(RadarTokenEnv))
	if token == "" {
		return stats, fmt.Errorf("%w: %s", ErrMissingSecret, RadarTokenEnv)
	}
	cfg := radarConfig{}
	if err := sc.DecodeConfig(&cfg); err != nil {
		return stats, err
	}
	cfg.normalize()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	info := c.Describe()
	complete := true
	var sigs []ExternalSignal

	skipped := 0
	full, err := radarPages(ctx, sc, cfg, header, "/annotations/outages", func(page radarEnvelope[struct {
		Annotations []radarAnnotation `json:"annotations"`
	}], ref string) int {
		for _, a := range page.Result.Annotations {
			s, ok := annotationSignals(a, ref)
			if !ok {
				skipped++
				continue
			}
			sigs = append(sigs, s...)
		}
		return len(page.Result.Annotations)
	})
	if err != nil {
		return stats, err
	}
	complete = complete && full
	stats.Detail("outage_signals", len(sigs))

	filtered := map[string]bool{}
	if *cfg.TrafficAnomalies {
		n := len(sigs)
		full, err := radarPages(ctx, sc, cfg, header, "/traffic_anomalies", func(page radarEnvelope[struct {
			TrafficAnomalies []radarAnomaly `json:"trafficAnomalies"`
		}], ref string) int {
			for _, a := range page.Result.TrafficAnomalies {
				s, ok := anomalySignal(a, ref)
				if !ok {
					skipped++
					continue
				}
				if !cfg.IncludeUnverified && a.Status != "TP" && a.Status != "VERIFIED" {
					filtered[s.ExternalID] = true
					continue
				}
				sigs = append(sigs, s)
			}
			return len(page.Result.TrafficAnomalies)
		})
		if err != nil {
			return stats, err
		}
		complete = complete && full
		stats.Detail("anomaly_signals", len(sigs)-n)
		stats.Detail("anomalies_unverified_skipped", len(filtered))
	}
	if skipped > 0 {
		stats.Warn("%d entries without id, valid dates or scope skipped", skipped)
	}
	if !complete {
		stats.Warn("more than %d pages, ongoing signals are not ended by absence", cfg.MaxPages)
	}
	return stats, reconcileSignals(ctx, sc, &stats, info, sigs, filtered, nil, complete, time.Duration(cfg.RetentionDays)*24*time.Hour)
}

// radarPages fetches limit/offset pages of one endpoint until a page is not
// full. It reports whether the listing is complete.
func radarPages[T any](ctx context.Context, sc *SyncContext, cfg radarConfig, header http.Header, path string,
	handle func(page radarEnvelope[T], ref string) int) (bool, error) {
	for page := 0; page < cfg.MaxPages; page++ {
		q := url.Values{}
		q.Set("dateRange", strconv.Itoa(cfg.DateRangeDays)+"d")
		q.Set("format", "JSON")
		q.Set("limit", strconv.Itoa(cfg.PageSize))
		q.Set("offset", strconv.Itoa(page*cfg.PageSize))
		ref := cfg.BaseURL + path + "?" + q.Encode()
		var env radarEnvelope[T]
		if _, err := sc.HTTP.GetJSON(ctx, Request{URL: ref, Header: header.Clone(), MaxBytes: 16 << 20, NoCache: true}, &env); err != nil {
			return false, err
		}
		if !env.Success {
			msg := "success is false"
			if len(env.Errors) > 0 {
				msg = clip(env.Errors[0].Message, 200)
			}
			return false, fmt.Errorf("%w: radar %s: %s", ErrMalformedSource, path, msg)
		}
		if n := handle(env, ref); n < cfg.PageSize {
			return true, nil
		}
	}
	return false, nil
}
