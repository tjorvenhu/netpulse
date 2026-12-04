package notify

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// FeedOptions describe the public incident feed.
type FeedOptions struct {
	Title string // default "Incidents"
	// SiteURL is the public site, FeedURL the address of the feed itself.
	SiteURL string
	FeedURL string
	// IncidentURL is the public incident page with one %s for the public id.
	// Default: SiteURL + "/incidents/%s".
	IncidentURL string
	Limit       int // default 50, at most 200
	// Now is used as the feed date when there is no incident yet.
	Now time.Time
}

type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Title   string      `xml:"title"`
	ID      string      `xml:"id"`
	Updated string      `xml:"updated"`
	Links   []atomLink  `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Type string `xml:"type,attr,omitempty"`
	Href string `xml:"href,attr"`
}

type atomEntry struct {
	Title     string       `xml:"title"`
	ID        string       `xml:"id"`
	Updated   string       `xml:"updated"`
	Published string       `xml:"published"`
	Links     []atomLink   `xml:"link"`
	Category  atomCategory `xml:"category"`
	Summary   atomText     `xml:"summary"`
}

type atomCategory struct {
	Term string `xml:"term,attr"`
}

type atomText struct {
	Type string `xml:"type,attr"`
	Body string `xml:",chardata"`
}

// RenderIncidentFeed returns the public incidents as an Atom 1.0 document,
// newest change first. It reads public incidents only, leaves out false
// positives and uses only fields of the public incident summary: no node, no
// address and no owner can appear in it.
func RenderIncidentFeed(ctx context.Context, pool *pgxpool.Pool, o FeedOptions) ([]byte, error) {
	if o.Title == "" {
		o.Title = "Incidents"
	}
	o.SiteURL = strings.TrimRight(o.SiteURL, "/")
	if o.IncidentURL == "" && o.SiteURL != "" {
		o.IncidentURL = o.SiteURL + "/incidents/%s"
	}
	if o.IncidentURL != "" && strings.Count(o.IncidentURL, "%s") != 1 {
		return nil, fmt.Errorf("notify: FeedOptions.IncidentURL needs exactly one %%s")
	}
	if o.Limit <= 0 {
		o.Limit = 50
	}
	if o.Limit > 200 {
		o.Limit = 200
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	rows, err := pool.Query(ctx, `SELECT id, public_id, title, summary, category, status, severity, started_at, updated_at, resolved_at,
			affected_countries, affected_providers
		FROM incidents WHERE visibility = 'public' AND status <> 'false_positive'
		ORDER BY updated_at DESC, id LIMIT $1`, o.Limit)
	if err != nil {
		return nil, fmt.Errorf("notify: feed: %w", err)
	}
	defer rows.Close()
	feed := atomFeed{Title: o.Title, ID: o.FeedURL, Updated: o.Now.UTC().Format(time.RFC3339)}
	if feed.ID == "" {
		feed.ID = o.SiteURL + "/"
	}
	if o.FeedURL != "" {
		feed.Links = append(feed.Links, atomLink{Rel: "self", Type: "application/atom+xml", Href: o.FeedURL})
	}
	if o.SiteURL != "" {
		feed.Links = append(feed.Links, atomLink{Rel: "alternate", Type: "text/html", Href: o.SiteURL + "/"})
	}
	t := tr("en")
	for rows.Next() {
		var id uuid.UUID
		var publicID, title, summary, category, status, severity string
		var started, updated time.Time
		var resolved *time.Time
		var countries, providers []string
		if err := rows.Scan(&id, &publicID, &title, &summary, &category, &status, &severity, &started, &updated, &resolved, &countries, &providers); err != nil {
			return nil, fmt.Errorf("notify: feed: %w", err)
		}
		if len(feed.Entries) == 0 {
			feed.Updated = updated.UTC().Format(time.RFC3339)
		}
		parts := []string{
			t.s("status") + ": " + t.value(status) + ".",
			t.s("severity") + ": " + t.value(severity) + ".",
			t.s("started") + ": " + stamp(started) + ".",
		}
		if resolved != nil {
			parts = append(parts, t.s("resolved")+": "+stamp(*resolved)+".")
		}
		if len(countries) > 0 {
			parts = append(parts, t.s("countries")+": "+joinMax(countries, 20)+".")
		}
		if len(providers) > 0 {
			parts = append(parts, t.s("providers")+": "+joinMax(providers, 12)+".")
		}
		if s := strings.TrimSpace(summary); s != "" {
			parts = append(parts, oneLine(s, 600))
		}
		e := atomEntry{
			Title:     publicID + ": " + oneLine(title, 200),
			ID:        "urn:uuid:" + id.String(),
			Updated:   updated.UTC().Format(time.RFC3339),
			Published: started.UTC().Format(time.RFC3339),
			Category:  atomCategory{Term: category},
			Summary:   atomText{Type: "text", Body: strings.Join(parts, " ")},
		}
		if o.IncidentURL != "" {
			e.Links = []atomLink{{Rel: "alternate", Type: "text/html", Href: fmt.Sprintf(o.IncidentURL, publicID)}}
		}
		feed.Entries = append(feed.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("notify: feed: %w", err)
	}
	var b bytes.Buffer
	b.WriteString(xml.Header)
	enc := xml.NewEncoder(&b)
	enc.Indent("", "  ")
	if err := enc.Encode(feed); err != nil {
		return nil, fmt.Errorf("notify: feed: %w", err)
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}

// IncidentFeed renders the feed with the brand and URLs of the engine.
func (e *Engine) IncidentFeed(ctx context.Context, feedURL string, limit int) ([]byte, error) {
	return RenderIncidentFeed(ctx, e.pool, FeedOptions{Title: e.o.BrandName + " incidents", SiteURL: e.o.SiteURL, FeedURL: feedURL,
		IncidentURL: e.o.IncidentURL, Limit: limit, Now: e.now()})
}
