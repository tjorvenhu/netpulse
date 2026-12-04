package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Event types.
const (
	EventIncidentCreated  = "incident.created"
	EventIncidentUpdated  = "incident.updated" // status or severity changed
	EventIncidentResolved = "incident.resolved"
	EventNodeOffline      = "node.offline"
	EventNodeOnline       = "node.online"
	EventNodeQuarantined  = "node.quarantined"
	EventPlatformProblem  = "platform.problem"
	// EventPlatformResolved is the end of a platform problem that was
	// announced: a component works again, the platform_health anomaly closed.
	EventPlatformResolved = "platform.problem.resolved"
	EventRoutingAnomaly   = "routing.anomaly"
	EventAgentRelease     = "agent.release"
	EventReportCreated    = "report.created" // opt-out, abuse or data removal report
)

// EventTypes lists every event type the engine knows.
func EventTypes() []string {
	return []string{EventIncidentCreated, EventIncidentUpdated, EventIncidentResolved, EventNodeOffline, EventNodeOnline,
		EventNodeQuarantined, EventPlatformProblem, EventPlatformResolved, EventRoutingAnomaly, EventAgentRelease, EventReportCreated}
}

func knownEvent(t string) bool {
	for _, k := range EventTypes() {
		if k == t {
			return true
		}
	}
	return false
}

// polled reports whether the poller produces this type from the database.
// platform.problem and platform.problem.resolved have no table: they only
// arrive through Publish or an EventSource.
func polled(t string) bool {
	return knownEvent(t) && t != EventPlatformProblem && t != EventPlatformResolved
}

// EventSource is the optional fast path, for example a subscription on the
// message bus. Subjects are the event types of this package; an adapter maps
// them to its own subject names. For event types that have a table
// (everything but the platform events) the engine uses a received event only
// as a signal to poll at once, so the adapter may send them with nothing but
// Type set. A platform.problem or platform.problem.resolved event must be
// complete.
type EventSource interface {
	Subscribe(ctx context.Context, subjects ...string) (<-chan Event, error)
}

// Event is one thing that happened. Exactly one of Incident, Node, Problem,
// Release and Report is set, matching Type.
type Event struct {
	// ID identifies the occurrence and is the dedup key of its deliveries:
	// the same ID is delivered at most once per channel. Publish derives one
	// if it is empty.
	ID   string
	Type string
	At   time.Time

	Incident *Incident
	Changes  []Change // incident.updated
	Node     *Node
	Problem  *Problem // platform.problem, platform.problem.resolved, routing.anomaly
	Release  *Release // agent.release
	Report   *Report  // report.created
}

// Change is one changed field of an incident.
type Change struct {
	Field string `json:"field"` // "status" or "severity"
	From  string `json:"from"`
	To    string `json:"to"`
}

// Incident is the state of an incident when the event was read.
type Incident struct {
	ID             uuid.UUID
	PublicID       string
	Title          string
	Summary        string
	Category       string
	Status         string
	Severity       string
	Impact         string
	Visibility     string // "public" or "internal"
	StartedAt      time.Time
	UpdatedAt      time.Time
	ResolvedAt     *time.Time
	Countries      []string
	ASNs           []int64
	Providers      []string
	NodesAffected  int
	NodesObserving int
	ASNsAffected   int
}

// Node is a node at the time of a status change. Name, Reason, City, ASN and
// the owner never leave the platform audience: see view.
type Node struct {
	ID          uuid.UUID
	Name        string // internal name, e.g. DE-FRA-DC-001
	DisplayName string // chosen by the owner
	PublicID    string
	From, To    string // node status before and after
	Reason      string
	Country     string
	City        string
	ASN         int64
	ASName      string
	Ownership   string // platform, community, enterprise
	OwnerUserID *uuid.UUID
}

// Problem is a platform problem, its end, or a routing anomaly. It is only
// ever shown to platform channels.
//
// Title and Detail are English. A Code the message catalog knows
// (templates.go, "problem.<code>") makes messages use its template in the
// language of the channel, filled from Params; Title and Detail stay the
// text of the webhook and the fallback.
type Problem struct {
	Title     string
	Detail    string
	Code      string
	Params    map[string]string
	Severity  string // informational, minor, moderate, major, critical
	Category  string
	Countries []string
	ASNs      []int64
	Providers []string
}

// Release is a published agent release.
type Release struct {
	Version string `json:"version"`
	Channel string `json:"channel"`
}

