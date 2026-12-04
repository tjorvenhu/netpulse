package discovery

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/netip"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

// IANA keeps the root server letters and the TLD delegations current.
//
// It reads the root hints (named.root) and the root zone file. It proposes no
// targets: the built-in catalog already carries the root servers. What it
// does is keep the entities in step with the published files and flag every
// difference in the run details (root address changes, TLDs added or removed,
// changed name server sets).
type IANA struct {
	HintsURL string
	ZoneURL  string
}

const (
	ianaHintsURL = "https://www.internic.net/domain/named.root"
	ianaZoneURL  = "https://www.internic.net/domain/root.zone"
	ianaLicense  = "No license statement for the root zone files (not verified)"
)

func (IANA) ID() string { return "iana_root" }

func (IANA) Describe() SourceInfo {
	return SourceInfo{
		Name:               "IANA root hints and root zone",
		Kind:               "registry",
		URL:                "https://www.iana.org/domains/root/files",
		License:            ianaLicense,
		LicenseURL:         "https://www.iana.org/help/licensing-terms",
		Attribution:        "Root zone data from IANA (https://www.iana.org/domains/root)",
		CommercialUse:      CommercialUnknown,
		DefaultInterval:    24 * time.Hour,
		DefaultEnabled:     false,
		DefaultReason:      "No credentials, but no IANA page states a license for the root zone files or a policy for automated retrieval. An administrator enables it.",
		Implemented:        true,
		MinRequestInterval: 2 * time.Second,
	}
}

type ianaConfig struct {
	HintsURL string `json:"hints_url"`
	ZoneURL  string `json:"zone_url"`
	// MinTLDs protects against a truncated zone file. Default 1000.
	MinTLDs *int `json:"min_tlds"`
}

// RootServer is one root letter from the hints file.
type RootServer struct {
	Letter string
	Host   string
	IPv4   string
	IPv6   string
}

// ParseRootHints reads named.root.
func ParseRootHints(r io.Reader) ([]RootServer, error) {
	byHost := map[string]*RootServer{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, ';'); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		host := strings.TrimSuffix(strings.ToLower(f[0]), ".")
		typ, val := strings.ToUpper(f[len(f)-2]), f[len(f)-1]
		if !strings.HasSuffix(host, ".root-servers.net") || len(host) != len("a.root-servers.net") {
			continue
		}
		ip, err := netip.ParseAddr(val)
		if err != nil {
			continue
		}
		rs := byHost[host]
		if rs == nil {
			rs = &RootServer{Letter: host[:1], Host: host}
			byHost[host] = rs
		}
		switch {
		case typ == "A" && ip.Is4():
			rs.IPv4 = ip.String()
		case typ == "AAAA" && ip.Is6():
			rs.IPv6 = ip.String()
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%w: root hints: %v", ErrMalformedSource, err)
	}
	var out []RootServer
	for _, rs := range byHost {
		if rs.IPv4 == "" {
			return nil, fmt.Errorf("%w: root hints: %s has no IPv4 address", ErrMalformedSource, rs.Host)
		}
		out = append(out, *rs)
	}
	if len(out) < 13 {
		return nil, fmt.Errorf("%w: root hints list %d servers, want at least 13", ErrMalformedSource, len(out))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Letter < out[j].Letter })
	return out, nil
}

// TLDDelegation is the delegation of one top-level domain in the root zone.
type TLDDelegation struct {
	TLD         string // ASCII form, lower case, no dot
	Nameservers []string
	DNSSEC      bool // a DS record exists
}

