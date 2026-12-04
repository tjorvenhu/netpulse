package discovery

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Status page formats besides Atlassian Statuspage. The format of a provider
// is providers.status_api_kind, set by an administrator or the catalog; it is
// never guessed from the response. A response that does not have the shape of
// its format fails the provider.
//
// Every format follows one flow (syncFormat):
//   - one request for the document that lists the ongoing incidents;
//   - an open incident is inserted or updated;
//   - a resolved incident that is listed only updates a row that is still
//     open, so no history is imported;
//   - an open row that is no longer listed is resolved at the time of
//     observation, marked as inferred. Generic RSS and Atom feeds first
//     note raw.missing_since and resolve only after feed_vanish_minutes
//     (statusfeeds.go).
//
// Like the Statuspage connector, the text of updates is not stored: it belongs
// to the page owner. Title, status, impact, times and the link are, plus the
// format and the requested URL in raw.
//
// Times without an offset (Cachet) are read in the zone named by "#tz=<IANA
// zone>" on the configured URL. Without it they are not used: the start is
// then the first observation and the end the time the end was seen.

// Values of providers.status_api_kind.
const (
	KindStatuspage  = "statuspage_io"
	KindIncidentIO  = "incident_io"
	KindInstatus    = "instatus"
	KindBetterStack = "betterstack"
	KindStatusIO    = "status_io"
	KindGoogleCloud = "google_cloud"
	KindAWSHealth   = "aws_health_rss"
	KindAzureRSS    = "azure_rss"
	KindRSS         = "rss"
	KindAtom        = "atom"
	KindCachet      = "cachet"    // Cachet 2.x, API v1
	KindCachetV3    = "cachet_v3" // Cachet 3.x
	// KindCustom marks a page without a machine-readable format. It is skipped.
	KindCustom = "custom"
)

// StatusAPIKinds are the values of providers.status_api_kind, "" included.
var StatusAPIKinds = []string{"", KindStatuspage, KindIncidentIO, KindInstatus, KindBetterStack, KindStatusIO,
	KindGoogleCloud, KindAWSHealth, KindAzureRSS, KindRSS, KindAtom, KindCachet, KindCachetV3, KindCustom}

// statusIncident is one incident in the common form.
type statusIncident struct {
	ID         string
	Title      string
	Status     string
	Impact     string
	URL        string
	StartedAt  *time.Time
	ResolvedAt *time.Time
	UpdatedAt  *time.Time
	Resolved   bool
	Components []string
	// Thread and Updates are set by the generic feeds: the key the items of
	// one incident share, and those items (statusFeedUpdate) in raw.
	Thread  string
	Updates []statusFeedUpdate
}

type statusFormat struct {
	// requestURL turns the configured URL into the document to fetch.
	requestURL func(configured string) (string, error)
	accept     string
	parse      func(body []byte, p formatInput) ([]statusIncident, error)
}

type formatInput struct {
	base   string // scheme://host[/path] of the configured URL
	now    time.Time
	maxAge time.Duration // feeds: items older than this are ignored
	// loc is the zone of times published without an offset, from "#tz=<IANA
	// zone>" on the configured URL. Nil: such times are not used.
	loc *time.Location
}

var statusFormats = map[string]statusFormat{
	KindIncidentIO:  {requestURL: suffixURL("/api/v1/summary", "/api/v1/summary", "/api/v2"), accept: "application/json", parse: parseIncidentIO},
	KindInstatus:    {requestURL: suffixURL("/summary.json", "/summary.json", "/v2"), accept: "application/json", parse: parseInstatus},
	KindBetterStack: {requestURL: suffixURL("/index.json", "/index.json"), accept: "application/json", parse: parseBetterStack},
	KindStatusIO:    {requestURL: statusIOURL, accept: "application/json", parse: parseStatusIO},
	KindGoogleCloud: {requestURL: suffixURL("/incidents.json", "/incidents.json"), accept: "application/json", parse: parseGoogleCloud},
	KindAWSHealth:   {requestURL: asIsURL, accept: "application/rss+xml, application/xml, text/xml", parse: parseAWSHealth},
	KindAzureRSS:    {requestURL: asIsURL, accept: "application/rss+xml, application/xml, text/xml", parse: parseAzureRSS},
	KindRSS:         {requestURL: asIsURL, accept: "application/rss+xml, application/xml, text/xml", parse: parseGenericRSS},
	KindAtom:        {requestURL: asIsURL, accept: "application/atom+xml, application/xml, text/xml", parse: parseGenericAtom},
	KindCachet:      {requestURL: queryURL(suffixURL("/api/v1/incidents", "/api/v1"), "sort=id&order=desc&per_page=50"), accept: "application/json", parse: parseCachet},
	KindCachetV3:    {requestURL: queryURL(suffixURL("/api/incidents", "/api/"), "sort=-id&per_page=50&include=components"), accept: "application/json", parse: parseCachetV3},
}

func httpURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return nil, fmt.Errorf("discovery: status url %q is not an http(s) url", raw)
	}
	return u, nil
}

