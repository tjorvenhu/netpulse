package discovery

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// CloudRegions imports provider regions as cloud_region entities.
//
// Sources, per the research in docs/data-sources.md:
//   - AWS: ip-ranges.json names the live region codes, botocore endpoints.json
//     (Apache-2.0) names them and lists the EC2 endpoint of each region.
//   - Google Cloud: cloud.json names the live region codes (field scope),
//     region-picker regions.json (Apache-2.0) names them.
//   - Hetzner: the Cloud API lists locations with coordinates. It needs a
//     token, so this part only runs when NETPULSE_HETZNER_API_TOKEN is set.
//
// A region code that the IP file lists but the named list does not know is
// not imported (AWS and Google publish prefixes for regions before they are
// announced). Azure, Cloudflare, OVHcloud and DigitalOcean are not imported:
// no stable, public, machine-readable list with usable terms exists.
//
// Endpoint proposals (pending_review only) are made where the provider
// documents a public regional endpoint: the AWS regional EC2 endpoint, taken
// literally from botocore, and the one Hetzner test host named in its docs.
type CloudRegions struct{}

const hetznerTokenEnv = "NETPULSE_HETZNER_API_TOKEN"

func (CloudRegions) ID() string { return "cloud_regions" }

func (CloudRegions) Describe() SourceInfo {
	return SourceInfo{
		Name:               "Cloud provider region lists (AWS, Google Cloud, Hetzner)",
		Kind:               "registry",
		URL:                "https://ip-ranges.amazonaws.com/ip-ranges.json",
		License:            "Mixed: botocore and region-picker Apache-2.0. AWS ip-ranges.json and Google cloud.json carry no license statement",
		LicenseURL:         "https://docs.aws.amazon.com/vpc/latest/userguide/aws-ip-ranges.html",
		Attribution:        "Region lists from AWS, Google Cloud and Hetzner. Region names from botocore and region-picker (Apache-2.0)",
		CommercialUse:      CommercialUnknown,
		DefaultInterval:    7 * 24 * time.Hour,
		DefaultEnabled:     true,
		DefaultReason:      "No credentials for AWS and Google Cloud. Both document programmatic download of their IP range files. One conditional request per file and week.",
		Implemented:        true,
		MinRequestInterval: 2 * time.Second,
		SecretEnv:          []string{hetznerTokenEnv},
	}
}

type cloudRegionsConfig struct {
	Providers        []string `json:"providers"`
	AWSRangesURL     string   `json:"aws_ip_ranges_url"`
	AWSEndpointsURL  string   `json:"aws_endpoints_url"`
	GCPRangesURL     string   `json:"gcp_cloud_url"`
	GCPRegionsURL    string   `json:"gcp_regions_url"`
	HetznerURL       string   `json:"hetzner_locations_url"`
	ProposeEndpoints *bool    `json:"propose_endpoints"`
}

func (c CloudRegions) Sync(ctx context.Context, sc *SyncContext) (SyncStats, error) {
	var stats SyncStats
	cfg := cloudRegionsConfig{
		Providers:       []string{"aws", "gcp", "hetzner"},
		AWSRangesURL:    "https://ip-ranges.amazonaws.com/ip-ranges.json",
		AWSEndpointsURL: "https://raw.githubusercontent.com/boto/botocore/develop/botocore/data/endpoints.json",
		GCPRangesURL:    "https://www.gstatic.com/ipranges/cloud.json",
		GCPRegionsURL:   "https://raw.githubusercontent.com/GoogleCloudPlatform/region-picker/main/data/regions.json",
		HetznerURL:      "https://api.hetzner.cloud/v1/locations",
	}
	if err := sc.DecodeConfig(&cfg); err != nil {
		return stats, err
	}
	propose := cfg.ProposeEndpoints == nil || *cfg.ProposeEndpoints
	tried, failed := 0, 0
	for _, p := range cfg.Providers {
		var err error
		switch p {
		case "aws":
			err = c.syncAWS(ctx, sc, &stats, cfg, propose)
		case "gcp":
			err = c.syncGCP(ctx, sc, &stats, cfg)
		case "hetzner":
			if sc.Secret(hetznerTokenEnv) == "" {
				stats.Detail("hetzner", "skipped: "+hetznerTokenEnv+" is not set")
				continue
			}
			err = c.syncHetzner(ctx, sc, &stats, cfg, propose)
		default:
			err = fmt.Errorf("unknown provider")
		}
		tried++
		if err != nil {
			if ctx.Err() != nil {
				return stats, ctx.Err()
			}
			failed++
			stats.Warn("%s: %v", p, err)
		}
	}
	if tried > 0 && failed == tried {
		return stats, fmt.Errorf("discovery: cloud regions: every provider failed: %s", strings.Join(stats.Warnings, "; "))
	}
	return stats, nil
}

