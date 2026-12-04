package notify

import (
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"
)

// Messages are plain and factual: what happened, to what, since when, and
// where to read more. The wording rules of the project apply to every string
// in this file: short sentences, no dash as punctuation, no exclamation mark.
// templates_test.go checks them for every event type in both languages.

// Rendered is one message in the forms the channels need.
type Rendered struct {
	Subject string
	Text    string
	HTML    string
}

var catalog = map[string]map[string]string{
	"en": {
		"incident.created":          "New incident %s: %s",
		"incident.updated":          "Incident %s updated: %s",
		"incident.resolved":         "Incident %s resolved: %s",
		"incident.false":            "Incident %s closed as false positive: %s",
		"node.offline":              "Node %s is offline",
		"node.online":               "Node %s is online again",
		"node.quarantined":          "Node %s was quarantined",
		"platform.problem":          "Platform problem: %s",
		"platform.problem.resolved": "Platform problem resolved: %s",
		"routing.anomaly":           "Routing anomaly: %s",
		"agent.release":             "Agent release %s is available",
		"report.created":            "New report, %s: %s",
		"report.untargeted":         "New report, %s",

		"category": "Category", "severity": "Severity", "status": "Status", "impact": "Impact", "started": "Started",
		"resolved": "Resolved", "countries": "Countries", "networks": "Networks", "providers": "Providers",
		"coverage": "Coverage", "coverage.value": "%d of %d observing nodes affected, in %d networks",
		"since": "Since", "country": "Country", "city": "City", "network": "Network", "ownership": "Ownership",
		"reason": "Reason", "public_id": "Public ID", "channel": "Channel", "scope": "Scope", "time": "Time",
		"change.status": "Status changed from %s to %s.", "change.severity": "Severity changed from %s to %s.",
		"now.status": "Status is now %s.", "now.severity": "Severity is now %s.",
		"details": "Details",
		"kind":    "Kind", "target": "Target", "received": "Received",
		"report.private": "Contact and message of the reporter are only shown in the operations center.",
		"report.link":    "Open reports",

		"digest.hourly": "Hourly digest until %s", "digest.daily": "Daily digest until %s",
		"digest.subject.hourly": "Hourly digest: %d notifications", "digest.subject.daily": "Daily digest: %d notifications",
		"summary":       "%d further notifications in the last hour",
		"summary.intro": "More than %d notifications were due for this channel within one hour. The further ones are listed here.",
		"omitted":       "and %d more.",

		"test":       "Test message",
		"test.body":  "This is a test message for this channel. No action is needed.",
		"footer":     "Sent by %s because of the rule \"%s\".",
		"footer.any": "Sent by %s.",
		"manage":     "Change notifications",

		"verify":        "Confirm this address",
		"verify.intro":  "This address was added as a notification channel at %s.",
		"verify.code":   "The confirmation code is %s. It is valid for 24 hours.",
		"verify.link":   "Confirm",
		"verify.ignore": "If you did not add it, ignore this message. Nothing is sent to an unconfirmed address.",
	},
	"de": {
		"incident.created":          "Neue Störung %s: %s",
		"incident.updated":          "Störung %s aktualisiert: %s",
		"incident.resolved":         "Störung %s behoben: %s",
		"incident.false":            "Störung %s als Fehlalarm geschlossen: %s",
		"node.offline":              "Node %s ist offline",
		"node.online":               "Node %s ist wieder online",
		"node.quarantined":          "Node %s wurde unter Quarantäne gestellt",
		"platform.problem":          "Plattformproblem: %s",
		"platform.problem.resolved": "Plattformproblem behoben: %s",
		"routing.anomaly":           "Routing-Anomalie: %s",
		"agent.release":             "Agent-Version %s ist verfügbar",
		"report.created":            "Neue Meldung, %s: %s",
		"report.untargeted":         "Neue Meldung, %s",

		"category": "Kategorie", "severity": "Schweregrad", "status": "Status", "impact": "Auswirkung", "started": "Beginn",
		"resolved": "Behoben", "countries": "Länder", "networks": "Netze", "providers": "Anbieter",
		"coverage": "Abdeckung", "coverage.value": "%d von %d beobachtenden Nodes betroffen, in %d Netzen",
		"since": "Seit", "country": "Land", "city": "Stadt", "network": "Netz", "ownership": "Zugehörigkeit",
		"reason": "Grund", "public_id": "Öffentliche ID", "channel": "Kanal", "scope": "Bereich", "time": "Zeit",
		"change.status": "Status geändert von %s auf %s.", "change.severity": "Schweregrad geändert von %s auf %s.",
		"now.status": "Status ist jetzt %s.", "now.severity": "Schweregrad ist jetzt %s.",
		"details": "Details",
		"kind":    "Art", "target": "Ziel", "received": "Eingegangen",
		"report.private": "Kontakt und Nachricht der meldenden Person stehen nur im Operations Center.",
		"report.link":    "Meldungen öffnen",

		"digest.hourly": "Stündliche Zusammenfassung bis %s", "digest.daily": "Tägliche Zusammenfassung bis %s",
		"digest.subject.hourly": "Stündliche Zusammenfassung: %d Meldungen", "digest.subject.daily": "Tägliche Zusammenfassung: %d Meldungen",
		"summary":       "%d weitere Meldungen in der letzten Stunde",
		"summary.intro": "Für diesen Kanal waren innerhalb einer Stunde mehr als %d Meldungen fällig. Die weiteren stehen hier.",
		"omitted":       "und %d weitere.",

		"test":       "Testnachricht",
		"test.body":  "Das ist eine Testnachricht für diesen Kanal. Es ist nichts zu tun.",
		"footer":     "Gesendet von %s wegen der Regel „%s“.",
		"footer.any": "Gesendet von %s.",
		"manage":     "Benachrichtigungen ändern",

		"verify":        "Adresse bestätigen",
		"verify.intro":  "Diese Adresse wurde bei %s als Benachrichtigungskanal eingetragen.",
		"verify.code":   "Der Bestätigungscode lautet %s. Er gilt 24 Stunden.",
		"verify.link":   "Bestätigen",
		"verify.ignore": "Wer die Adresse nicht eingetragen hat, kann diese Nachricht ignorieren. An eine unbestätigte Adresse wird nichts gesendet.",
	},
}