// suffixURL returns a function that appends doc to the page base. Path parts
// starting with one of strip are removed first, so the page URL and the
// document URL both work.
func suffixURL(doc string, strip ...string) func(string) (string, error) {
	return func(raw string) (string, error) {
		u, err := httpURL(raw)
		if err != nil {
			return "", err
		}
		p := u.Path
		for _, s := range strip {
			if i := strings.Index(p, s); i >= 0 {
				p = p[:i]
			}
		}
		return u.Scheme + "://" + u.Host + strings.TrimRight(p, "/") + doc, nil
	}
}

// queryURL appends a fixed query to the URL that next returns.
func queryURL(next func(string) (string, error), query string) func(string) (string, error) {
	return func(raw string) (string, error) {
		u, err := next(raw)
		if err != nil {
			return "", err
		}
		return u + "?" + query, nil
	}
}

// formatZone reads the zone of times without an offset from the fragment of
// the configured URL ("#tz=America/Sao_Paulo"). The fragment is never sent.
func formatZone(raw string) (*time.Location, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Fragment == "" {
		return nil, nil
	}
	q, err := url.ParseQuery(u.Fragment)
	if err != nil || q.Get("tz") == "" {
		return nil, nil
	}
	loc, err := time.LoadLocation(q.Get("tz"))
	if err != nil {
		return nil, fmt.Errorf("discovery: status url zone %q: %w", q.Get("tz"), err)
	}
	return loc, nil
}

func asIsURL(raw string) (string, error) {
	u, err := httpURL(raw)
	if err != nil {
		return "", err
	}
	u.Fragment = ""
	return u.String(), nil
}

// statusIOURL accepts the public API URL https://api.status.io/1.0/status/<page id>.
func statusIOURL(raw string) (string, error) {
	u, err := httpURL(raw)
	if err != nil {
		return "", err
	}
	if !strings.Contains(u.Path, "/1.0/status/") {
		return "", fmt.Errorf("discovery: status.io needs the API url https://api.status.io/1.0/status/<page id>, got %q", raw)
	}
	return u.Scheme + "://" + u.Host + u.Path, nil
}

func pageBase(raw string) string {
	u, err := httpURL(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

func parseStr(s string) *time.Time { return parseTime(&s) }

func decodeJSON(body []byte, v any) error {
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%w: %v", ErrMalformedSource, err)
	}
	return nil
}

func malformed(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrMalformedSource}, args...)...)
}

// --- incident.io --------------------------------------------------------------

// parseIncidentIO reads the widget API (<page>/api/v1/summary). It lists
// ongoing incidents only; maintenance is ignored.
func parseIncidentIO(body []byte, _ formatInput) ([]statusIncident, error) {
	var doc struct {
		PageURL   *string `json:"page_url"`
		Incidents *[]struct {
			ID                 string `json:"id"`
			Name               string `json:"name"`
			Status             string `json:"status"`
			URL                string `json:"url"`
			LastUpdateAt       string `json:"last_update_at"`
			CurrentWorstImpact string `json:"current_worst_impact"`
			AffectedComponents []struct {
				Name string `json:"name"`
			} `json:"affected_components"`
		} `json:"ongoing_incidents"`
	}
	if err := decodeJSON(body, &doc); err != nil {
		return nil, err
	}
	if doc.Incidents == nil || doc.PageURL == nil {
		return nil, malformed("incident.io summary without ongoing_incidents or page_url")
	}
	var out []statusIncident
	for _, i := range *doc.Incidents {
		inc := statusIncident{ID: i.ID, Title: i.Name, Status: i.Status, Impact: i.CurrentWorstImpact, URL: i.URL,
			UpdatedAt: parseStr(i.LastUpdateAt)}
		for _, c := range i.AffectedComponents {
			inc.Components = append(inc.Components, c.Name)
		}
		out = append(out, inc)
	}
	return out, nil
}

// --- Instatus ----------------------------------------------------------------

// parseInstatus reads <page>/summary.json: activeIncidents and
// recentlyResolvedIncidents. Maintenance is ignored.
func parseInstatus(body []byte, _ formatInput) ([]statusIncident, error) {
	type item struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Started   string `json:"started"`
		Resolved  string `json:"resolved"`
		Status    string `json:"status"`
		Impact    string `json:"impact"`
		URL       string `json:"url"`
		UpdatedAt string `json:"updatedAt"`
	}
	var doc struct {
		Page *struct {
			URL    string `json:"url"`
			Status string `json:"status"`
		} `json:"page"`
		Active       *[]item         `json:"activeIncidents"`
		Resolved     *[]item         `json:"recentlyResolvedIncidents"`
		Maintenances json.RawMessage `json:"activeMaintenances"`
	}
	if err := decodeJSON(body, &doc); err != nil {
		return nil, err
	}
	// The lists are left out when empty. A page without incidents sends only
	// the page with its status (UP), which a Statuspage summary never has.
	if doc.Page == nil || (doc.Active == nil && doc.Resolved == nil && doc.Maintenances == nil && doc.Page.Status == "") {
		return nil, malformed("instatus summary without page or incident lists")
	}
	var active, resolved []item
	if doc.Active != nil {
		active = *doc.Active
	}
	if doc.Resolved != nil {
		resolved = *doc.Resolved
	}
	var out []statusIncident
	for _, i := range active {
		out = append(out, statusIncident{ID: i.ID, Title: i.Name, Status: strings.ToLower(i.Status), Impact: strings.ToLower(i.Impact),
			URL: i.URL, StartedAt: parseStr(i.Started), UpdatedAt: parseStr(i.UpdatedAt)})
	}
	for _, i := range resolved {
		r := parseStr(i.Resolved)
		out = append(out, statusIncident{ID: i.ID, Title: i.Name, Status: "resolved", Impact: strings.ToLower(i.Impact), URL: i.URL,
			StartedAt: parseStr(i.Started), ResolvedAt: r, UpdatedAt: r, Resolved: true})
	}
	return out, nil
}

