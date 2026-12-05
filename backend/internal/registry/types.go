// Package registry is the target registry of the controller: providers,
// infrastructure entities (things that exist), targets (endpoints that may be
// measured), the review workflow that decides what becomes measurable, the
// blocklist, and the loader of the built-in catalog.
//
// An entity is never measurable by itself. Only a target is, and only when it
// is approved, enabled, passes validation and is not on the blocklist. See
// docs/targets.md.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Deps are the dependencies of the registry service.
type Deps struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger
	// Now is the clock. nil selects time.Now.
	Now func() time.Time
	// Resolver is used by Revalidate to check what a hostname resolves to.
	// nil skips that part of the validation (the agents still check every
	// address at connect time).
	Resolver HostResolver
	// OnPlanChange is called after a change that the scheduler should react
	// to, with the reason "target_change" or "plan_change". It must not
	// block. Typically scheduler.Service.Trigger.
	OnPlanChange func(reason string)
}

// HostResolver is the part of net.Resolver the registry needs.
type HostResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

var (
	ErrNotFound = errors.New("registry: not found")
	// ErrConflict is returned for a slug or a (host, ip_version) pair that
	// already exists. Use errors.As with *ConflictError for the other row.
	ErrConflict = errors.New("registry: conflict")
	// ErrInvalid is returned for input that does not pass validation. Use
	// errors.As with *ValidationError for the fields.
	ErrInvalid = errors.New("registry: invalid")
	// ErrTransition is returned for a status change the workflow does not allow.
	ErrTransition = errors.New("registry: transition not allowed")
	// ErrForbidden is returned when the actor may not do this (reversing an
	// opt-out needs an administrator).
	ErrForbidden = errors.New("registry: forbidden")
)

// FieldError is one problem of an input field. Message is English; the API
// layer translates by Field and Code where it shows them.
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ValidationError lists every problem of an input.
type ValidationError struct {
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		parts = append(parts, f.Field+": "+f.Message)
	}
	return "registry: invalid: " + strings.Join(parts, "; ")
}

func (e *ValidationError) Is(target error) bool { return target == ErrInvalid }

// ConflictError names the row that is in the way.
type ConflictError struct {
	What       string // "slug" or "host"
	ExistingID string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("registry: conflict: a row with this %s exists (%s)", e.What, e.ExistingID)
}

func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

// Actor is who performs a change. UserID is empty for the system (catalog
// loader, discovery, blocklist automation).
type Actor struct {
	UserID string
	// Admin is true for administrators. Only they may reverse an opt-out.
	Admin bool
}

// System is the actor of automatic changes.
var System = Actor{}

// Origins of a target. They decide the status a new target starts with.
const (
	OriginAdmin     = "admin"     // created by an operator: pending_review
	OriginCatalog   = "catalog"   // built-in catalog: approved, basis documented per entry
	OriginDiscovery = "discovery" // found by a sync (PeeringDB, anchors): pending_review
	OriginCommunity = "community" // suggested by a community member: pending_review, basis community_submitted
	OriginAnchor    = "anchor"    // a platform anchor node (SyncAnchors): approved, basis own_infrastructure
)

// Target statuses.
const (
	StatusPendingReview = "pending_review"
	StatusApproved      = "approved"
	StatusRejected      = "rejected"
	StatusDisabled      = "disabled"
	StatusOptedOut      = "opted_out"
)

// Review actions (target_reviews.action).
const (
	ActionSubmitted = "submitted"
	ActionApproved  = "approved"
	ActionRejected  = "rejected"
	ActionDisabled  = "disabled"
	ActionEnabled   = "enabled"
	ActionEdited    = "edited"
	ActionMerged    = "merged"
	ActionOptedOut  = "opted_out"
	ActionValidated = "validated"
)

// Vocabularies of the schema's CHECK constraints.
var (
	TargetCategories = []string{"dns_resolver", "dns_root", "dns_tld", "dns_authoritative", "cloud", "cdn", "ixp", "isp", "service", "anchor", "ntp", "reference", "test", CategoryThroughput}
	TargetScopes     = []string{"global", "continental", "regional", "local"}
	ApprovalBases    = []string{"public_service", "operator_documented", "own_infrastructure", "explicit_permission", "community_submitted"}
	ProviderKinds    = []string{"isp", "cloud", "cdn", "dns", "hosting", "transit", "ixp_operator", "content", "research", "other"}
	EntityKinds      = []string{"dns_resolver", "dns_root", "dns_tld", "dns_authoritative", "isp", "cloud_provider", "cloud_region", "cloud_zone",
		"datacenter", "ixp", "transit", "cdn", "service", "anchor", "submarine_cable", "status_page"}
)