// ParseRootZone streams the root zone file and returns the zone serial and
// the delegations. Only NS and DS records of top-level names are read.
func ParseRootZone(r io.Reader) (serial string, tlds []TLDDelegation, err error) {
	byName := map[string]*TLDDelegation{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 || strings.HasPrefix(f[0], ";") {
			continue
		}
		owner, typ := strings.ToLower(f[0]), strings.ToUpper(f[3])
		if owner == "." {
			if typ == "SOA" && len(f) >= 7 {
				serial = f[6]
			}
			continue
		}
		name := strings.TrimSuffix(owner, ".")
		if name == "" || strings.Contains(name, ".") || (typ != "NS" && typ != "DS") {
			continue
		}
		d := byName[name]
		if d == nil {
			d = &TLDDelegation{TLD: name}
			byName[name] = d
		}
		if typ == "DS" {
			d.DNSSEC = true
		} else {
			d.Nameservers = append(d.Nameservers, strings.TrimSuffix(strings.ToLower(f[4]), "."))
		}
	}
	if err := sc.Err(); err != nil {
		return "", nil, fmt.Errorf("%w: root zone: %v", ErrMalformedSource, err)
	}
	if serial == "" {
		return "", nil, fmt.Errorf("%w: root zone has no SOA record", ErrMalformedSource)
	}
	for _, d := range byName {
		if len(d.Nameservers) == 0 {
			continue
		}
		sort.Strings(d.Nameservers)
		tlds = append(tlds, *d)
	}
	sort.Slice(tlds, func(i, j int) bool { return tlds[i].TLD < tlds[j].TLD })
	return serial, tlds, nil
}

func capList(l []string, n int) []string {
	if len(l) > n {
		return append(l[:n:n], fmt.Sprintf("and %d more", len(l)-n))
	}
	return l
}

func (c IANA) Sync(ctx context.Context, sc *SyncContext) (SyncStats, error) {
	var stats SyncStats
	cfg := ianaConfig{HintsURL: c.HintsURL, ZoneURL: c.ZoneURL}
	if err := sc.DecodeConfig(&cfg); err != nil {
		return stats, err
	}
	if cfg.HintsURL == "" {
		cfg.HintsURL = ianaHintsURL
	}
	if cfg.ZoneURL == "" {
		cfg.ZoneURL = ianaZoneURL
	}
	minTLDs := 1000
	if cfg.MinTLDs != nil {
		minTLDs = *cfg.MinTLDs
	}
	errHints := c.syncHints(ctx, sc, &stats, cfg.HintsURL)
	if errHints != nil {
		if ctx.Err() != nil {
			return stats, ctx.Err()
		}
		stats.Warn("root hints: %v", errHints)
	}
	errZone := c.syncZone(ctx, sc, &stats, cfg.ZoneURL, minTLDs)
	if errZone != nil {
		if ctx.Err() != nil {
			return stats, ctx.Err()
		}
		stats.Warn("root zone: %v", errZone)
	}
	if errHints != nil && errZone != nil {
		return stats, fmt.Errorf("discovery: iana: both files failed: %s", strings.Join(stats.Warnings, "; "))
	}
	return stats, nil
}