// Report is a new row of abuse_reports. It carries what an operator needs
// to recognize the report and nothing about the reporter: contact and
// message are personal data of somebody without an account and stay in the
// operations center.
type Report struct {
	ID     uuid.UUID
	Kind   string // opt_out, abuse, data_removal, other
	Target string // abuse_reports.subject: the host, prefix or node concerned
}

// subject is what the event is about. Together with the type it is the
// cooldown key: one rule sends at most one message per type and subject
// within its cooldown.
func (e Event) subject() string {
	switch {
	case e.Incident != nil:
		return "incident:" + e.Incident.ID.String()
	case e.Node != nil:
		return "node:" + e.Node.ID.String()
	case e.Release != nil:
		return "release:" + e.Release.Version
	case e.Problem != nil:
		return "problem:" + strings.ToLower(e.Problem.Title)
	case e.Report != nil:
		return "report:" + e.Report.ID.String()
	}
	return ""
}

// cooldownKey is stored in the payload of every delivery, also of those for
// users. It is a hash, so the internal id of a node does not get there.
func (e Event) cooldownKey() string {
	h := sha256.Sum256([]byte(e.Type + "|" + e.subject()))
	return hex.EncodeToString(h[:12])
}

// severity on the incident scale, or "" for events that have none.
func (e Event) severity() string {
	switch {
	case e.Incident != nil:
		return e.Incident.Severity
	case e.Problem != nil:
		return e.Problem.Severity
	}
	return ""
}

func (e Event) validate() error {
	if !knownEvent(e.Type) {
		return fmt.Errorf("notify: unknown event type %q", e.Type)
	}
	var ok bool
	switch e.Type {
	case EventIncidentCreated, EventIncidentUpdated, EventIncidentResolved:
		ok = e.Incident != nil && e.Node == nil && e.Problem == nil && e.Release == nil && e.Report == nil
	case EventNodeOffline, EventNodeOnline, EventNodeQuarantined:
		ok = e.Node != nil && e.Incident == nil && e.Problem == nil && e.Release == nil && e.Report == nil
	case EventPlatformProblem, EventPlatformResolved, EventRoutingAnomaly:
		ok = e.Problem != nil && strings.TrimSpace(e.Problem.Title) != "" && e.Incident == nil && e.Node == nil && e.Release == nil && e.Report == nil
	case EventAgentRelease:
		ok = e.Release != nil && e.Release.Version != "" && e.Incident == nil && e.Node == nil && e.Problem == nil && e.Report == nil
	case EventReportCreated:
		ok = e.Report != nil && e.Report.Kind != "" && e.Incident == nil && e.Node == nil && e.Problem == nil && e.Release == nil
	}
	if !ok {
		return fmt.Errorf("notify: event %s does not carry the data of its type", e.Type)
	}
	return nil
}

// deriveID gives an event without ID a stable one: the same problem reported
// again within the same minute is the same occurrence.
func (e Event) deriveID() string {
	h := sha256.Sum256([]byte(e.cooldownKey() + "|" + e.At.UTC().Truncate(time.Minute).Format(time.RFC3339)))
	return e.Type + ":" + hex.EncodeToString(h[:8])
}

var severityRank = map[string]int{"informational": 1, "minor": 2, "moderate": 3, "major": 4, "critical": 5}

// ---------------------------------------------------------------------------
// Views: what leaves the engine
// ---------------------------------------------------------------------------

// Audience of a delivery.
const (
	AudiencePlatform = "platform" // channel without owner: sees everything
	AudienceOwner    = "owner"    // channel of a user: own nodes and public data only
)

// EventView is an event as one audience may see it. It is stored in
// notification_deliveries.payload and is the "event" object of the generic
// webhook, so nothing in it may be internal for the owner audience.
type EventView struct {
	ID       string        `json:"id"`
	Type     string        `json:"type"`
	At       time.Time     `json:"at"`
	Incident *IncidentView `json:"incident,omitempty"`
	Changes  []Change      `json:"changes,omitempty"`
	Node     *NodeView     `json:"node,omitempty"`
	Problem  *ProblemView  `json:"problem,omitempty"`
	Release  *Release      `json:"release,omitempty"`
	Report   *ReportView   `json:"report,omitempty"`
	URL      string        `json:"url,omitempty"`
}