// --- Better Stack ------------------------------------------------------------

// parseBetterStack reads <page>/index.json (JSON:API). Incidents are the
// included status_report entries that are not maintenance. aggregate_state
// "resolved" closes a report; the end is ends_at or the newest update.
func parseBetterStack(body []byte, p formatInput) ([]statusIncident, error) {
	type ref struct {
		ID   string `json:"id"`
		Type string `json:"type"`
	}
	var doc struct {
		Data *struct {
			Type string `json:"type"`
		} `json:"data"`
		Included []struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Attributes struct {
				Title          string  `json:"title"`
				ReportType     string  `json:"report_type"`
				StartsAt       string  `json:"starts_at"`
				EndsAt         *string `json:"ends_at"`
				AggregateState string  `json:"aggregate_state"`
				PublishedAt    string  `json:"published_at"`
			} `json:"attributes"`
			Relationships struct {
				StatusUpdates struct {
					Data []ref `json:"data"`
				} `json:"status_updates"`
			} `json:"relationships"`
		} `json:"included"`
	}
	if err := decodeJSON(body, &doc); err != nil {
		return nil, err
	}
	if doc.Data == nil || doc.Data.Type != "status_page" {
		return nil, malformed("better stack index without a status_page")
	}
	published := map[string]time.Time{}
	for _, i := range doc.Included {
		if i.Type == "status_update" {
			if t := parseStr(i.Attributes.PublishedAt); t != nil {
				published[i.ID] = *t
			}
		}
	}
	var out []statusIncident
	for _, i := range doc.Included {
		a := i.Attributes
		if i.Type != "status_report" || a.ReportType == "maintenance" {
			continue
		}
		inc := statusIncident{ID: i.ID, Title: a.Title, Status: a.AggregateState, StartedAt: parseStr(a.StartsAt),
			URL: p.base + "/incident/" + url.PathEscape(i.ID)}
		var last time.Time
		for _, u := range i.Relationships.StatusUpdates.Data {
			if t, ok := published[u.ID]; ok && t.After(last) {
				last = t
			}
		}
		inc.UpdatedAt = timePtr(last)
		if a.AggregateState != "resolved" {
			inc.Impact = a.AggregateState
		} else {
			inc.Resolved = true
			inc.ResolvedAt = parseTime(a.EndsAt)
			if inc.ResolvedAt == nil {
				inc.ResolvedAt = timePtr(last)
			}
		}
		out = append(out, inc)
	}
	return out, nil
}

// --- status.io ---------------------------------------------------------------

var statusIOStates = map[int]string{100: "investigating", 200: "identified", 300: "monitoring", 400: "resolved"}
var statusIOImpact = map[int]string{100: "operational", 200: "maintenance", 300: "degraded_performance", 400: "partial_service_disruption",
	500: "service_disruption", 600: "security_event"}

// parseStatusIO reads the public status API (api.status.io/1.0/status/<id>).
// result.incidents lists active incidents; the newest message gives state and
// status. Maintenance is ignored.
func parseStatusIO(body []byte, _ formatInput) ([]statusIncident, error) {
	var doc struct {
		Result *struct {
			Incidents *[]struct {
				ID           string `json:"_id"`
				Name         string `json:"name"`
				DatetimeOpen string `json:"datetime_open"`
				Messages     []struct {
					State    int    `json:"state"`
					Status   int    `json:"status"`
					Datetime string `json:"datetime"`
				} `json:"messages"`
				Components []struct {
					Name string `json:"name"`
				} `json:"components_affected"`
			} `json:"incidents"`
		} `json:"result"`
	}
	if err := decodeJSON(body, &doc); err != nil {
		return nil, err
	}
	if doc.Result == nil || doc.Result.Incidents == nil {
		return nil, malformed("status.io response without result.incidents")
	}
	var out []statusIncident
	for _, i := range *doc.Result.Incidents {
		inc := statusIncident{ID: i.ID, Title: i.Name, StartedAt: parseStr(i.DatetimeOpen), Status: "investigating"}
		var newest time.Time
		for _, m := range i.Messages {
			t := parseStr(m.Datetime)
			if t == nil || t.Before(newest) {
				continue
			}
			newest = *t
			inc.Status, inc.Impact = statusIOStates[m.State], statusIOImpact[m.Status]
			if inc.Status == "" {
				inc.Status = strconv.Itoa(m.State)
			}
		}
		inc.UpdatedAt = timePtr(newest)
		if inc.Status == "resolved" {
			inc.Resolved, inc.ResolvedAt = true, timePtr(newest)
		}
		for _, c := range i.Components {
			inc.Components = append(inc.Components, c.Name)
		}
		out = append(out, inc)
	}
	return out, nil
}

