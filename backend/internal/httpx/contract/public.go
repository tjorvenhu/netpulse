package contract

import (
	"encoding/json"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// LocalizedText is a generated sentence as a stable key with structured
// params, next to the English field it phrases. A client renders it from its
// dictionary and shows the English field when the key is null or unknown.
type LocalizedText = loctext.LocalizedText

// SiteMeta is GET /api/v1/meta.
type SiteMeta struct {
	Brand        SiteBrand    `json:"brand"`
	URLs         SiteURLs     `json:"urls"`
	Agent        SiteAgent    `json:"agent"`
	Features     SiteFeatures `json:"features"`
	Attributions []SourceRef  `json:"attributions"`
}

type SiteBrand struct {
	Name    string `json:"name"`
	Tagline string `json:"tagline"`
}

type SiteURLs struct {
	Public     string `json:"public"`
	Admin      string `json:"admin"`
	API        string `json:"api"`
	Agent      string `json:"agent"`
	Repository string `json:"repository"`
	Docs       string `json:"docs"`
}

type SiteAgent struct {
	LatestVersion    *string `json:"latest_version"`
	Image            string  `json:"image"`
	InstallScriptURL string  `json:"install_script_url"`
	// InstallPowerShellURL is the Windows install script, served next to
	// install.sh. Empty without an agent URL, like install_script_url.
	InstallPowerShellURL string   `json:"install_ps1_url"`
	Channels             []string `json:"channels"`
}

type SiteFeatures struct {
	PublicRegistration bool `json:"public_registration"`
	Accounts           bool `json:"accounts"`
	DemoMode           bool `json:"demo_mode"`
}

// Overview is GET /api/v1/overview.
type Overview struct {
	Platform      OverviewPlatform      `json:"platform"`
	Observed      OverviewObserved      `json:"observed"`
	Stats         OverviewStats         `json:"stats"`
	Incidents     []IncidentSummary     `json:"incidents"`
	RoutingEvents []RoutingEventSummary `json:"routing_events"`
}

type OverviewPlatform struct {
	State   string  `json:"state"`
	Message *string `json:"message"`
}

type OverviewObserved struct {
	State           string  `json:"state"`
	Basis           string  `json:"basis"`
	ActiveIncidents int     `json:"active_incidents"`
	HighestSeverity *string `json:"highest_severity"`
	// BasisCode and Reporting carry what Basis says, so that a client can
	// phrase it in its own language. Basis stays the English sentence.
	BasisCode string            `json:"basis_code"`
	Reporting ObservedReporting `json:"reporting"`
}

// Basis codes of OverviewObserved.
const (
	BasisPlatformNotOperational = "platform_not_operational"
	BasisNoMeasurements         = "no_measurements"
	BasisInsufficientCoverage   = "insufficient_coverage"
	BasisNoIncidents            = "no_incidents"
	BasisOpenIncidents          = "open_incidents"
)

// ObservedReporting is how much reported in the window behind the state.
type ObservedReporting struct {
	Nodes     int `json:"nodes"`
	Networks  int `json:"networks"`
	Countries int `json:"countries"`
	WindowMin int `json:"window_min"`
}

type OverviewStats struct {
	NodesOnline          int            `json:"nodes_online"`
	NodesTotal           int            `json:"nodes_total"`
	CountriesCovered     int            `json:"countries_covered"`
	NetworksObserved     int            `json:"networks_observed"`
	TargetsMonitored     int            `json:"targets_monitored"`
	MeasurementsPerSec   *float64       `json:"measurements_per_sec"`
	MeasurementsToday    *int64         `json:"measurements_today"`
	ObservedAvailability *float64       `json:"observed_availability"`
	IPv6NodeShare        *float64       `json:"ipv6_node_share"`
	Change24h            OverviewChange `json:"change_24h"`
}

type OverviewChange struct {
	NodesOnline        *float64 `json:"nodes_online"`
	MeasurementsPerSec *float64 `json:"measurements_per_sec"`
}

// TimeseriesResponse is GET /api/v1/timeseries/{metric}.
type TimeseriesResponse struct {
	Range       string       `json:"range"`
	Resolution  string       `json:"resolution"`
	Series      []Series     `json:"series"`
	Annotations []Annotation `json:"annotations"`
}

type Annotation struct {
	IncidentID string         `json:"incident_id"`
	PublicID   string         `json:"public_id"`
	Title      string         `json:"title"`
	TitleText  *LocalizedText `json:"title_text,omitempty"`
	Severity   string         `json:"severity"`
	From       Time           `json:"from"`
	To         *Time          `json:"to"`
}

// GlobeData is GET /api/v1/globe.
type GlobeData struct {
	Cells      []ProbeCell     `json:"cells"`
	Anchors    []GlobePoint    `json:"anchors"`
	Incidents  []GlobeIncident `json:"incidents"`
	Links      []GlobeLink     `json:"links"`
	Facilities []GlobePoint    `json:"facilities"`
	Countries  []CountryState  `json:"countries"`
	BGP        []GlobeBgpEvent `json:"bgp"`
}

type ProbeCell struct {
	ID               string         `json:"id"`
	Lat              float64        `json:"lat"`
	Lon              float64        `json:"lon"`
	Country          *string        `json:"country"`
	Nodes            int            `json:"nodes"`
	Online           int            `json:"online"`
	IPv6             int            `json:"ipv6"`
	NetworkTypes     map[string]int `json:"network_types"`
	LastResultAgeSec *int64         `json:"last_result_age_sec"`
	MedianLatencyMs  *float64       `json:"median_latency_ms"`
	LossPct          *float64       `json:"loss_pct"`
}

type GlobePoint struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Country *string `json:"country"`
	State   string  `json:"state"`
	Href    *string `json:"href"`
}

