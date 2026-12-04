// Package catalog is the built-in registry content that ships with the
// controller: providers, infrastructure entities, measurable targets and the
// default measurement plans, as YAML files next to this code. The package
// parses and checks them. It does not touch the database (the loader lives in
// package registry) and it does not touch the network.
package catalog

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Every YAML file of the package directory has the same shape (File).
// Unknown keys are an error, so a typo cannot silently drop a budget.
//
//go:embed *.yaml
var catalogFS embed.FS

// File is the shape of one YAML file.
type File struct {
	// Defaults are applied to every target of the file that leaves the
	// field empty. Tags are added, not replaced.
	Defaults  *Target     `yaml:"defaults,omitempty" json:"-"`
	Providers []Provider  `yaml:"providers,omitempty" json:"providers,omitempty"`
	Entities  []Entity    `yaml:"entities,omitempty" json:"entities,omitempty"`
	Targets   []Target    `yaml:"targets,omitempty" json:"targets,omitempty"`
	Plans     []Plan      `yaml:"plans,omitempty" json:"plans,omitempty"`
	Excluded  []Exclusion `yaml:"excluded,omitempty" json:"excluded,omitempty"`
}

// Provider is an organisation that operates infrastructure.
type Provider struct {
	Slug    string `yaml:"slug" json:"slug"`
	Name    string `yaml:"name" json:"name"`
	Kind    string `yaml:"kind" json:"kind"` // isp, cloud, cdn, dns, hosting, transit, ixp_operator, content, research, other
	Website string `yaml:"website" json:"website"`
	// StatusPageURL is the official human-readable status page.
	StatusPageURL string `yaml:"status_page_url,omitempty" json:"status_page_url"`
	// StatusAPIURL is a public machine-readable status feed, if the operator
	// documents one. StatusAPIKind names its format, one of StatusAPIKinds in
	// check.go.
	StatusAPIURL  string `yaml:"status_api_url,omitempty" json:"status_api_url"`
	StatusAPIKind string `yaml:"status_api_kind,omitempty" json:"status_api_kind"`
	Country       string `yaml:"country,omitempty" json:"country"`
}

// Entity is a thing that exists (a resolver service, a root server
// letter, a cloud region). It is never measured by itself: targets point at it.
type Entity struct {
	Kind          string         `yaml:"kind" json:"kind"`
	Slug          string         `yaml:"slug" json:"slug"`
	Name          string         `yaml:"name" json:"name"`
	Provider      string         `yaml:"provider,omitempty" json:"provider"`
	Parent        string         `yaml:"parent,omitempty" json:"parent"` // "kind/slug"
	ASN           int64          `yaml:"asn,omitempty" json:"asn"`
	Country       string         `yaml:"country,omitempty" json:"country"`
	Continent     string         `yaml:"continent,omitempty" json:"continent"`
	RegionName    string         `yaml:"region_name,omitempty" json:"region_name"`
	City          string         `yaml:"city,omitempty" json:"city"`
	Latitude      *float64       `yaml:"latitude,omitempty" json:"latitude"`
	Longitude     *float64       `yaml:"longitude,omitempty" json:"longitude"`
	GeoAccuracyKm int            `yaml:"geo_accuracy_km,omitempty" json:"geo_accuracy_km"`
	Website       string         `yaml:"website,omitempty" json:"website"`
	Attributes    map[string]any `yaml:"attributes,omitempty" json:"attributes"`
	Tags          []string       `yaml:"tags,omitempty" json:"tags"`
	SourceURL     string         `yaml:"source_url,omitempty" json:"source_url"`
}

// TypeConfig is the per-type part of a target's measurement_config.
type TypeConfig struct {
	Params      map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
	IntervalSec int            `yaml:"interval_sec,omitempty" json:"interval_sec,omitempty"`
	Port        int            `yaml:"port,omitempty" json:"port,omitempty"`
}