// Labels for stored values. A value without label is shown as it is stored,
// with underscores as spaces.
var valueLabels = map[string]map[string]string{
	"en": {
		"false_positive": "false positive", "degraded": "degraded service",
		"global_internet_outage": "global Internet outage", "regional_internet_outage": "regional Internet outage",
		"isp_outage": "ISP outage", "cloud_region_outage": "cloud region outage", "datacenter_connectivity": "data center connectivity",
		"dns_resolver_outage": "DNS resolver outage", "authoritative_dns_issue": "authoritative DNS issue", "cdn_degradation": "CDN degradation",
		"routing_anomaly": "routing anomaly", "ipv6_connectivity": "IPv6 connectivity", "ipv4_connectivity": "IPv4 connectivity",
		"tls_infrastructure": "TLS infrastructure", "potential_bgp_hijack": "potential BGP hijack",
		"bgp_origin_change": "BGP origin change", "bgp_mass_withdrawal": "BGP mass withdrawal",
		"bgp_leak_suspected": "suspected BGP route leak", "rpki_invalid": "RPKI invalid route",
		"opt_out": "opt-out", "data_removal": "data removal",
	},
	"de": {
		"informational": "Information", "minor": "gering", "moderate": "mittel", "major": "hoch", "critical": "kritisch",
		"suspected": "vermutet", "investigating": "in Untersuchung", "confirmed": "bestätigt", "monitoring": "in Beobachtung",
		"resolved": "behoben", "false_positive": "Fehlalarm", "degraded": "beeinträchtigt", "outage": "Ausfall", "unknown": "unbekannt",
		"global_internet_outage": "globaler Internetausfall", "regional_internet_outage": "regionaler Internetausfall",
		"isp_outage": "Ausfall eines Internetanbieters", "cloud_region_outage": "Ausfall einer Cloud-Region",
		"datacenter_connectivity": "Anbindung eines Rechenzentrums", "dns_resolver_outage": "Ausfall eines DNS-Resolvers",
		"authoritative_dns_issue": "Problem mit autoritativem DNS", "cdn_degradation": "CDN beeinträchtigt",
		"routing_anomaly": "Routing-Anomalie", "ipv6_connectivity": "IPv6-Erreichbarkeit", "ipv4_connectivity": "IPv4-Erreichbarkeit",
		"tls_infrastructure": "TLS-Infrastruktur", "service_outage": "Dienstausfall", "elevated_latency": "erhöhte Latenz",
		"packet_loss": "Paketverlust", "potential_bgp_hijack": "möglicher BGP-Hijack", "measurement_infrastructure": "Messinfrastruktur",
		"platform": "Plattform", "community": "Community", "enterprise": "Enterprise",
		"bgp_origin_change": "BGP-Origin-Wechsel", "bgp_mass_withdrawal": "BGP-Massenrücknahme",
		"bgp_leak_suspected": "vermutetes BGP-Route-Leak", "rpki_invalid": "RPKI-ungültige Route",
		"opt_out": "Opt-out", "abuse": "Missbrauch", "data_removal": "Datenlöschung", "other": "Sonstiges",
	},
}