type GlobeIncident struct {
	ID        string         `json:"id"`
	PublicID  string         `json:"public_id"`
	Title     string         `json:"title"`
	TitleText *LocalizedText `json:"title_text,omitempty"`
	Severity  string         `json:"severity"`
	Status    string         `json:"status"`
	Countries []string       `json:"countries"`
	Lat       *float64       `json:"lat"`
	Lon       *float64       `json:"lon"`
	RadiusKm  *float64       `json:"radius_km"`
}

type GlobeLinkEnd struct {
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	Label string  `json:"label"`
}

type GlobeLink struct {
	From            GlobeLinkEnd `json:"from"`
	To              GlobeLinkEnd `json:"to"`
	Kind            string       `json:"kind"`
	MedianLatencyMs *float64     `json:"median_latency_ms"`
	LossPct         *float64     `json:"loss_pct"`
	State           string       `json:"state"`
	Samples         int64        `json:"samples"`
}

type CountryState struct {
	Code            string   `json:"code"`
	State           string   `json:"state"`
	NodesOnline     int      `json:"nodes_online"`
	ASNs            int      `json:"asns"`
	MedianLatencyMs *float64 `json:"median_latency_ms"`
	LossPct         *float64 `json:"loss_pct"`
	IPv6NodeShare   *float64 `json:"ipv6_node_share"`
	Incidents       int      `json:"incidents"`
	// Suppressed is true when the country holds too few nodes or operators
	// to be described: node counts are then 0 and mean "withheld", and the
	// measured values are null (docs/api/privacy-aggregation.md).
	Suppressed bool `json:"suppressed,omitempty"`
}

type GlobeBgpEvent struct {
	At        Time     `json:"at"`
	Kind      string   `json:"kind"`
	Prefix    string   `json:"prefix"`
	OriginASN int64    `json:"origin_asn"`
	Lat       *float64 `json:"lat"`
	Lon       *float64 `json:"lon"`
	Estimated bool     `json:"estimated"`
}

// IncidentSummary is the list form of an incident.
type IncidentSummary struct {
	ID                string   `json:"id"`
	PublicID          string   `json:"public_id"`
	Title             string   `json:"title"`
	Category          string   `json:"category"`
	Status            string   `json:"status"`
	Severity          string   `json:"severity"`
	Impact            string   `json:"impact"`
	Confidence        float64  `json:"confidence"`
	StartedAt         Time     `json:"started_at"`
	UpdatedAt         Time     `json:"updated_at"`
	ResolvedAt        *Time    `json:"resolved_at"`
	AffectedCountries []string `json:"affected_countries"`
	AffectedASNs      []int64  `json:"affected_asns"`
	AffectedProviders []string `json:"affected_providers"`
	NodesAffected     int      `json:"nodes_affected"`
	NodesObserving    int      `json:"nodes_observing"`
	ASNsAffected      int      `json:"asns_affected"`
	// TitleText is Title as a key with params, null when there is none.
	TitleText *LocalizedText `json:"title_text,omitempty"`
}