// Budget bounds a target may be given. They are deliberately far below what
// any public service would notice.
const (
	MaxTargetRequestsPerMin = 600
	MaxTargetNodes          = 500
)

// Ref points at another row.
type Ref struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// EntityRef points at an infrastructure entity.
type EntityRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// SourceRef points at the external source a row came from.
type SourceRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	License string `json:"license"`
}

// ProviderInput holds the fields of a provider that can be set from outside.
type ProviderInput struct {
	Slug          string  `json:"slug"`
	Name          string  `json:"name"`
	Kind          string  `json:"kind"`
	Website       string  `json:"website"`
	StatusPageURL string  `json:"status_page_url"`
	StatusAPIURL  string  `json:"status_api_url"`
	StatusAPIKind string  `json:"status_api_kind"`
	Country       *string `json:"country"`
}

// Provider is an organisation that operates infrastructure.
type Provider struct {
	ID string `json:"id"`
	ProviderInput
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// EntityInput holds the fields of an infrastructure entity that can be set
// from outside.
type EntityInput struct {
	Kind          string          `json:"kind"`
	Slug          string          `json:"slug"`
	Name          string          `json:"name"`
	ProviderID    string          `json:"provider_id,omitempty"`
	ParentID      string          `json:"parent_id,omitempty"`
	ASN           *int64          `json:"asn"`
	Country       *string         `json:"country"`
	Continent     *string         `json:"continent"`
	RegionName    string          `json:"region_name"`
	City          string          `json:"city"`
	Latitude      *float64        `json:"latitude"`
	Longitude     *float64        `json:"longitude"`
	GeoAccuracyKm *int            `json:"geo_accuracy_km"`
	Website       string          `json:"website"`
	ExternalIDs   json.RawMessage `json:"external_ids"`
	Attributes    json.RawMessage `json:"attributes"`
	Tags          []string        `json:"tags"`
	SourceID      string          `json:"source_id,omitempty"`
	SourceRef     string          `json:"source_ref"`
	License       string          `json:"license"`
	Active        bool            `json:"active"`
}

// Entity is a thing that exists on the Internet: a resolver service, a root
// server letter, a cloud region, an exchange. It carries no permission to
// measure anything.
type Entity struct {
	ID string `json:"id"`
	EntityInput
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TypeConfig is the per-type part of targets.measurement_config. Params are
// laid over the params of the plan that measures the target (the target
// wins). IntervalSec can only make a plan slower. Port picks one of the
// target's ports for the type.
type TypeConfig struct {
	Params      json.RawMessage `json:"params,omitempty"`
	IntervalSec int             `json:"interval_sec,omitempty"`
	Port        int             `json:"port,omitempty"`
}

// TargetInput holds the fields of a target that can be set from outside.
type TargetInput struct {
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	Category      string   `json:"category"`
	ProviderID    string   `json:"provider_id,omitempty"`
	EntityID      string   `json:"entity_id,omitempty"`
	Host          string   `json:"host"`
	IPVersion     int      `json:"ip_version"`
	ASN           *int64   `json:"asn"`
	Country       *string  `json:"country"`
	Continent     *string  `json:"continent"`
	RegionName    string   `json:"region_name"`
	City          string   `json:"city"`
	Latitude      *float64 `json:"latitude"`
	Longitude     *float64 `json:"longitude"`
	GeoAccuracyKm *int     `json:"geo_accuracy_km"`
	Scope         string   `json:"scope"`
	Anycast       bool     `json:"anycast"`
	IsAnchor      bool     `json:"is_anchor"`
	AnchorNodeID  string   `json:"anchor_node_id,omitempty"`

	Protocols         []string              `json:"protocols"`
	Ports             []int                 `json:"ports"`
	MeasurementConfig map[string]TypeConfig `json:"measurement_config"`
	Priority          int                   `json:"priority"`
	MaxRequestsPerMin int                   `json:"max_requests_per_min"`
	MaxNodes          int                   `json:"max_nodes"`
	MinNodes          int                   `json:"min_nodes"`

	ApprovalBasis string   `json:"approval_basis"`
	ApprovalNote  string   `json:"approval_note"`
	SourceID      string   `json:"source_id,omitempty"`
	SourceRef     string   `json:"source_ref"`
	SourceURL     string   `json:"source_url"`
	License       string   `json:"license"`
	Tags          []string `json:"tags"`
}

// Target is a measurable endpoint. Its JSON form follows the AdminTarget
// shape of the API contract without the "live" block, which the API layer
// adds from the scheduler and the measurement store.
type Target struct {
	ID string `json:"id"`
	TargetInput
	Provider *Ref       `json:"provider"`
	Entity   *EntityRef `json:"entity"`
	Source   *SourceRef `json:"source"`

	Status           string     `json:"status"`
	Enabled          bool       `json:"enabled"`
	LastValidatedAt  *time.Time `json:"last_validated_at"`
	ValidationStatus string     `json:"validation_status"`
	ValidationDetail string     `json:"validation_detail"`
	MergedInto       string     `json:"merged_into,omitempty"`
	CreatedBy        string     `json:"created_by,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// Measurable reports whether the scheduler may plan the target. The
// blocklist is checked on top of this by the scheduler on every run.
func (t *Target) Measurable() bool {
	return t.Status == StatusApproved && t.Enabled && t.ValidationStatus != "failing" && t.MergedInto == ""
}

// BlocklistInput is a new blocklist entry.
type BlocklistInput struct {
	Kind        string     `json:"kind"`
	Value       string     `json:"value"`
	Reason      string     `json:"reason"`
	RequestedBy string     `json:"requested_by"`
	Origin      string     `json:"origin"` // empty selects admin
	ExpiresAt   *time.Time `json:"expires_at"`
}

// BlockResult says what a new blocklist entry did.
type BlockResult struct {
	Entry BlocklistEntry `json:"entry"`
	// DisabledTargets are the targets the entry covers. Their assignments and
	// open jobs are gone when the call returns.
	DisabledTargets []string `json:"disabled_targets"`
	// NodesWithRemovedWork are the nodes that measured one of those targets.
	NodesWithRemovedWork []string `json:"nodes_with_removed_work"`
	// PlanVersionsBumped is the number of nodes that got a new plan version.
	// Every node carries the blocklist in its plan, so this is every node
	// that is not retired or revoked.
	PlanVersionsBumped int `json:"plan_versions_bumped"`
}

// OptOutInput describes an operator's request not to be measured.
type OptOutInput struct {
	Note        string `json:"note"`
	RequestedBy string `json:"requested_by"`
	// Block also puts the target's host on the blocklist, so that no other
	// target can point at it.
	Block bool `json:"block"`
}

// Review is one row of target_reviews: who did what to a target, and what
// changed.
type Review struct {
	ID         string          `json:"id"`
	TargetID   string          `json:"target_id"`
	At         time.Time       `json:"at"`
	ReviewerID string          `json:"reviewer_id,omitempty"`
	Action     string          `json:"action"`
	Note       string          `json:"note"`
	Changes    json.RawMessage `json:"changes"`
}

// BlocklistEntry is one row of target_blocklist.
type BlocklistEntry struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind"` // cidr, hostname, domain_suffix, asn
	Value       string     `json:"value"`
	Reason      string     `json:"reason"`
	RequestedBy string     `json:"requested_by"`
	Origin      string     `json:"origin"` // admin, opt_out, abuse_report, system
	CreatedBy   string     `json:"created_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   *time.Time `json:"expires_at"`
}

// Page is one page of a list. NextCursor is empty on the last page.
type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor"`
}

// TargetFilter selects targets. Empty fields do not filter.
type TargetFilter struct {
	// Search matches a substring of name and host, case-insensitive (trigram
	// index).
	Search     string
	Categories []string
	Statuses   []string
	Country    string
	ProviderID string
	EntityID   string
	Tag        string
	Enabled    *bool
	Validation string
	// IncludeMerged also returns targets that were merged into another one.
	IncludeMerged bool
	Limit         int // default 50, maximum 500
	Cursor        string
}

// EntityFilter selects infrastructure entities.
type EntityFilter struct {
	Search     string
	Kinds      []string
	Country    string
	ProviderID string
	Limit      int
	Cursor     string
}

// ProviderFilter selects providers.
type ProviderFilter struct {
	Search string
	Kinds  []string
	Limit  int
	Cursor string
}