// --- Google Cloud -------------------------------------------------------------

// parseGoogleCloud reads status.cloud.google.com/incidents.json, the full
// incident history. An incident without "end" is ongoing.
func parseGoogleCloud(body []byte, p formatInput) ([]statusIncident, error) {
	var doc []struct {
		ID               string `json:"id"`
		Begin            string `json:"begin"`
		End              string `json:"end"`
		Modified         string `json:"modified"`
		ExternalDesc     string `json:"external_desc"`
		Severity         string `json:"severity"`
		StatusImpact     string `json:"status_impact"`
		URI              string `json:"uri"`
		ServiceName      string `json:"service_name"`
		MostRecentUpdate *struct {
			Status string `json:"status"`
		} `json:"most_recent_update"`
		AffectedProducts []struct {
			Title string `json:"title"`
		} `json:"affected_products"`
	}
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		return nil, malformed("google cloud incidents.json is not an array")
	}
	if err := decodeJSON(body, &doc); err != nil {
		return nil, err
	}
	var out []statusIncident
	for _, i := range doc {
		inc := statusIncident{ID: i.ID, Title: i.ExternalDesc, Impact: strings.ToLower(i.Severity), StartedAt: parseStr(i.Begin),
			UpdatedAt: parseStr(i.Modified)}
		if i.URI != "" && !strings.Contains(i.URI, "://") {
			inc.URL = p.base + "/" + strings.TrimLeft(i.URI, "/")
		}
		inc.Status = strings.ToLower(i.StatusImpact)
		if i.MostRecentUpdate != nil && i.MostRecentUpdate.Status != "" {
			inc.Status = strings.ToLower(i.MostRecentUpdate.Status)
		}
		if end := parseStr(i.End); end != nil {
			inc.Resolved, inc.ResolvedAt, inc.Status = true, end, "resolved"
		}
		for _, c := range i.AffectedProducts {
			if len(inc.Components) < 20 {
				inc.Components = append(inc.Components, c.Title)
			}
		}
		out = append(out, inc)
	}
	return out, nil
}

// --- Cachet ------------------------------------------------------------------

// cachetInt is a Cachet status number. Cachet 2 on MySQL may send it as a
// string; null stays unset.
type cachetInt struct {
	V   int
	Set bool
}

func (c *cachetInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "null" || s == "" {
		*c = cachetInt{}
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("cachet status %s: %w", b, err)
	}
	*c = cachetInt{V: n, Set: true}
	return nil
}

// Incident states of Cachet, the same numbers in 2.x and 3.x. 0 is
// "scheduled" (maintenance) in 2.x and "reported" in 3.x.
var cachetStates = map[int]string{1: "investigating", 2: "identified", 3: "watching", 4: "fixed"}

const cachetFixed = 4

// cachetTime reads a Cachet time. Cachet publishes "2026-11-26 04:08:42" in
// the time zone of the installation without saying which one, so such a
// time is used only when the zone is configured (formatInput.loc).
func cachetTime(s string, loc *time.Location) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return timePtr(t)
	}
	if loc == nil {
		return nil
	}
	if t, err := time.ParseInLocation(time.DateTime, s, loc); err == nil {
		return timePtr(t)
	}
	return nil
}

// cachetIncident maps the common fields of both API versions.
func cachetIncident(id, name string, state cachetInt, started, updated *time.Time, link string) statusIncident {
	inc := statusIncident{ID: id, Title: name, URL: link, StartedAt: started, UpdatedAt: updated, Status: "reported"}
	if state.Set {
		inc.Status = cachetStates[state.V]
		if inc.Status == "" {
			inc.Status = strconv.Itoa(state.V)
		}
	}
	if state.Set && state.V == cachetFixed {
		inc.Resolved, inc.ResolvedAt = true, updated
	}
	return inc
}

