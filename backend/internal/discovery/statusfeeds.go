package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Generic RSS and Atom status feeds (KindRSS, KindAtom).
//
// Status feeds come in two shapes. Many publish one item per update of an
// incident ("Investigating: CDN errors", "Update: CDN errors", "Resolved: CDN
// errors"); others one item per incident whose text lists its updates, newest
// first (the history feed of Statuspage). genericFeed groups the items of one
// thread into one incident and keeps the items as its updates:
//
//   - a guid with an update suffix ("<incident>#<update>", "<incident>_<unix
//     time>") names its thread;
//   - else a link that points at one incident: not the root of the site, and
//     not shared by items of three or more different titles (then it is an
//     index page);
//   - else the components (categories) of the item and its title stem: the
//     title without status words in front ("Resolved:", "[Update]") or at
//     the end ("(Resolved)"), in lower case, punctuation folded.
//
// The items of a thread are taken in time order. An item resolves the
// incident when its title starts or ends with a resolving word (resolved,
// completed, closed, fixed, recovered, postmortem), or its text starts with
// one after an optional date, or says that the incident has been resolved. A
// later item of the same thread opens a new incident. The status of an open
// incident is the status word of its newest item (investigating, identified,
// monitoring, update, ...), else "open".
//
// The text of an item is only read for its status word and never stored: it
// belongs to the page owner. The updates keep guid, title, link, time and
// status.

// statusFeedUpdate is one feed item of an incident, as stored in raw.updates.
type statusFeedUpdate struct {
	ID     string     `json:"id,omitempty"`
	Title  string     `json:"title"`
	URL    string     `json:"url,omitempty"`
	At     *time.Time `json:"at,omitempty"`
	Status string     `json:"status"`
}

// feedMaxUpdates bounds the updates kept per incident, the newest win.
const feedMaxUpdates = 50

const feedWords = `resolved|completed|closed|fixed|recovered|postmortem|post-mortem|investigating|identified|monitoring|verifying|` +
	`updated|update|scheduled|in progress|informational message|service is operating normally`

var (
	feedPrefix = regexp.MustCompile(`(?i)^\s*(?:\[\s*(` + feedWords + `)\s*\]|\(\s*(` + feedWords + `)\s*\)|(` + feedWords + `)\s*[:|\x{2013}\x{2014}-])\s*`)
	feedSuffix = regexp.MustCompile(`(?i)\s*(?:\[\s*(` + feedWords + `)\s*\]|\(\s*(` + feedWords + `)\s*\)|[:|\x{2013}\x{2014}-]\s*(` + feedWords + `))\s*$`)
	// The text of an update often starts with a date and time before its
	// status word: "Dec 3, 12:40 UTC Resolved - This incident has been resolved."
	feedTextStatus = regexp.MustCompile(`(?i)^(?:[a-z]{3,9}\.?\s+\d{1,2}\s*,?\s+(?:\d{4}\s*,?\s+)?\d{1,2}:\d{2}(?::\d{2})?\s*(?:[ap]m\s*)?(?:[a-z]{2,5}\s+)?)?` +
		`(` + feedWords + `)\s*[:\x{2013}\x{2014}-]`)
	feedResolvedPhrase = regexp.MustCompile(`(?i)\b(?:this|the)\s+(?:incident|issue|problem|outage|disruption)\s+(?:has\s+been|is\s+now|is|was)\s+(?:resolved|fixed)\b`)
	feedTags           = regexp.MustCompile(`<[^>]*>`)
	feedNonWord        = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	feedGUIDFragment   = regexp.MustCompile(`^([^#]*[/:][^#]*)#.+$`)
	feedGUIDUnix       = regexp.MustCompile(`^(.*\S)_(\d{9,})$`)
)

// feedStatus maps a status word to the stored status. Resolving words map
// to "resolved".
func feedStatus(word string) string {
	w := strings.ToLower(strings.Join(strings.Fields(word), " "))
	switch w {
	case "resolved", "completed", "closed", "fixed", "recovered", "postmortem", "post-mortem", "service is operating normally":
		return "resolved"
	case "updated", "update":
		return "update"
	case "verifying":
		return "monitoring"
	case "in progress":
		return "in_progress"
	case "informational message":
		return ""
	}
	return w
}

func firstGroup(m []string) string {
	for _, g := range m[1:] {
		if g != "" {
			return g
		}
	}
	return ""
}

// feedText is the start of an item text without markup, for its status word.
func feedText(s string) string {
	s = html.UnescapeString(s)
	s = feedTags.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return CleanText(s, 600)
}