// IncidentDetail is GET /api/v1/incidents/{id}.
type IncidentDetail struct {
	IncidentSummary
	Summary        string                   `json:"summary"`
	DetectedAt     Time                     `json:"detected_at"`
	ConfirmedAt    *Time                    `json:"confirmed_at"`
	Analysis       IncidentAnalysis         `json:"analysis"`
	Timeline       []IncidentEvent          `json:"timeline"`
	Evidence       []IncidentEvidence       `json:"evidence"`
	Entities       []IncidentEntity         `json:"entities"`
	Charts         []Series                 `json:"charts"`
	ExternalStatus []IncidentExternalStatus `json:"external_status"`
	// ExternalSignals are the outage signals of external observatories that
	// support the incident. Always with attribution and license.
	ExternalSignals []IncidentExternalSignal `json:"external_signals"`
	// SummaryText is Summary as a key with params, null when there is none.
	SummaryText *LocalizedText `json:"summary_text,omitempty"`
}

type IncidentAnalysis struct {
	Observations   []string `json:"observations"`
	Hypotheses     []string `json:"hypotheses"`
	ConfirmedCause *string  `json:"confirmed_cause"`
	Explanation    []string `json:"explanation"`
	// ObservationsText and HypothesesText run parallel to Observations and
	// Hypotheses: the same length, null where a text has no key. A body
	// that sets the lists drops them, because they no longer match.
	ObservationsText []*LocalizedText `json:"observations_text,omitempty"`
	HypothesesText   []*LocalizedText `json:"hypotheses_text,omitempty"`
}

// DecodeAnalysis reads incidents.analysis into a. The key forms are kept
// only where they still match the English lists. It returns the key form of
// the summary, which is stored in the same object.
func DecodeAnalysis(raw []byte, a *IncidentAnalysis) (summary *LocalizedText) {
	var stored struct {
		IncidentAnalysis
		SummaryText json.RawMessage `json:"summary_text"`
	}
	_ = json.Unmarshal(raw, &stored)
	*a = stored.IncidentAnalysis
	if len(a.ObservationsText) != len(a.Observations) {
		a.ObservationsText = make([]*LocalizedText, len(a.Observations))
	}
	if len(a.HypothesesText) != len(a.Hypotheses) {
		a.HypothesesText = make([]*LocalizedText, len(a.Hypotheses))
	}
	return loctext.Parse(stored.SummaryText)
}

type IncidentEntity struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Label string `json:"label"`
	Role  string `json:"role"`
}