// parseCachet reads the incident list of Cachet 2.x
// (<page>/api/v1/incidents?sort=id&order=desc, the newest 50). The state is
// latest_status (the newest update), else status. State 0 is scheduled
// maintenance and is ignored. Components are only ids there and are left out.
func parseCachet(body []byte, p formatInput) ([]statusIncident, error) {
	var doc struct {
		Meta *json.RawMessage `json:"meta"`
		Data *[]struct {
			ID           json.Number     `json:"id"`
			Name         string          `json:"name"`
			Status       cachetInt       `json:"status"`
			LatestStatus cachetInt       `json:"latest_status"`
			OccurredAt   string          `json:"occurred_at"`
			CreatedAt    string          `json:"created_at"`
			UpdatedAt    string          `json:"updated_at"`
			Permalink    string          `json:"permalink"`
			Attributes   json.RawMessage `json:"attributes"`
			Updates      []struct {
				CreatedAt string `json:"created_at"`
			} `json:"updates"`
		} `json:"data"`
	}
	if err := decodeJSON(body, &doc); err != nil {
		return nil, err
	}
	if doc.Data == nil || doc.Meta == nil {
		return nil, malformed("cachet response without data and meta")
	}
	var out []statusIncident
	for _, i := range *doc.Data {
		if i.Attributes != nil {
			return nil, malformed("a Cachet 3 response, the kind is %s", KindCachetV3)
		}
		state := i.Status
		if i.LatestStatus.Set {
			state = i.LatestStatus
		}
		if !state.Set || state.V == 0 {
			continue
		}
		started := cachetTime(i.OccurredAt, p.loc)
		if started == nil {
			started = cachetTime(i.CreatedAt, p.loc)
		}
		updated := cachetTime(i.UpdatedAt, p.loc)
		for _, u := range i.Updates {
			if t := cachetTime(u.CreatedAt, p.loc); t != nil && (updated == nil || t.After(*updated)) {
				updated = t
			}
		}
		link := i.Permalink
		if link == "" && i.ID != "" {
			link = p.base + "/incidents/" + url.PathEscape(i.ID.String())
		}
		out = append(out, cachetIncident(i.ID.String(), i.Name, state, started, updated, link))
	}
	return out, nil
}

// parseCachetV3 reads the incident list of Cachet 3.x (JSON:API,
// <page>/api/incidents?sort=-id&include=components, the newest 50). The
// state is attributes.status.value, null counts as reported. The link is
// <page>/incidents/<guid>, assuming Cachet runs at the root of the host.
func parseCachetV3(body []byte, p formatInput) ([]statusIncident, error) {
	type ref struct {
		ID   string `json:"id"`
		Type string `json:"type"`
	}
	type stamp struct {
		String string `json:"string"`
	}
	var doc struct {
		Data *[]struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Attributes *struct {
				GUID   string `json:"guid"`
				Name   string `json:"name"`
				Status *struct {
					Value cachetInt `json:"value"`
				} `json:"status"`
				Occurred stamp `json:"occurred"`
				Created  stamp `json:"created"`
				Updated  stamp `json:"updated"`
			} `json:"attributes"`
			Relationships struct {
				Components struct {
					Data []ref `json:"data"`
				} `json:"components"`
			} `json:"relationships"`
		} `json:"data"`
		Included []struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Attributes struct {
				Name string `json:"name"`
			} `json:"attributes"`
		} `json:"included"`
	}
	if err := decodeJSON(body, &doc); err != nil {
		return nil, err
	}
	if doc.Data == nil {
		return nil, malformed("cachet 3 response without data")
	}
	components := map[string]string{}
	for _, c := range doc.Included {
		if c.Type == "components" {
			components[c.ID] = c.Attributes.Name
		}
	}
	var out []statusIncident
	for _, i := range *doc.Data {
		a := i.Attributes
		if i.Type != "incidents" || a == nil {
			return nil, malformed("cachet 3 data entry of type %q without attributes", i.Type)
		}
		var state cachetInt
		if a.Status != nil {
			state = a.Status.Value
		}
		started := cachetTime(a.Occurred.String, p.loc)
		if started == nil {
			started = cachetTime(a.Created.String, p.loc)
		}
		link := ""
		if a.GUID != "" {
			link = p.base + "/incidents/" + url.PathEscape(a.GUID)
		}
		inc := cachetIncident(i.ID, a.Name, state, started, cachetTime(a.Updated.String, p.loc), link)
		for _, r := range i.Relationships.Components.Data {
			if n := components[r.ID]; n != "" && len(inc.Components) < 20 {
				inc.Components = append(inc.Components, n)
			}
		}
		out = append(out, inc)
	}
	return out, nil
}

// --- RSS and Atom --------------------------------------------------------------

type feedItem struct {
	ID    string
	Title string
	Link  string
	At    *time.Time
	// Summary is the start of the item text without markup. It is only read
	// for the status word of the update, never stored: the text belongs to
	// the page owner.
	Summary    string
	Categories []string
}

type rssDoc struct {
	XMLName xml.Name `xml:"rss"`
	Channel *struct {
		Items []struct {
			Title       string   `xml:"title"`
			Link        string   `xml:"link"`
			GUID        string   `xml:"guid"`
			PubDate     string   `xml:"pubDate"`
			Description string   `xml:"description"`
			Categories  []string `xml:"category"`
		} `xml:"item"`
	} `xml:"channel"`
}

type atomDoc struct {
	XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
	Entries []struct {
		ID      string `xml:"id"`
		Title   string `xml:"title"`
		Updated string `xml:"updated"`
		Summary string `xml:"summary"`
		Content string `xml:"content"`
		Terms   []struct {
			Term string `xml:"term,attr"`
		} `xml:"category"`
		Links []struct {
			Href string `xml:"href,attr"`
			Rel  string `xml:"rel,attr"`
		} `xml:"link"`
	} `xml:"entry"`
}