func (IANA) syncHints(ctx context.Context, sc *SyncContext, stats *SyncStats, u string) error {
	resp, err := sc.HTTP.Get(ctx, Request{URL: u, MaxBytes: 1 << 20})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.Unchanged {
		stats.Detail("hints_not_modified", true)
		return nil
	}
	servers, err := ParseRootHints(resp.Body)
	if err != nil {
		return err
	}
	var changed, differs []string
	for _, rs := range servers {
		r, err := sc.Store.UpsertEntity(ctx, sc.SourceID, Entity{
			Kind: "dns_root", Slug: rs.Letter + "-root", Name: strings.ToUpper(rs.Letter) + "-Root",
			AltSlugs:     []string{"root-" + rs.Letter, rs.Letter + "-root-servers-net", rs.Letter + "-root-server", rs.Letter},
			KeepLocation: true, // anycast: no single position
			ExternalIDs:  map[string]any{"iana_root": rs.Letter},
			Attributes:   map[string]any{"hostname": rs.Host, "ipv4": rs.IPv4, "ipv6": rs.IPv6},
			Tags:         []string{"anycast", "root"},
			SourceRef:    "named.root#" + rs.Host, License: ianaLicense,
		})
		if err != nil {
			return err
		}
		stats.add(r)
		if !r.Created {
			for _, f := range r.Changed {
				if f == "attr:ipv4" || f == "attr:ipv6" || f == "attr:hostname" {
					changed = append(changed, rs.Letter+":"+strings.TrimPrefix(f, "attr:"))
				}
			}
			for _, f := range r.Preserved {
				if f == "attr:ipv4" || f == "attr:ipv6" {
					differs = append(differs, rs.Letter+":"+strings.TrimPrefix(f, "attr:"))
				}
			}
		}
	}
	if len(changed) > 0 {
		stats.Detail("root_address_changes", changed)
		sc.Log.Warn("discovery: root server addresses changed in the hints file", "changes", changed)
	}
	if len(differs) > 0 {
		// The stored value was edited or comes from the catalog and no longer matches IANA.
		stats.Detail("root_address_differs_from_iana", differs)
		sc.Log.Warn("discovery: stored root server addresses differ from the hints file", "fields", differs)
	}
	return resp.Commit()
}

func (IANA) syncZone(ctx context.Context, sc *SyncContext, stats *SyncStats, u string, minTLDs int) error {
	resp, err := sc.HTTP.Get(ctx, Request{URL: u, MaxBytes: 32 << 20})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.Unchanged {
		stats.Detail("zone_not_modified", true)
		return nil
	}
	serial, tlds, err := ParseRootZone(resp.Body)
	if err != nil {
		return err
	}
	if len(tlds) < minTLDs {
		return fmt.Errorf("%w: root zone lists %d TLDs, expected at least %d (truncated download)", ErrMalformedSource, len(tlds), minTLDs)
	}
	var added, changed, seen []string
	for _, d := range tlds {
		name := "." + d.TLD
		if uni, err := idna.ToUnicode(d.TLD); err == nil && uni != d.TLD {
			name = "." + uni + " (" + d.TLD + ")"
		}
		r, err := sc.Store.UpsertEntity(ctx, sc.SourceID, Entity{
			Kind: "dns_tld", Slug: d.TLD, Name: name, KeepLocation: true,
			ExternalIDs: map[string]any{"iana_tld": d.TLD},
			Attributes:  map[string]any{"tld": d.TLD, "nameservers": d.Nameservers, "dnssec": d.DNSSEC},
			SourceRef:   "root.zone#" + d.TLD, License: ianaLicense,
		})
		if err != nil {
			return err
		}
		stats.add(r)
		seen = append(seen, d.TLD)
		if r.Created {
			added = append(added, d.TLD)
			continue
		}
		for _, f := range r.Changed {
			if f == "attr:nameservers" || f == "attr:dnssec" {
				changed = append(changed, d.TLD)
				break
			}
		}
	}
	removed, err := sc.Store.DeactivateMissing(ctx, sc.SourceID, "dns_tld", "iana_tld", seen)
	if err != nil {
		return err
	}
	stats.Updated += len(removed)
	stats.Detail("zone_serial", serial)
	stats.Detail("tlds", len(tlds))
	var known bool
	if _, err := sc.State.Get(ctx, "zone_imported", &known); err != nil {
		return err
	}
	if known && len(added) > 0 {
		stats.Detail("tlds_added", capList(added, 50))
	}
	if len(changed) > 0 {
		stats.Detail("tld_delegation_changes", capList(changed, 50))
	}
	if len(removed) > 0 {
		stats.Detail("tlds_removed", capList(removed, 50))
	}
	if known && len(added)+len(changed)+len(removed) > 0 {
		sc.Log.Info("discovery: root zone delegations changed", "serial", serial, "added", len(added), "changed", len(changed), "removed", len(removed))
	}
	if err := sc.State.Set(ctx, "zone_imported", true); err != nil {
		return err
	}
	return resp.Commit()
}