type translator struct{ lang string }

func tr(lang string) translator {
	if lang != "de" {
		lang = "en"
	}
	return translator{lang}
}

func (t translator) s(key string, args ...any) string {
	f, ok := catalog[t.lang][key]
	if !ok {
		f = catalog["en"][key]
	}
	if len(args) == 0 {
		return f
	}
	return fmt.Sprintf(f, args...)
}

func (t translator) value(v string) string {
	if l, ok := valueLabels[t.lang][v]; ok {
		return l
	}
	return strings.ReplaceAll(v, "_", " ")
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") + " UTC" }

// oneLine keeps data from other tables from breaking the layout of a message.
func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}

// doc is a message before it is laid out as text or HTML.
type doc struct {
	Headline string
	Fields   [][2]string
	Paras    []string
	List     []listItem
	LinkText string
	LinkURL  string
	Footer   []string
	FootLink [2]string
}

type listItem struct {
	Text string
	URL  string
}

func joinASNs(asns []int64, max int) string {
	parts := make([]string, 0, len(asns))
	for i, a := range asns {
		if i == max {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, "AS"+strconv.FormatInt(a, 10))
	}
	return strings.Join(parts, ", ")
}

func joinMax(list []string, max int) string {
	if len(list) > max {
		list = append(append([]string{}, list[:max]...), "…")
	}
	return strings.Join(list, ", ")
}

// headline is the one line that names an event. Digests list it per item.
func headline(t translator, v EventView) string {
	switch {
	case v.Incident != nil:
		key := v.Type
		if v.Type == EventIncidentResolved && v.Incident.Status == "false_positive" {
			key = "incident.false"
		}
		return t.s(key, v.Incident.PublicID, oneLine(v.Incident.Title, 160))
	case v.Node != nil:
		return t.s(v.Type, oneLine(v.Node.Label, 80))
	case v.Problem != nil:
		title := oneLine(v.Problem.Title, 160)
		if v.Type == EventRoutingAnomaly {
			title = t.value(v.Problem.Category)
			if v.Problem.Detail != "" {
				title += ", " + oneLine(v.Problem.Detail, 120)
			}
		}
		return t.s(v.Type, title)
	case v.Release != nil:
		return t.s(v.Type, oneLine(v.Release.Version, 40))
	case v.Report != nil:
		if target := oneLine(v.Report.Target, 120); target != "" {
			return t.s(v.Type, t.value(v.Report.Kind), target)
		}
		return t.s("report.untargeted", t.value(v.Report.Kind))
	}
	return v.Type
}

