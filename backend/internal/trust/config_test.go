package trust

import (
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSettings(t *testing.T) {
	docs := SettingDocs()
	doc, err := os.ReadFile("../../../docs/trust.md")
	if err != nil {
		t.Fatalf("read docs/trust.md: %v", err)
	}
	seen := map[string]bool{}
	stored := map[string]json.RawMessage{}
	for _, d := range docs {
		name, ok := strings.CutPrefix(d.Key, "trust.")
		if !ok || name == "" || name != strings.ToLower(name) || strings.ContainsAny(name, " .-") {
			t.Errorf("key %q: want trust.<lower_snake_case>", d.Key)
		}
		if seen[d.Key] {
			t.Errorf("key %q is registered twice", d.Key)
		}
		seen[d.Key] = true
		if strings.TrimSpace(d.Doc) == "" {
			t.Errorf("key %q has no description", d.Key)
		}
		v, err := strconv.ParseFloat(d.Default, 64)
		if err != nil || math.IsNaN(v) || v <= 0 {
			t.Errorf("key %q: default %q is not a positive number", d.Key, d.Default)
		}
		// docs/trust.md lists every setting with its default.
		if !strings.Contains(string(doc), "| `"+d.Key+"` | "+d.Default+" |") {
			t.Errorf("docs/trust.md does not list `%s` with default %s", d.Key, d.Default)
		}
		stored[name] = json.RawMessage(d.Default)
	}

	var c Config
	if errs := c.set().Apply(stored); len(errs) != 0 {
		t.Fatalf("the documented defaults do not pass validation: %v", errs)
	}
	if c != DefaultConfig() {
		t.Errorf("defaults applied as stored values differ from DefaultConfig")
	}
	def := DefaultConfig()
	if def.Interval != 15*time.Minute || def.WeightAgreement != 30 || def.PromoteScore != 70 {
		t.Errorf("defaults: %+v", def)
	}
	var sum float64
	for _, w := range def.weights() {
		sum += w
	}
	if sum != 100 {
		t.Errorf("default weights add up to %v", sum)
	}

	var o Config
	errs := o.set().Apply(map[string]json.RawMessage{
		"promote_score": json.RawMessage(`75`),
		"min_peers":     json.RawMessage(`"five"`),
		"no_such_key":   json.RawMessage(`1`),
	})
	if o.PromoteScore != 75 || o.MinPeers != def.MinPeers || len(errs) != 2 {
		t.Errorf("stored values: promote %v, min_peers %v, errors %v", o.PromoteScore, o.MinPeers, errs)
	}
}