func xmlDecoder(body []byte) *xml.Decoder {
	d := xml.NewDecoder(bytes.NewReader(body))
	d.Strict = true
	// Feeds are UTF-8 or ASCII in practice; other charsets are passed
	// through unchanged rather than refused.
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return d
}

func parseRSSItems(body []byte) ([]feedItem, error) {
	var doc rssDoc
	if err := xmlDecoder(body).Decode(&doc); err != nil {
		return nil, malformed("not an RSS document: %v", err)
	}
	if doc.Channel == nil {
		return nil, malformed("RSS document without channel")
	}
	var out []feedItem
	for _, i := range doc.Channel.Items {
		out = append(out, feedItem{ID: strings.TrimSpace(i.GUID), Title: CleanText(i.Title, 500), Link: strings.TrimSpace(i.Link),
			At: parseFeedTime(i.PubDate), Summary: feedText(i.Description), Categories: feedCategories(i.Categories)})
	}
	return out, nil
}

func parseAtomItems(body []byte) ([]feedItem, error) {
	var doc atomDoc
	if err := xmlDecoder(body).Decode(&doc); err != nil {
		return nil, malformed("not an Atom document: %v", err)
	}
	var out []feedItem
	for _, e := range doc.Entries {
		text := e.Summary
		if strings.TrimSpace(text) == "" {
			text = e.Content
		}
		var terms []string
		for _, c := range e.Terms {
			terms = append(terms, c.Term)
		}
		it := feedItem{ID: strings.TrimSpace(e.ID), Title: CleanText(e.Title, 500), At: parseFeedTime(e.Updated),
			Summary: feedText(text), Categories: feedCategories(terms)}
		for _, l := range e.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				it.Link = strings.TrimSpace(l.Href)
				break
			}
		}
		out = append(out, it)
	}
	return out, nil
}

// Zone abbreviations used by the feeds we read. time.Parse knows an
// abbreviation only for the local zone, so they are mapped by hand.
var feedZones = map[string]string{"GMT": "+0000", "UTC": "+0000", "UT": "+0000", "Z": "+0000", "PST": "-0800", "PDT": "-0700",
	"EST": "-0500", "EDT": "-0400", "CST": "-0600", "CDT": "-0500", "MST": "-0700", "MDT": "-0600"}

func parseFeedTime(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return timePtr(t)
	}
	if i := strings.LastIndexByte(s, ' '); i > 0 {
		if off, ok := feedZones[strings.ToUpper(s[i+1:])]; ok {
			s = s[:i+1] + off
		}
	}
	for _, layout := range []string{time.RFC1123Z, "Mon, 2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04:05 -0700", "Mon, 02 Jan 2006 15:04 -0700"} {
		if t, err := time.Parse(layout, s); err == nil {
			return timePtr(t)
		}
	}
	return nil
}

// resolvedTitle reports whether a feed title announces the end of an incident.
var resolvedTitle = regexp.MustCompile(`(?i)^\s*(\[?(resolved|completed|closed)\]?\b|informational message:\s*\[resolved\]|service is operating normally)`)

func recent(it feedItem, p formatInput) bool {
	return it.At == nil || p.maxAge <= 0 || !it.At.Before(p.now.Add(-p.maxAge))
}

func feedID(it feedItem) string {
	if it.ID != "" {
		return it.ID
	}
	if it.Link != "" {
		return it.Link
	}
	return ""
}

func parseGenericRSS(body []byte, p formatInput) ([]statusIncident, error) {
	items, err := parseRSSItems(body)
	if err != nil {
		return nil, err
	}
	return genericFeed(items, p), nil
}

func parseGenericAtom(body []byte, p formatInput) ([]statusIncident, error) {
	items, err := parseAtomItems(body)
	if err != nil {
		return nil, err
	}
	return genericFeed(items, p), nil
}

// parseAzureRSS reads the Azure status feed, which lists active issues only
// and is empty when there are none. Each item is open while it is listed.
func parseAzureRSS(body []byte, p formatInput) ([]statusIncident, error) {
	items, err := parseRSSItems(body)
	if err != nil {
		return nil, err
	}
	var out []statusIncident
	for _, it := range items {
		id := feedID(it)
		if id == "" {
			id = it.Title
		}
		if id == "" {
			continue
		}
		inc := statusIncident{ID: id, Title: it.Title, URL: it.Link, StartedAt: it.At, UpdatedAt: it.At, Status: "active"}
		if resolvedTitle.MatchString(it.Title) {
			inc.Resolved, inc.ResolvedAt, inc.Status = true, it.At, "resolved"
		}
		out = append(out, inc)
	}
	return out, nil
}

var awsGUID = regexp.MustCompile(`#([A-Za-z0-9._-]+?)_(\d+)$`)
var awsPrefix = regexp.MustCompile(`(?i)^\s*(service disruption|service impact|service degradation|informational message|performance issues|increased error rates)\s*:\s*`)