func eventDoc(t translator, v EventView) doc {
	d := doc{Headline: headline(t, v)}
	add := func(key, value string) {
		if strings.TrimSpace(value) != "" {
			d.Fields = append(d.Fields, [2]string{t.s(key), value})
		}
	}
	switch {
	case v.Incident != nil:
		in := v.Incident
		for _, c := range v.Changes {
			if c.From == "" {
				d.Paras = append(d.Paras, t.s("now."+c.Field, t.value(c.To)))
			} else {
				d.Paras = append(d.Paras, t.s("change."+c.Field, t.value(c.From), t.value(c.To)))
			}
		}
		add("category", t.value(in.Category))
		add("severity", t.value(in.Severity))
		add("status", t.value(in.Status))
		add("impact", t.value(in.Impact))
		add("started", stamp(in.StartedAt))
		if in.ResolvedAt != nil {
			add("resolved", stamp(*in.ResolvedAt))
		}
		add("countries", joinMax(in.AffectedCountries, 20))
		add("networks", joinASNs(in.AffectedASNs, 12))
		add("providers", joinMax(in.AffectedProviders, 12))
		if in.NodesObserving > 0 {
			add("coverage", t.s("coverage.value", in.NodesAffected, in.NodesObserving, in.ASNsAffected))
		}
		if s := strings.TrimSpace(in.Summary); s != "" {
			d.Paras = append(d.Paras, oneLine(s, 600))
		}
	case v.Node != nil:
		n := v.Node
		add("since", stamp(v.At))
		if n.Label != n.PublicID {
			add("public_id", n.PublicID)
		}
		add("country", n.Country)
		add("city", n.City)
		if n.ASN > 0 {
			add("network", strings.TrimSpace("AS"+strconv.FormatInt(n.ASN, 10)+" "+n.ASName))
		}
		if n.Owned != "" {
			add("ownership", t.value(n.Owned))
		}
		add("reason", oneLine(n.Reason, 300))
	case v.Problem != nil:
		p := v.Problem
		add("time", stamp(v.At))
		add("severity", t.value(p.Severity))
		if v.Type == EventPlatformProblem || v.Type == EventPlatformResolved {
			if s := strings.TrimSpace(p.Detail); s != "" {
				d.Paras = append(d.Paras, oneLine(s, 600))
			}
		}
		add("countries", joinMax(p.Countries, 20))
		add("networks", joinASNs(p.ASNs, 12))
		add("providers", joinMax(p.Providers, 12))
	case v.Release != nil:
		add("channel", v.Release.Channel)
	case v.Report != nil:
		add("kind", t.value(v.Report.Kind))
		add("target", oneLine(v.Report.Target, 300))
		add("received", stamp(v.At))
		d.Paras = append(d.Paras, t.s("report.private"))
	}
	if v.URL != "" {
		d.LinkText, d.LinkURL = t.s("details"), v.URL
		if v.Report != nil {
			d.LinkText = t.s("report.link")
		}
	}
	return d
}

func messageDoc(o Options, m Message) doc {
	t := tr(m.Lang)
	var d doc
	switch m.Kind {
	case kindEvent:
		if m.Event != nil {
			d = eventDoc(t, *m.Event)
		}
	case kindDigest, kindSummary:
		n := len(m.Items) + m.Omitted
		if m.Kind == kindSummary {
			d.Headline = t.s("summary", n)
			d.Paras = append(d.Paras, t.s("summary.intro", o.MaxImmediatePerHour))
		} else if m.Until != nil {
			d.Headline = t.s("digest."+m.Period, stamp(*m.Until))
		}
		for _, it := range m.Items {
			d.List = append(d.List, listItem{Text: it.At.UTC().Format("2006-01-02 15:04") + " UTC: " + headline(t, it), URL: it.URL})
		}
		if m.Omitted > 0 {
			d.Paras = append(d.Paras, t.s("omitted", m.Omitted))
		}
	case kindTest:
		d.Headline = t.s("test")
		d.Paras = append(d.Paras, t.s("test.body"))
	}
	if m.Rule != "" {
		d.Footer = append(d.Footer, t.s("footer", o.BrandName, oneLine(m.Rule, 80)))
	} else {
		d.Footer = append(d.Footer, t.s("footer.any", o.BrandName))
	}
	if o.ManageURL != "" {
		d.FootLink = [2]string{t.s("manage"), o.ManageURL}
	}
	return d
}