func feedCategories(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range in {
		c = CleanText(c, 120)
		if c == "" || seen[strings.ToLower(c)] || len(out) == 10 {
			continue
		}
		seen[strings.ToLower(c)] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// classifyFeedItem gives the title without status words, its stem, the
// status of the item and whether it resolves its incident.
func classifyFeedItem(it feedItem) (title, stem, status string, resolved bool) {
	title = it.Title
	for range 3 {
		m := feedPrefix.FindStringSubmatchIndex(title)
		if m == nil {
			break
		}
		if status == "" {
			status = feedStatus(firstGroup(feedPrefix.FindStringSubmatch(title)))
		}
		title = title[m[1]:]
	}
	if m := feedSuffix.FindStringSubmatch(title); m != nil {
		if s := feedStatus(firstGroup(m)); s != "" && (status == "" || s == "resolved") {
			status = s
		}
		title = title[:len(title)-len(m[0])]
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = it.Title
	}
	if status == "" {
		if m := feedTextStatus.FindStringSubmatch(it.Summary); m != nil {
			status = feedStatus(m[1])
		}
	}
	text := it.Summary
	if len(text) > 300 {
		text = text[:300]
	}
	resolved = status == "resolved" || resolvedTitle.MatchString(it.Title) || (status == "" && feedResolvedPhrase.MatchString(text))
	if resolved {
		status = "resolved"
	}
	stem = strings.TrimSpace(feedNonWord.ReplaceAllString(strings.ToLower(title), " "))
	if stem == "" {
		stem = strings.ToLower(it.Title)
	}
	return title, stem, status, resolved
}

func guidThread(guid string) string {
	if m := feedGUIDFragment.FindStringSubmatch(guid); m != nil {
		return m[1]
	}
	if m := feedGUIDUnix.FindStringSubmatch(guid); m != nil {
		return m[1]
	}
	return ""
}

func normalLink(raw string) string {
	return strings.TrimSuffix(strings.TrimSpace(raw), "/")
}

// incidentLink reports whether a link can name one incident.
func incidentLink(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return strings.Trim(u.Path, "/") != "" || u.Fragment != ""
}

// feedThreadID is the external id of an incident: its thread and the time of
// its first item.
func feedThreadID(thread string, at *time.Time) string {
	key := thread
	if len(key) > 150 {
		sum := sha256.Sum256([]byte(thread))
		key = "sha256:" + hex.EncodeToString(sum[:8])
	}
	if at == nil {
		return key + "@-"
	}
	return key + "@" + strconv.FormatInt(at.Unix(), 10)
}

type feedEntry struct {
	it       feedItem
	title    string
	stem     string
	status   string
	resolved bool
	thread   string
	order    int
}

func genericFeed(items []feedItem, p formatInput) []statusIncident {
	var entries []feedEntry
	seen := map[string]bool{}
	for i, it := range items {
		if strings.TrimSpace(it.Title) == "" || !recent(it, p) {
			continue
		}
		if id := feedID(it); id != "" {
			if seen[id] {
				continue
			}
			seen[id] = true
		}
		title, stem, status, resolved := classifyFeedItem(it)
		// Feeds list the newest item first: without times, the feed order
		// reversed is the time order.
		entries = append(entries, feedEntry{it: it, title: title, stem: stem, status: status, resolved: resolved, order: len(items) - i})
	}

	stemsOfLink := map[string]map[string]bool{}
	for _, e := range entries {
		if l := normalLink(e.it.Link); l != "" {
			if stemsOfLink[l] == nil {
				stemsOfLink[l] = map[string]bool{}
			}
			stemsOfLink[l][e.stem] = true
		}
	}
	for i := range entries {
		e := &entries[i]
		link := normalLink(e.it.Link)
		switch {
		case guidThread(e.it.ID) != "":
			e.thread = "guid:" + guidThread(e.it.ID)
		case link != "" && incidentLink(link) && len(stemsOfLink[link]) < 3:
			e.thread = "link:" + link
		default:
			e.thread = "title:" + strings.Join(e.it.Categories, ",") + "|" + e.stem
		}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.it.At != nil && b.it.At != nil && !a.it.At.Equal(*b.it.At) {
			return a.it.At.Before(*b.it.At)
		}
		return a.order < b.order
	})

	open := map[string]*statusIncident{}
	var order []*statusIncident
	for _, e := range entries {
		inc := open[e.thread]
		if inc == nil {
			inc = &statusIncident{ID: feedThreadID(e.thread, e.it.At), Thread: e.thread, Title: e.title, URL: e.it.Link,
				StartedAt: e.it.At, Status: "open"}
			open[e.thread] = inc
			order = append(order, inc)
		}
		inc.UpdatedAt = e.it.At
		if inc.URL == "" {
			inc.URL = e.it.Link
		}
		inc.Components = feedCategories(append(inc.Components, e.it.Categories...))
		status := e.status
		if status == "" {
			status = "open"
		}
		inc.Updates = append(inc.Updates, statusFeedUpdate{ID: feedID(e.it), Title: e.it.Title, URL: e.it.Link, At: e.it.At, Status: status})
		if len(inc.Updates) > feedMaxUpdates {
			inc.Updates = inc.Updates[len(inc.Updates)-feedMaxUpdates:]
		}
		if e.resolved {
			inc.Resolved, inc.ResolvedAt, inc.Status = true, e.it.At, "resolved"
			delete(open, e.thread)
			continue
		}
		inc.Status = status
	}
	out := make([]statusIncident, 0, len(order))
	for _, inc := range order {
		out = append(out, *inc)
	}
	return out
}