func regionEntity(provider, label, code, description string, providerID uuid.UUID, sourceRef, license string) Entity {
	e := Entity{
		Kind: "cloud_region", Slug: provider + "-" + code, Name: label + " " + code,
		ProviderID:  &providerID,
		ExternalIDs: map[string]any{provider + "_region": code},
		Attributes:  map[string]any{"region_code": code, "description": description},
		SourceRef:   sourceRef, License: license,
	}
	if description != "" {
		e.Name += ", " + description
	}
	if city, ok := cloudGeo[provider][code]; ok {
		lat, lon := city.Lat, city.Lon
		e.City, e.Country, e.Latitude, e.Longitude, e.GeoAccuracyKm = city.City, city.Country, &lat, &lon, i64p(cloudGeoAccuracyKm)
		e.Attributes["geo_source"] = "city of the region, built-in table"
	}
	return e
}

type awsRanges struct {
	SyncToken string `json:"syncToken"`
	Prefixes  []struct {
		Region string `json:"region"`
	} `json:"prefixes"`
	IPv6Prefixes []struct {
		Region string `json:"region"`
	} `json:"ipv6_prefixes"`
}

type botocoreEndpoints struct {
	Partitions []struct {
		Partition string `json:"partition"`
		DNSSuffix string `json:"dnsSuffix"`
		Defaults  struct {
			Hostname string `json:"hostname"`
		} `json:"defaults"`
		Regions map[string]struct {
			Description string `json:"description"`
		} `json:"regions"`
		Services map[string]struct {
			Endpoints map[string]struct {
				Hostname string `json:"hostname"`
			} `json:"endpoints"`
		} `json:"services"`
	} `json:"partitions"`
}

const awsEndpointDoc = "https://docs.aws.amazon.com/general/latest/gr/rande.html"