// parseAWSHealth reads an RSS feed of the AWS Health Dashboard. Every item is
// one update; its guid is "<page>#<event>_<unix time>". Updates of one event
// key form an incident until an update announces the resolution; a later
// update of the same key opens a new incident. Items older than max_age are
// ignored.
func parseAWSHealth(body []byte, p formatInput) ([]statusIncident, error) {
	items, err := parseRSSItems(body)
	if err != nil {
		return nil, err
	}
	type update struct {
		key string
		ts  int64
		it  feedItem
	}
	var ups []update
	for _, it := range items {
		m := awsGUID.FindStringSubmatch(it.ID)
		if m == nil || !recent(it, p) {
			continue
		}
		ts, _ := strconv.ParseInt(m[2], 10, 64)
		ups = append(ups, update{key: m[1], ts: ts, it: it})
	}
	sort.SliceStable(ups, func(i, j int) bool { return ups[i].ts < ups[j].ts })
	open := map[string]*statusIncident{}
	var order []*statusIncident
	for _, u := range ups {
		inc := open[u.key]
		if inc == nil {
			inc = &statusIncident{ID: u.key + "_" + strconv.FormatInt(u.ts, 10), StartedAt: u.it.At, URL: u.it.Link}
			open[u.key] = inc
			order = append(order, inc)
		}
		inc.UpdatedAt = u.it.At
		if resolvedTitle.MatchString(u.it.Title) {
			inc.Resolved, inc.ResolvedAt, inc.Status = true, u.it.At, "resolved"
			if inc.Title == "" {
				inc.Title = u.it.Title
			}
			delete(open, u.key)
			continue
		}
		if m := awsPrefix.FindStringSubmatch(u.it.Title); m != nil {
			inc.Impact = strings.ReplaceAll(strings.ToLower(m[1]), " ", "_")
			inc.Title = strings.TrimSpace(u.it.Title[len(m[0]):])
		} else {
			inc.Title = u.it.Title
		}
		inc.Status = "open"
	}
	out := make([]statusIncident, 0, len(order))
	for _, inc := range order {
		out = append(out, *inc)
	}
	return out, nil
}

// --- Common flow --------------------------------------------------------------

func (s *Store) upsertIncident(ctx context.Context, providerID uuid.UUID, kind, source string, inc statusIncident, now time.Time) (created, updated bool, err error) {
	id, err := uuid.NewV7()
	if err != nil {
		return false, false, err
	}
	upd := inc.UpdatedAt
	if upd == nil {
		upd = &now
	}
	components := []string{}
	for _, c := range inc.Components {
		if len(components) < 20 {
			components = append(components, CleanText(c, 120))
		}
	}
	raw := map[string]any{"format": kind, "source_url": source, "components": components}
	if inc.Thread != "" {
		raw["thread"] = inc.Thread
	}
	if len(inc.Updates) > 0 {
		raw["updates"] = inc.Updates
	}
	started := inc.StartedAt
	if started == nil {
		// The format does not publish a start: the first observation stands in.
		raw["started_inferred"] = true
	}
	rawJSON, _ := json.Marshal(raw)
	status := inc.Status
	if inc.Resolved {
		status = "resolved"
	}
	var inserted bool
	err = s.pool.QueryRow(ctx, `INSERT INTO external_status_events AS e
		(id, provider_id, external_id, title, status, impact, url, started_at, resolved_at, updated_at, raw)
		VALUES ($1,$2,$3,$4,$5,$6,$7,coalesce($8::timestamptz, $12::timestamptz),$9,$10,$11::jsonb)
		ON CONFLICT (provider_id, external_id) DO UPDATE SET title=EXCLUDED.title, status=EXCLUDED.status, impact=EXCLUDED.impact,
			url=EXCLUDED.url, started_at=coalesce($8::timestamptz, e.started_at), resolved_at=EXCLUDED.resolved_at, updated_at=EXCLUDED.updated_at,
			raw=EXCLUDED.raw || (e.raw - 'format' - 'source_url' - 'components' - 'started_inferred' - 'thread' - 'updates' - 'missing_since')
		WHERE (e.title, e.status, e.impact, e.url, e.started_at, e.resolved_at, e.raw->'updates', e.raw->'missing_since')
		   IS DISTINCT FROM (EXCLUDED.title, EXCLUDED.status, EXCLUDED.impact, EXCLUDED.url, coalesce($8::timestamptz, e.started_at), EXCLUDED.resolved_at,
		      EXCLUDED.raw->'updates', EXCLUDED.raw->'missing_since')
		RETURNING (xmax = 0)`,
		id, providerID, CleanText(inc.ID, 200), CleanText(inc.Title, 300), CleanText(status, 40), CleanText(inc.Impact, 40),
		NormalizeWebsite(inc.URL), started, inc.ResolvedAt, *upd, string(rawJSON), now).Scan(&inserted)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, false, nil
		}
		return false, false, fmt.Errorf("discovery: upsert status event: %w", err)
	}
	return inserted, !inserted, nil
}