// Target is a measurable endpoint with its budget and the basis for
// measuring it.
type Target struct {
	Slug          string   `yaml:"slug" json:"slug"`
	Name          string   `yaml:"name" json:"name"`
	Category      string   `yaml:"category,omitempty" json:"category"`
	Provider      string   `yaml:"provider,omitempty" json:"provider"`
	Entity        string   `yaml:"entity,omitempty" json:"entity"` // "kind/slug"
	Host          string   `yaml:"host" json:"host"`
	IPVersion     int      `yaml:"ip_version,omitempty" json:"ip_version"`
	ASN           int64    `yaml:"asn,omitempty" json:"asn"`
	Country       string   `yaml:"country,omitempty" json:"country"`
	Continent     string   `yaml:"continent,omitempty" json:"continent"`
	RegionName    string   `yaml:"region_name,omitempty" json:"region_name"`
	City          string   `yaml:"city,omitempty" json:"city"`
	Latitude      *float64 `yaml:"latitude,omitempty" json:"latitude"`
	Longitude     *float64 `yaml:"longitude,omitempty" json:"longitude"`
	GeoAccuracyKm int      `yaml:"geo_accuracy_km,omitempty" json:"geo_accuracy_km"`
	Scope         string   `yaml:"scope,omitempty" json:"scope"` // global, continental, regional, local
	Anycast       *bool    `yaml:"anycast,omitempty" json:"anycast"`

	Protocols         []string              `yaml:"protocols,omitempty" json:"protocols"`
	Ports             []int                 `yaml:"ports,omitempty" json:"ports"`
	MeasurementConfig map[string]TypeConfig `yaml:"measurement_config,omitempty" json:"measurement_config"`
	Priority          int                   `yaml:"priority,omitempty" json:"priority"`
	MaxRequestsPerMin int                   `yaml:"max_requests_per_min,omitempty" json:"max_requests_per_min"`
	MaxNodes          int                   `yaml:"max_nodes,omitempty" json:"max_nodes"`
	MinNodes          int                   `yaml:"min_nodes,omitempty" json:"min_nodes"`

	// ApprovalBasis: public_service (operated for the public), operator_documented
	// (the operator documents the endpoint for this kind of use),
	// own_infrastructure, explicit_permission.
	ApprovalBasis string   `yaml:"approval_basis,omitempty" json:"approval_basis"`
	ApprovalNote  string   `yaml:"approval_note,omitempty" json:"approval_note"`
	SourceURL     string   `yaml:"source_url,omitempty" json:"source_url"`
	License       string   `yaml:"license,omitempty" json:"license"`
	Tags          []string `yaml:"tags,omitempty" json:"tags"`
}

// Plan is a built-in measurement plan.
type Plan struct {
	Slug            string         `yaml:"slug" json:"slug"`
	Name            string         `yaml:"name" json:"name"`
	Description     string         `yaml:"description,omitempty" json:"description"`
	Status          string         `yaml:"status,omitempty" json:"status"` // default active
	MeasurementType string         `yaml:"measurement_type" json:"measurement_type"`
	Params          map[string]any `yaml:"params,omitempty" json:"params"`
	IntervalSec     int            `yaml:"interval_sec" json:"interval_sec"`
	TimeoutMs       int            `yaml:"timeout_ms,omitempty" json:"timeout_ms"`
	Priority        int            `yaml:"priority,omitempty" json:"priority"`
	Bucket          string         `yaml:"bucket" json:"bucket"`
	TargetSelector  struct {
		Categories  []string `yaml:"categories,omitempty" json:"categories,omitempty"`
		Tags        []string `yaml:"tags,omitempty" json:"tags,omitempty"`
		Countries   []string `yaml:"countries,omitempty" json:"countries,omitempty"`
		TargetSlugs []string `yaml:"target_slugs,omitempty" json:"target_slugs,omitempty"`
	} `yaml:"target_selector,omitempty" json:"target_selector"`
	NodeSelector struct {
		Countries    []string `yaml:"countries,omitempty" json:"countries,omitempty"`
		NetworkTypes []string `yaml:"network_types,omitempty" json:"network_types,omitempty"`
		MinTrust     string   `yaml:"min_trust,omitempty" json:"min_trust,omitempty"`
		RequireIPv6  bool     `yaml:"require_ipv6,omitempty" json:"require_ipv6,omitempty"`
	} `yaml:"node_selector,omitempty" json:"node_selector"`
	NodesPerTarget  int   `yaml:"nodes_per_target" json:"nodes_per_target"`
	MinDistinctASNs int   `yaml:"min_distinct_asns,omitempty" json:"min_distinct_asns"`
	MaxDistanceKm   *int  `yaml:"max_distance_km,omitempty" json:"max_distance_km"`
	IPVersions      []int `yaml:"ip_versions,omitempty" json:"ip_versions"`
}

// Exclusion documents an endpoint that was looked at and deliberately
// left out, so the decision is not lost and not repeated.
type Exclusion struct {
	Name      string `yaml:"name" json:"name"`
	Host      string `yaml:"host,omitempty" json:"host,omitempty"`
	Reason    string `yaml:"reason" json:"reason"`
	SourceURL string `yaml:"source_url,omitempty" json:"source_url,omitempty"`
}

// Catalog is the merged content of all catalog files, with defaults applied.
type Catalog struct {
	Providers []Provider
	Entities  []Entity
	Targets   []Target
	Plans     []Plan
	Excluded  []Exclusion
	// TargetFile maps a target slug to the file it came from.
	TargetFile map[string]string
}

// Embedded parses the catalog that is compiled into the binary.
func Embedded() (*Catalog, error) {
	return Parse(catalogFS, ".")
}