// IncidentView carries the fields of the public incident summary.
type IncidentView struct {
	PublicID          string     `json:"public_id"`
	Title             string     `json:"title"`
	Summary           string     `json:"summary,omitempty"`
	Category          string     `json:"category"`
	Status            string     `json:"status"`
	Severity          string     `json:"severity"`
	Impact            string     `json:"impact"`
	StartedAt         time.Time  `json:"started_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	ResolvedAt        *time.Time `json:"resolved_at"`
	AffectedCountries []string   `json:"affected_countries"`
	AffectedASNs      []int64    `json:"affected_asns"`
	AffectedProviders []string   `json:"affected_providers"`
	NodesAffected     int        `json:"nodes_affected"`
	NodesObserving    int        `json:"nodes_observing"`
	ASNsAffected      int        `json:"asns_affected"`
}

// NodeView names a node. For the owner audience Label is the display name
// the owner chose or, without one, the public id; the fields marked platform
// stay empty.
type NodeView struct {
	Label    string `json:"label"`
	PublicID string `json:"public_id"`
	From     string `json:"from,omitempty"`
	To       string `json:"to"`
	Country  string `json:"country,omitempty"`
	Name     string `json:"name,omitempty"`      // platform
	Reason   string `json:"reason,omitempty"`    // platform
	City     string `json:"city,omitempty"`      // platform
	ASN      int64  `json:"asn,omitempty"`       // platform
	ASName   string `json:"as_name,omitempty"`   // platform
	Owned    string `json:"ownership,omitempty"` // platform
}

// ProblemView is a platform problem or routing anomaly.
type ProblemView struct {
	Title     string            `json:"title"`
	Detail    string            `json:"detail,omitempty"`
	Code      string            `json:"code,omitempty"`
	Params    map[string]string `json:"params,omitempty"`
	Severity  string            `json:"severity,omitempty"`
	Category  string            `json:"category,omitempty"`
	Countries []string          `json:"countries,omitempty"`
	ASNs      []int64           `json:"asns,omitempty"`
	Providers []string          `json:"providers,omitempty"`
}

// ReportView is a new abuse report as platform channels see it. It has no
// field for the contact or the message of the reporter.
type ReportView struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// view builds what the given audience may see. It is the only place that
// decides which node fields leave the platform, and that reports stay with
// platform channels.
func (e *Engine) view(ev Event, audience string) EventView {
	v := EventView{ID: ev.ID, Type: ev.Type, At: ev.At.UTC(), Changes: ev.Changes, Release: ev.Release}
	if in := ev.Incident; in != nil {
		v.Incident = &IncidentView{PublicID: in.PublicID, Title: in.Title, Summary: in.Summary, Category: in.Category, Status: in.Status,
			Severity: in.Severity, Impact: in.Impact, StartedAt: in.StartedAt.UTC(), UpdatedAt: in.UpdatedAt.UTC(), ResolvedAt: in.ResolvedAt,
			AffectedCountries: nonNil(in.Countries), AffectedASNs: nonNil(in.ASNs), AffectedProviders: nonNil(in.Providers),
			NodesAffected: in.NodesAffected, NodesObserving: in.NodesObserving, ASNsAffected: in.ASNsAffected}
		// Only public incidents have a public page.
		if e.o.IncidentURL != "" && in.Visibility == "public" {
			v.URL = fmt.Sprintf(e.o.IncidentURL, in.PublicID)
		}
	}
	if n := ev.Node; n != nil {
		nv := &NodeView{PublicID: n.PublicID, From: n.From, To: n.To, Country: n.Country}
		if audience == AudiencePlatform {
			nv.Label, nv.Name, nv.Reason, nv.City, nv.ASN, nv.ASName, nv.Owned = n.Name, n.Name, n.Reason, n.City, n.ASN, n.ASName, n.Ownership
		} else {
			nv.Label = strings.TrimSpace(n.DisplayName)
			if nv.Label == "" {
				nv.Label = n.PublicID
			}
		}
		v.Node = nv
	}
	if p := ev.Problem; p != nil && audience == AudiencePlatform {
		v.Problem = &ProblemView{Title: p.Title, Detail: p.Detail, Code: p.Code, Params: p.Params, Severity: p.Severity, Category: p.Category,
			Countries: p.Countries, ASNs: p.ASNs, Providers: p.Providers}
	}
	if r := ev.Report; r != nil && audience == AudiencePlatform {
		v.Report = &ReportView{ID: r.ID.String(), Kind: r.Kind, Target: r.Target}
		// The operations center lists reports on one page; it has no page per report.
		if e.o.AdminURL != "" {
			v.URL = e.o.AdminURL + "/reports"
		}
	}
	return v
}