// feedVanishKinds are the formats whose open incidents stay open for a grace
// time after they vanished from the feed: a generic feed may drop an item for
// a while (a short window, an edited item). The other formats list what is
// open, so a missing incident has ended.
var feedVanishKinds = map[string]bool{KindRSS: true, KindAtom: true}

// syncFormat polls one provider whose page has a format other than
// Statuspage.
func (StatusPages) syncFormat(ctx context.Context, sc *SyncContext, stats *SyncStats, p statusProvider, f statusFormat, maxAge, vanish time.Duration) (bool, error) {
	reqURL, err := f.requestURL(p.url)
	if err != nil {
		return false, err
	}
	loc, err := formatZone(p.url)
	if err != nil {
		return false, err
	}
	resp, err := sc.HTTP.Get(ctx, Request{URL: reqURL, MaxBytes: 16 << 20, Header: acceptHeader(f.accept)})
	if err != nil {
		return false, err
	}
	grace := feedVanishKinds[p.kind]
	if resp.Unchanged {
		resp.Body.Close()
		if !grace {
			return true, nil
		}
		// The feed is the one read last time: what was missing then is
		// missing still, and its grace may have run out since.
		known, err := sc.Store.openFeedEvents(ctx, p.id)
		if err != nil {
			return true, err
		}
		now := sc.Now().UTC()
		for _, k := range known {
			if k.missingSince != nil && !now.Before(k.missingSince.Add(vanish)) {
				if err := sc.Store.resolveInferred(ctx, p.id, k.id, now); err != nil {
					return true, err
				}
				stats.Updated++
			}
		}
		return true, nil
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return false, fmt.Errorf("discovery: read %s: %w", redact(reqURL), err)
	}
	now := sc.Now().UTC()
	incidents, err := f.parse(body, formatInput{base: pageBase(reqURL), now: now, maxAge: maxAge, loc: loc})
	if err != nil {
		return false, fmt.Errorf("%s: %w", redact(reqURL), err)
	}
	known, err := sc.Store.openFeedEvents(ctx, p.id)
	if err != nil {
		return false, err
	}
	open := map[string]openFeedEvent{}
	for _, k := range known {
		open[k.id] = k
	}
	if grace {
		threadRows(incidents, known)
	}
	listed := map[string]bool{}
	for _, inc := range incidents {
		inc.ID = CleanText(inc.ID, 200)
		if inc.ID == "" || strings.TrimSpace(inc.Title) == "" {
			stats.Warn("%s: incident without id or title skipped", p.slug)
			continue
		}
		if listed[inc.ID] {
			continue
		}
		listed[inc.ID] = true
		// A resolved incident is only written when it closes an open row.
		if _, ok := open[inc.ID]; inc.Resolved && !ok {
			continue
		}
		if inc.Resolved && inc.ResolvedAt == nil {
			inc.ResolvedAt = &now
		}
		created, updated, err := sc.Store.upsertIncident(ctx, p.id, p.kind, redact(reqURL), inc, now)
		if err != nil {
			return false, err
		}
		stats.add(UpsertResult{Created: created, Updated: updated})
	}
	for _, k := range known {
		if listed[k.id] {
			continue
		}
		if grace && (k.missingSince == nil || now.Before(k.missingSince.Add(vanish))) {
			if k.missingSince == nil {
				if err := sc.Store.markMissing(ctx, p.id, k.id, now); err != nil {
					return false, err
				}
			}
			continue
		}
		if err := sc.Store.resolveInferred(ctx, p.id, k.id, now); err != nil {
			return false, err
		}
		stats.Updated++
	}
	return false, resp.Commit()
}

// threadRows keeps an open incident of a feed on its row when the feed no
// longer lists its first item: the id of the incident is its thread and the
// time of its first item, so the id changes when that item drops out of the
// feed. The first incident of the thread in the feed takes over the open row
// of that thread, with the start of the row. A row written before feeds were
// grouped has no thread and the guid or link of one item as id: the incident
// with that item takes it over.
func threadRows(incidents []statusIncident, known []openFeedEvent) {
	claimed := map[string]bool{}
	for _, inc := range incidents {
		claimed[inc.ID] = true
	}
	byThread := map[string]openFeedEvent{}
	byItem := map[string]openFeedEvent{}
	for _, k := range known {
		switch {
		case claimed[k.id]:
		case k.thread == "":
			byItem[k.id] = k
		default:
			if _, dup := byThread[k.thread]; !dup {
				byThread[k.thread] = k
			}
		}
	}
	take := func(inc *statusIncident, k openFeedEvent) {
		inc.ID = k.id
		inc.StartedAt = k.startedAt
	}
	for i := range incidents {
		inc := &incidents[i]
		if k, ok := byThread[inc.Thread]; ok && inc.Thread != "" {
			delete(byThread, inc.Thread)
			take(inc, k)
			continue
		}
		for _, u := range inc.Updates {
			for _, key := range []string{u.ID, u.URL} {
				if k, ok := byItem[key]; ok && key != "" {
					delete(byItem, key)
					take(inc, k)
					goto next
				}
			}
		}
	next:
	}
}

func acceptHeader(v string) map[string][]string {
	return map[string][]string{"Accept": {v}}
}