// Parse reads every *.yaml file of dir, applies the file defaults and
// rejects duplicate slugs. It does not touch the network or the database.
func Parse(fsys fs.FS, dir string) (*Catalog, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("catalog: read %s: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	cat := &Catalog{TargetFile: map[string]string{}}
	seenProvider := map[string]string{}
	seenEntity := map[string]string{}
	seenPlan := map[string]string{}
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("catalog: read %s: %w", name, err)
		}
		var file File
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		if err := dec.Decode(&file); err != nil {
			return nil, fmt.Errorf("catalog: parse %s: %w", name, err)
		}
		for _, p := range file.Providers {
			p.Slug = strings.ToLower(strings.TrimSpace(p.Slug))
			if prev, dup := seenProvider[p.Slug]; dup {
				return nil, fmt.Errorf("catalog: provider %q defined in %s and %s", p.Slug, prev, name)
			}
			seenProvider[p.Slug] = name
			cat.Providers = append(cat.Providers, p)
		}
		for _, e := range file.Entities {
			e.Slug = strings.ToLower(strings.TrimSpace(e.Slug))
			key := e.Kind + "/" + e.Slug
			if prev, dup := seenEntity[key]; dup {
				return nil, fmt.Errorf("catalog: entity %q defined in %s and %s", key, prev, name)
			}
			seenEntity[key] = name
			cat.Entities = append(cat.Entities, e)
		}
		for _, t := range file.Targets {
			t.Slug = strings.ToLower(strings.TrimSpace(t.Slug))
			applyTargetDefaults(&t, file.Defaults)
			if prev, dup := cat.TargetFile[t.Slug]; dup {
				return nil, fmt.Errorf("catalog: target %q defined in %s and %s", t.Slug, prev, name)
			}
			cat.TargetFile[t.Slug] = name
			cat.Targets = append(cat.Targets, t)
		}
		for _, p := range file.Plans {
			p.Slug = strings.ToLower(strings.TrimSpace(p.Slug))
			if prev, dup := seenPlan[p.Slug]; dup {
				return nil, fmt.Errorf("catalog: plan %q defined in %s and %s", p.Slug, prev, name)
			}
			seenPlan[p.Slug] = name
			if p.Status == "" {
				p.Status = "active"
			}
			cat.Plans = append(cat.Plans, p)
		}
		cat.Excluded = append(cat.Excluded, file.Excluded...)
	}
	return cat, nil
}

func applyTargetDefaults(t *Target, d *Target) {
	if d == nil {
		return
	}
	if t.Category == "" {
		t.Category = d.Category
	}
	if t.Provider == "" {
		t.Provider = d.Provider
	}
	if t.ASN == 0 {
		t.ASN = d.ASN
	}
	if t.Scope == "" {
		t.Scope = d.Scope
	}
	if t.Anycast == nil && d.Anycast != nil {
		v := *d.Anycast
		t.Anycast = &v
	}
	if len(t.Protocols) == 0 {
		t.Protocols = append([]string(nil), d.Protocols...)
	}
	if len(t.Ports) == 0 {
		t.Ports = append([]int(nil), d.Ports...)
	}
	for typ, cfg := range d.MeasurementConfig {
		if _, ok := t.MeasurementConfig[typ]; ok {
			continue
		}
		if t.MeasurementConfig == nil {
			t.MeasurementConfig = map[string]TypeConfig{}
		}
		t.MeasurementConfig[typ] = cfg
	}
	if t.Priority == 0 {
		t.Priority = d.Priority
	}
	if t.MaxRequestsPerMin == 0 {
		t.MaxRequestsPerMin = d.MaxRequestsPerMin
	}
	if t.MaxNodes == 0 {
		t.MaxNodes = d.MaxNodes
	}
	if t.MinNodes == 0 {
		t.MinNodes = d.MinNodes
	}
	if t.GeoAccuracyKm == 0 {
		t.GeoAccuracyKm = d.GeoAccuracyKm
	}
	if t.ApprovalBasis == "" {
		t.ApprovalBasis = d.ApprovalBasis
	}
	if t.ApprovalNote == "" {
		t.ApprovalNote = d.ApprovalNote
	}
	if t.SourceURL == "" {
		t.SourceURL = d.SourceURL
	}
	if t.License == "" {
		t.License = d.License
	}
	for _, tag := range d.Tags {
		found := false
		for _, have := range t.Tags {
			if have == tag {
				found = true
				break
			}
		}
		if !found {
			t.Tags = append(t.Tags, tag)
		}
	}
}

// Hash is the stable fingerprint of one catalog entry. encoding/json
// writes struct fields in declaration order and map keys sorted, so the hash
// only changes when the entry changes.
func Hash(entry any) string {
	raw, err := json.Marshal(entry)
	if err != nil {
		// Catalog entries are plain data; a failure here is a programming error.
		panic(fmt.Sprintf("catalog: hash: %v", err))
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}