func (CloudRegions) syncAWS(ctx context.Context, sc *SyncContext, stats *SyncStats, cfg cloudRegionsConfig, propose bool) error {
	var ranges awsRanges
	r1, err := sc.HTTP.GetJSON(ctx, Request{URL: cfg.AWSRangesURL}, &ranges)
	if err != nil {
		return err
	}
	var ep botocoreEndpoints
	r2, err := sc.HTTP.GetJSON(ctx, Request{URL: cfg.AWSEndpointsURL}, &ep)
	if err != nil {
		return err
	}
	if r1.Unchanged && r2.Unchanged {
		stats.Detail("aws_not_modified", true)
		return nil
	}
	live := map[string]bool{}
	for _, p := range ranges.Prefixes {
		live[p.Region] = true
	}
	for _, p := range ranges.IPv6Prefixes {
		live[p.Region] = true
	}
	delete(live, "GLOBAL")
	delete(live, "")
	if len(live) == 0 {
		return fmt.Errorf("%w: ip-ranges.json names no region", ErrMalformedSource)
	}
	providerID, err := sc.Store.EnsureProvider(ctx, sc.SourceID, []string{"aws", "amazon-web-services"}, "Amazon Web Services", "cloud", "https://aws.amazon.com/")
	if err != nil {
		return err
	}
	named := false
	var unnamed []string
	for _, part := range ep.Partitions {
		if part.Partition != "aws" {
			continue // China, GovCloud and the sovereign partitions are separate clouds
		}
		named = true
		for _, code := range sortedBoolKeys(live) {
			reg, ok := part.Regions[code]
			if !ok {
				unnamed = append(unnamed, code)
				continue
			}
			r, err := sc.Store.UpsertEntity(ctx, sc.SourceID, regionEntity("aws", "AWS", code, reg.Description, providerID,
				"ip-ranges.json#"+code, "Region code: AWS ip-ranges.json. Name: botocore, Apache-2.0"))
			if err != nil {
				return err
			}
			stats.add(r)
			if !propose {
				continue
			}
			ec2, ok := part.Services["ec2"].Endpoints[code]
			if !ok {
				continue
			}
			host := ec2.Hostname
			if host == "" {
				host = strings.NewReplacer("{service}", "ec2", "{region}", code, "{dnsSuffix}", part.DNSSuffix).Replace(part.Defaults.Hostname)
			}
			p := TargetProposal{
				Slug: "aws-ec2-" + code, Name: "AWS EC2 endpoint " + code, Category: "cloud", Host: host,
				EntityID: &r.ID, ProviderID: &providerID, Protocols: []string{"tcp", "tls"}, Ports: []int32{443},
				ApprovalBasis: "operator_documented",
				ApprovalNote: "AWS documents regional service endpoints of the form service-code.region-code.amazonaws.com as the public entry point " +
					"of a service in a Region (AWS General Reference, Service endpoints). The host name is taken literally from the botocore " +
					"endpoint data and was not resolved or contacted. Suggested for TCP and TLS reachability on port 443 only, no API requests.",
				SourceRef: "botocore/endpoints.json#ec2/" + code, SourceURL: awsEndpointDoc, License: "Apache-2.0 (botocore)",
				Tags: []string{"cloud-region-endpoint"},
			}
			if city, ok := cloudGeo["aws"][code]; ok {
				lat, lon := city.Lat, city.Lon
				p.City, p.Country, p.Latitude, p.Longitude, p.AccuracyKm = city.City, city.Country, &lat, &lon, i64p(cloudGeoAccuracyKm)
			}
			created, err := sc.Store.ProposeTarget(ctx, sc.SourceID, p)
			if err != nil {
				return err
			}
			if created {
				addDetailCount(stats, "targets_proposed")
			}
		}
	}
	if !named {
		return fmt.Errorf("%w: botocore endpoints.json has no partition aws", ErrMalformedSource)
	}
	if len(unnamed) > 0 {
		stats.Detail("aws_regions_without_name", unnamed)
	}
	if err := r1.Commit(); err != nil {
		return err
	}
	return r2.Commit()
}

func (CloudRegions) syncGCP(ctx context.Context, sc *SyncContext, stats *SyncStats, cfg cloudRegionsConfig) error {
	var ranges struct {
		Prefixes []struct {
			Scope string `json:"scope"`
		} `json:"prefixes"`
	}
	r1, err := sc.HTTP.GetJSON(ctx, Request{URL: cfg.GCPRangesURL}, &ranges)
	if err != nil {
		return err
	}
	var names map[string]struct {
		Name string `json:"name"`
	}
	r2, err := sc.HTTP.GetJSON(ctx, Request{URL: cfg.GCPRegionsURL}, &names)
	if err != nil {
		return err
	}
	if r1.Unchanged && r2.Unchanged {
		stats.Detail("gcp_not_modified", true)
		return nil
	}
	live := map[string]bool{}
	for _, p := range ranges.Prefixes {
		live[p.Scope] = true
	}
	delete(live, "global")
	delete(live, "")
	if len(live) == 0 || len(names) == 0 {
		return fmt.Errorf("%w: cloud.json or regions.json names no region", ErrMalformedSource)
	}
	providerID, err := sc.Store.EnsureProvider(ctx, sc.SourceID, []string{"google-cloud", "gcp", "google-cloud-platform"}, "Google Cloud", "cloud", "https://cloud.google.com/")
	if err != nil {
		return err
	}
	var unnamed []string
	for _, code := range sortedBoolKeys(live) {
		n, ok := names[code]
		if !ok {
			unnamed = append(unnamed, code)
			continue
		}
		// Coordinates come from the built-in city table only. The coordinates in regions.json are
		// maintained by hand upstream and contain sign errors (africa-south1 on 2026-12-03).
		r, err := sc.Store.UpsertEntity(ctx, sc.SourceID, regionEntity("gcp", "Google Cloud", code, CleanText(n.Name, 120), providerID,
			"cloud.json#"+code, "Region code: Google cloud.json. Name: region-picker, Apache-2.0"))
		if err != nil {
			return err
		}
		stats.add(r)
	}
	if len(unnamed) > 0 {
		stats.Detail("gcp_regions_without_name", unnamed)
	}
	if err := r1.Commit(); err != nil {
		return err
	}
	return r2.Commit()
}