// render lays a stored message out. It is deterministic, so a retry sends the
// same text as the first attempt.
func render(o Options, m Message) Rendered {
	d := messageDoc(o, m)
	subject := d.Headline
	if m.Kind == kindDigest {
		subject = tr(m.Lang).s("digest.subject."+m.Period, len(m.Items)+m.Omitted)
	}
	return layout(o, subject, d)
}

func renderVerification(o Options, lang, code, link string) Rendered {
	t := tr(lang)
	d := doc{Headline: t.s("verify"), Paras: []string{t.s("verify.intro", o.BrandName), t.s("verify.code", code), t.s("verify.ignore")},
		Footer: []string{t.s("footer.any", o.BrandName)}}
	if link != "" {
		d.LinkText, d.LinkURL = t.s("verify.link"), link
	}
	return layout(o, d.Headline, d)
}

func layout(o Options, subject string, d doc) Rendered {
	var b strings.Builder
	b.WriteString(d.Headline + "\n")
	if len(d.Fields) > 0 {
		b.WriteString("\n")
		for _, f := range d.Fields {
			b.WriteString(f[0] + ": " + f[1] + "\n")
		}
	}
	for _, p := range d.Paras {
		b.WriteString("\n" + p + "\n")
	}
	if len(d.List) > 0 {
		b.WriteString("\n")
		for _, it := range d.List {
			b.WriteString("* " + it.Text + "\n")
			if it.URL != "" {
				b.WriteString("  " + it.URL + "\n")
			}
		}
	}
	if d.LinkURL != "" {
		b.WriteString("\n" + d.LinkText + ": " + d.LinkURL + "\n")
	}
	b.WriteString("\n" + strings.Join(d.Footer, "\n") + "\n")
	if d.FootLink[1] != "" {
		b.WriteString(d.FootLink[0] + ": " + d.FootLink[1] + "\n")
	}

	esc := html.EscapeString
	var h strings.Builder
	h.WriteString("<!doctype html><html><body>")
	h.WriteString("<p><strong>" + esc(d.Headline) + "</strong></p>")
	if len(d.Fields) > 0 {
		h.WriteString("<table>")
		for _, f := range d.Fields {
			h.WriteString("<tr><td>" + esc(f[0]) + "</td><td>" + esc(f[1]) + "</td></tr>")
		}
		h.WriteString("</table>")
	}
	for _, p := range d.Paras {
		h.WriteString("<p>" + esc(p) + "</p>")
	}
	if len(d.List) > 0 {
		h.WriteString("<ul>")
		for _, it := range d.List {
			if it.URL != "" {
				h.WriteString(`<li><a href="` + esc(it.URL) + `">` + esc(it.Text) + "</a></li>")
			} else {
				h.WriteString("<li>" + esc(it.Text) + "</li>")
			}
		}
		h.WriteString("</ul>")
	}
	if d.LinkURL != "" {
		h.WriteString(`<p><a href="` + esc(d.LinkURL) + `">` + esc(d.LinkText) + "</a></p>")
	}
	h.WriteString("<p><small>" + esc(strings.Join(d.Footer, " ")))
	if d.FootLink[1] != "" {
		h.WriteString(` <a href="` + esc(d.FootLink[1]) + `">` + esc(d.FootLink[0]) + "</a>")
	}
	h.WriteString("</small></p></body></html>")

	return Rendered{Subject: oneLine("["+o.BrandName+"] "+subject, 200), Text: b.String(), HTML: h.String()}
}
