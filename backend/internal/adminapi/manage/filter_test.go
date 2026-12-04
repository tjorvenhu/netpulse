package manage

import (
	"encoding/json"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/notify"
)

// The admin API checks the form of event names, the notifier owns the list.
// Every event type the notifier knows must pass that check, or a platform
// rule for it could not be written.
func TestParseFilterEvents(t *testing.T) {
	cases := []struct {
		name   string
		events []string
		ok     bool
	}{
		{"report.created", []string{"report.created"}, true},
		{"report with incidents", []string{"report.created", "incident.created", "platform.problem"}, true},
		{"no dot", []string{"reportcreated"}, false},
		{"three parts", []string{"platform.problem.resolved"}, true},
		{"four parts", []string{"a.b.c.d"}, false},
		{"upper case", []string{"Report.Created"}, false},
		{"empty", []string{""}, false},
	}
	for _, typ := range notify.EventTypes() {
		cases = append(cases, struct {
			name   string
			events []string
			ok     bool
		}{"notifier type " + typ, []string{typ}, true})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"events": c.events})
			if err != nil {
				t.Fatal(err)
			}
			f, err := parseFilter(raw)
			if (err == nil) != c.ok {
				t.Fatalf("parseFilter(%s) error = %v, want ok %v", raw, err, c.ok)
			}
			if c.ok && len(f.Events) != len(c.events) {
				t.Errorf("events = %v", f.Events)
			}
		})
	}
}