type IncidentExternalStatus struct {
	Provider  string `json:"provider"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	URL       string `json:"url"`
	UpdatedAt Time   `json:"updated_at"`
}

// IncidentExternalSignal is an outage signal of an external observatory
// (IODA, Cloudflare Radar) linked to an incident as supporting evidence. It is
// never shown without Attribution and License: the terms of the source
// require them.
type IncidentExternalSignal struct {
	Source      string  `json:"source"`    // name of the source
	SourceID    string  `json:"source_id"` // ioda, cloudflare_radar
	SignalType  string  `json:"signal_type"`
	ScopeType   string  `json:"scope_type"`
	ScopeName   string  `json:"scope_name"`
	Country     *string `json:"country"`
	ASN         *int64  `json:"asn"`
	Title       string  `json:"title"`
	Status      string  `json:"status"`
	StartedAt   Time    `json:"started_at"`
	EndedAt     *Time   `json:"ended_at"`
	URL         string  `json:"url"`
	License     string  `json:"license"`
	LicenseURL  string  `json:"license_url"`
	Attribution string  `json:"attribution"`
}

type IncidentEvent struct {
	ID        string `json:"id"`
	At        Time   `json:"at"`
	Kind      string `json:"kind"`
	FromValue string `json:"from_value"`
	ToValue   string `json:"to_value"`
	Message   string `json:"message"`
}

type IncidentEvidence struct {
	ID             string `json:"id"`
	At             Time   `json:"at"`
	Kind           string `json:"kind"`
	Classification string `json:"classification"`
	Summary        string `json:"summary"`
	Data           Object `json:"data"`
}

type RoutingEventSummary struct {
	At                Time    `json:"at"`
	Kind              string  `json:"kind"`
	Prefix            *string `json:"prefix"`
	OriginASN         *int64  `json:"origin_asn"`
	OriginName        *string `json:"origin_name"`
	PreviousOriginASN *int64  `json:"previous_origin_asn"`
	Summary           string  `json:"summary"`
	// SummaryText is Summary as a key with params, null when there is none.
	SummaryText *LocalizedText `json:"summary_text,omitempty"`
	Severity    string         `json:"severity"`
	Suspected   bool           `json:"suspected"`
	RPKI        string         `json:"rpki"`
	Country     *string        `json:"country"`
	PeersSeen   int            `json:"peers_seen"`
}

// TargetStats is one row of the DNS, cloud and service lists.
type TargetStats struct {
	TargetID             string   `json:"target_id"`
	Slug                 string   `json:"slug"`
	Name                 string   `json:"name"`
	Category             string   `json:"category"`
	Provider             *string  `json:"provider"`
	HostDisplay          string   `json:"host_display"`
	State                string   `json:"state"`
	MedianLatencyMs      *float64 `json:"median_latency_ms"`
	P95LatencyMs         *float64 `json:"p95_latency_ms"`
	SuccessRate          *float64 `json:"success_rate"`
	SuccessRateChange24h *float64 `json:"success_rate_change_24h"`
	LossPct              *float64 `json:"loss_pct"`
	NodesReporting       int      `json:"nodes_reporting"`
	ASNsReporting        int      `json:"asns_reporting"`
	Measurements         int64    `json:"measurements"`
	Protocols            []string `json:"protocols"`
	IPVersions           []int    `json:"ip_versions"`
}

// TargetDetail is GET /api/v1/targets/{slug}.
type TargetDetail struct {
	TargetStats
	Description   string             `json:"description"`
	Operator      *string            `json:"operator"`
	ASN           *int64             `json:"asn"`
	Anycast       bool               `json:"anycast"`
	Country       *string            `json:"country"`
	Source        *SourceRef         `json:"source"`
	ApprovalBasis string             `json:"approval_basis"`
	ByRegion      []TargetRegionStat `json:"by_region"`
	ByIPVersion   []IPVersionStat    `json:"by_ip_version"`
	ByProtocol    []ProtocolStat     `json:"by_protocol"`
	Errors        []ErrorClassCount  `json:"errors"`
	Incidents     []IncidentSummary  `json:"incidents"`
}

type TargetRegionStat struct {
	Continent       string   `json:"continent"`
	Country         *string  `json:"country"`
	MedianLatencyMs *float64 `json:"median_latency_ms"`
	SuccessRate     *float64 `json:"success_rate"`
	Nodes           int      `json:"nodes"`
}

type IPVersionStat struct {
	IPVersion       int      `json:"ip_version"`
	MedianLatencyMs *float64 `json:"median_latency_ms"`
	SuccessRate     *float64 `json:"success_rate"`
	Nodes           int      `json:"nodes"`
}

type ProtocolStat struct {
	Key             string   `json:"key"`
	MedianLatencyMs *float64 `json:"median_latency_ms"`
	SuccessRate     *float64 `json:"success_rate"`
	Measurements    int64    `json:"measurements"`
}

type ErrorClassCount struct {
	ErrorClass string `json:"error_class"`
	Count      int64  `json:"count"`
}

// CountrySummary is one row of GET /api/v1/countries.
type CountrySummary struct {
	CountryState
	Name          string `json:"name"`
	Continent     string `json:"continent"`
	Networks      int    `json:"networks"`
	CoverageLevel string `json:"coverage_level"`
}

// CountryDetail is GET /api/v1/countries/{code}.
type CountryDetail struct {
	CountrySummary
	Regions         []CountryRegion   `json:"regions"`
	Providers       []CountryProvider `json:"providers"`
	DNS             []TargetStats     `json:"dns"`
	IncidentsOpen   []IncidentSummary `json:"incidents_open"`
	IncidentsRecent []IncidentSummary `json:"incidents_recent"`
}

type CountryRegion struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	NodesOnline int    `json:"nodes_online"`
}

type CountryProvider struct {
	ASN             int64    `json:"asn"`
	Name            string   `json:"name"`
	NodesOnline     int      `json:"nodes_online"`
	NetworkType     string   `json:"network_type"`
	MedianLatencyMs *float64 `json:"median_latency_ms"`
	LossPct         *float64 `json:"loss_pct"`
}

// NetworkSummary is one row of GET /api/v1/networks.
type NetworkSummary struct {
	ASN             int64    `json:"asn"`
	Name            string   `json:"name"`
	OrgName         string   `json:"org_name"`
	Country         *string  `json:"country"`
	NetworkType     string   `json:"network_type"`
	NodesOnline     int      `json:"nodes_online"`
	State           string   `json:"state"`
	MedianLatencyMs *float64 `json:"median_latency_ms"`
	LossPct         *float64 `json:"loss_pct"`
	PrefixesV4      *int64   `json:"prefixes_v4"`
	PrefixesV6      *int64   `json:"prefixes_v6"`
	// Suppressed is true when the network holds too few nodes or operators
	// to be described: nodes_online is then 0 and means "withheld", and the
	// measured values are null.
	Suppressed bool `json:"suppressed,omitempty"`
}

// NetworkDetail is GET /api/v1/networks/{asn}.
type NetworkDetail struct {
	NetworkSummary
	Website         string                `json:"website"`
	RIR             string                `json:"rir"`
	PeeringDBURL    *string               `json:"peeringdb_url"`
	ByIPVersion     []IPVersionStat       `json:"by_ip_version"`
	RoutingEvents   []RoutingEventSummary `json:"routing_events"`
	Incidents       []IncidentSummary     `json:"incidents"`
	RelatedEntities []RelatedEntity       `json:"related_entities"`
}

type RelatedEntity struct {
	Kind string  `json:"kind"`
	Name string  `json:"name"`
	Href *string `json:"href"`
}

// CoverageReport is GET /api/v1/coverage.
type CoverageReport struct {
	Score      float64             `json:"score"`
	Components []CoverageComponent `json:"components"`
	Totals     CoverageTotals      `json:"totals"`
	Gaps       CoverageGaps        `json:"gaps"`
}

type CoverageComponent struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Value       float64 `json:"value"`
	Weight      float64 `json:"weight"`
	Explanation string  `json:"explanation"`
}

type CoverageTotals struct {
	NodesOnline      int `json:"nodes_online"`
	Countries        int `json:"countries"`
	ASNs             int `json:"asns"`
	IPv6Nodes        int `json:"ipv6_nodes"`
	ResidentialNodes int `json:"residential_nodes"`
	MobileNodes      int `json:"mobile_nodes"`
}

type CoverageGaps struct {
	CountriesWithoutNodes     []string                  `json:"countries_without_nodes"`
	UnderrepresentedCountries []UnderrepresentedCountry `json:"underrepresented_countries"`
	OverrepresentedASNs       []OverrepresentedASN      `json:"overrepresented_asns"`
	MissingNetworkTypes       []MissingNetworkType      `json:"missing_network_types"`
	TargetsUnderObserved      []TargetUnderObserved     `json:"targets_under_observed"`
}

type UnderrepresentedCountry struct {
	Code   string `json:"code"`
	Nodes  int    `json:"nodes"`
	Wanted int    `json:"wanted"`
}

type OverrepresentedASN struct {
	ASN   int64   `json:"asn"`
	Name  string  `json:"name"`
	Share float64 `json:"share"`
}

type MissingNetworkType struct {
	Country     string `json:"country"`
	NetworkType string `json:"network_type"`
}

type TargetUnderObserved struct {
	TargetID string `json:"target_id"`
	Name     string `json:"name"`
	Nodes    int    `json:"nodes"`
	Wanted   int    `json:"wanted"`
}

// SessionInfo is returned by the login and session endpoints.
//
// PasswordChangeRequired is true while the account must set a new password
// before anything else is allowed. MFASetupRequired is true in the
// operations center while the role needs a second factor and the account has
// none yet. Both are additive fields.
type SessionInfo struct {
	User                   SessionUser `json:"user"`
	MFAVerified            bool        `json:"mfa_verified"`
	Permissions            []string    `json:"permissions"`
	ExpiresAt              Time        `json:"expires_at"`
	PasswordChangeRequired bool        `json:"password_change_required,omitempty"`
	MFASetupRequired       bool        `json:"mfa_setup_required,omitempty"`
}

type SessionUser struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	Locale      string `json:"locale"`
	MFAEnabled  bool   `json:"mfa_enabled"`
}

// UserSavedView is a saved view of a website account
// (/api/v1/me/saved-views). It belongs to its account only and is never
// shared. Query holds the query parameters of the tool named by Scope.
type UserSavedView struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Name      string `json:"name"`
	Query     Object `json:"query"`
	CreatedAt Time   `json:"created_at"`
	UpdatedAt Time   `json:"updated_at"`
}

// UserSavedViewCreate is the body of POST /me/saved-views.
type UserSavedViewCreate struct {
	Scope string          `json:"scope"`
	Name  string          `json:"name"`
	Query json.RawMessage `json:"query"`
}

// UserSavedViewPatch is the body of PATCH /me/saved-views/{id}. Absent
// fields keep their value.
type UserSavedViewPatch struct {
	Name  *string         `json:"name,omitempty"`
	Query json.RawMessage `json:"query,omitempty"`
}
