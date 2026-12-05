package sourcecreds_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/discovery"
	"github.com/tjorvenhu/netpulse/backend/internal/sourcecreds"
)

func TestNormalize(t *testing.T) {
	secret, _ := sourcecreds.Find("peeringdb", "api_key")
	collectors, _ := sourcecreds.Find("routeviews", "collectors")
	for _, tc := range []struct {
		name string
		slot sourcecreds.Slot
		in   string
		want string
		err  error
	}{
		{"trimmed", secret, "  abcdEFGH1234.-_~+/=\n", "abcdEFGH1234.-_~+/=", nil},
		{"empty", secret, " \n", "", sourcecreds.ErrEmpty},
		{"too short", secret, "abc1234", "", sourcecreds.ErrLength},
		{"too long", secret, strings.Repeat("a", sourcecreds.MaxSecretLength+1), "", sourcecreds.ErrLength},
		{"space inside", secret, "abcd efgh ijkl", "", sourcecreds.ErrWhitespace},
		{"line break inside", secret, "abcdefgh\nijkl", "", sourcecreds.ErrWhitespace},
		{"tab inside", secret, "abcdefgh\tijkl", "", sourcecreds.ErrWhitespace},
		{"control character", secret, "abcdefgh\x00ijkl", "", sourcecreds.ErrWhitespace},
		{"invalid utf-8", secret, "abcdefgh\xffijkl", "", sourcecreds.ErrWhitespace},
		{"collectors", collectors, "route-views2, Route-Views.LINX route-views2", "route-views.linx,route-views2", nil},
		{"collectors off", collectors, "off", "off", nil},
		{"collectors empty", collectors, "", "", sourcecreds.ErrEmpty},
	} {
		got, err := tc.slot.Normalize(tc.in)
		if tc.err != nil {
			if !errors.Is(err, tc.err) {
				t.Errorf("%s: error %v, want %v", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: %q %v, want %q", tc.name, got, err, tc.want)
		}
	}
	if _, err := collectors.Normalize("rrc00"); err == nil || strings.Contains(err.Error(), "routing:") {
		t.Errorf("a RIS collector name: %v", err)
	}
	// An error never repeats the value.
	if _, err := secret.Normalize("secret value"); err == nil || strings.Contains(err.Error(), "secret value") {
		t.Errorf("error %v", err)
	}
}

func TestHint(t *testing.T) {
	for in, want := range map[string]string{
		"":                 "",
		"fifteen-chars-x":  "", // 15 characters: no hint
		"0123456789abcdef": "…cdef",
		"äöüäöüäöüäöüäöüäöü1ß":  "…öü1ß",
		"pdb-key-ABCDEFGH-9z7Q": "…9z7Q",
	} {
		if got := sourcecreds.Hint(in); got != want {
			t.Errorf("Hint(%q) = %q, want %q", in, got, want)
		}
	}
}

// Every variable a discovery connector reads has a slot, and every slot of
// a discovery source names a variable its connector reads. A connector that
// gets a new secret without a slot could only be configured through .env.
func TestSlotsMatchConnectors(t *testing.T) {
	read := map[string]string{}
	for _, c := range discovery.DefaultConnectors() {
		info := c.Describe()
		for _, env := range info.SecretEnv {
			read[env] = c.ID()
			slot, ok := sourcecreds.ForEnv(env)
			if !ok {
				t.Errorf("%s reads %s, which has no slot", c.ID(), env)
				continue
			}
			if slot.SourceID != c.ID() || !slot.Secret || slot.Required != info.RequiresSecret {
				t.Errorf("slot %s does not match connector %s (requires secret %v)", slot.ID(), c.ID(), info.RequiresSecret)
			}
		}
	}
	ids := map[string]bool{}
	for _, slot := range sourcecreds.Slots() {
		if ids[slot.ID()] {
			t.Errorf("duplicate slot %s", slot.ID())
		}
		ids[slot.ID()] = true
		if !strings.HasPrefix(slot.Env, "NETPULSE_") || slot.Label == "" || !strings.HasPrefix(slot.HelpURL, "https://") ||
			!slices.Contains([]string{"next_run", "next_poll"}, slot.Applies) {
			t.Errorf("slot %s is incomplete: %+v", slot.ID(), slot)
		}
		if slot.SourceID != "routeviews" && read[slot.Env] != slot.SourceID {
			t.Errorf("slot %s names %s, which no connector of that source reads", slot.ID(), slot.Env)
		}
		if got, ok := sourcecreds.Find(slot.SourceID, slot.Key); !ok || got.ID() != slot.ID() {
			t.Errorf("Find(%s)", slot.ID())
		}
	}
}