// hetznerDocumentedHosts are the test hosts Hetzner names on an official docs
// page (checked 2026-12-03). The other speed hosts answer but are not
// documented, so they are not proposed.
var hetznerDocumentedHosts = map[string]string{"fsn1": "fsn1-speed.hetzner.com"}

const hetznerSpeedDoc = "https://docs.hetzner.com/storage/object-storage/troubleshooting/bandwidth-latency-issues/"

func (CloudRegions) syncHetzner(ctx context.Context, sc *SyncContext, stats *SyncStats, cfg cloudRegionsConfig, propose bool) error {
	var body struct {
		Locations []struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Country     string   `json:"country"`
			City        string   `json:"city"`
			Latitude    *float64 `json:"latitude"`
			Longitude   *float64 `json:"longitude"`
			NetworkZone string   `json:"network_zone"`
		} `json:"locations"`
	}
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+sc.Secret(hetznerTokenEnv))
	if _, err := sc.HTTP.GetJSON(ctx, Request{URL: cfg.HetznerURL, Header: hdr, NoCache: true}, &body); err != nil {
		return err
	}
	if len(body.Locations) == 0 {
		return fmt.Errorf("%w: hetzner returned no locations", ErrMalformedSource)
	}
	providerID, err := sc.Store.EnsureProvider(ctx, sc.SourceID, []string{"hetzner", "hetzner-online"}, "Hetzner", "cloud", "https://www.hetzner.com/")
	if err != nil {
		return err
	}
	for _, l := range body.Locations {
		code := Slugify(l.Name)
		if code == "" {
			stats.Warn("hetzner: location without a name skipped")
			continue
		}
		e := Entity{
			Kind: "cloud_region", Slug: "hetzner-" + code, Name: "Hetzner " + code + ", " + CleanText(l.City, 80), ProviderID: &providerID,
			Country: l.Country, City: CleanText(l.City, 80),
			ExternalIDs: map[string]any{"hetzner_location": code},
			Attributes:  map[string]any{"region_code": code, "description": CleanText(l.Description, 120), "network_zone": l.NetworkZone, "geo_source": "Hetzner Cloud API, city position"},
			SourceRef:   "v1/locations#" + code, License: "No license statement (Hetzner Cloud API)",
		}
		if l.Latitude != nil && l.Longitude != nil {
			e.Latitude, e.Longitude, e.GeoAccuracyKm = l.Latitude, l.Longitude, i64p(25)
		}
		r, err := sc.Store.UpsertEntity(ctx, sc.SourceID, e)
		if err != nil {
			return err
		}
		stats.add(r)
		host, ok := hetznerDocumentedHosts[code]
		if !propose || !ok {
			continue
		}
		created, err := sc.Store.ProposeTarget(ctx, sc.SourceID, TargetProposal{
			Slug: "hetzner-speed-" + code, Name: "Hetzner test file host " + code, Category: "cloud", Host: host,
			EntityID: &r.ID, ProviderID: &providerID, Country: l.Country, City: e.City, Latitude: e.Latitude, Longitude: e.Longitude,
			AccuracyKm: e.GeoAccuracyKm, Protocols: []string{"tcp", "tls"}, Ports: []int32{443},
			ApprovalBasis: "operator_documented",
			ApprovalNote: "Hetzner names this host as its test file host for connectivity checks in its documentation (Object Storage, bandwidth " +
				"and latency issues). The host was not resolved or contacted. Suggested for TCP and TLS reachability only, no downloads.",
			SourceRef: "docs#" + host, SourceURL: hetznerSpeedDoc, Tags: []string{"cloud-region-endpoint"},
		})
		if err != nil {
			return err
		}
		if created {
			addDetailCount(stats, "targets_proposed")
		}
	}
	return nil
}

func sortedBoolKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func addDetailCount(stats *SyncStats, key string) {
	if stats.Details == nil {
		stats.Details = map[string]any{}
	}
	n, _ := stats.Details[key].(int)
	stats.Details[key] = n + 1
}
