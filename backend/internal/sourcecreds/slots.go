// Package sourcecreds keeps the credentials and connection settings of
// external data sources that an operator sets in the operations center.
//
// Every slot belongs to one source and mirrors one environment variable. A
// value stored here wins over the variable; without a stored value the
// variable applies, so installations configured through .env keep working.
// Stored values are sealed with a key derived from NETPULSE_SECRET_KEY and
// bound to their slot. The plaintext of a secret slot never leaves this
// package except to the connector that sends it to its source: the API shows
// where the active value comes from and its last four characters at most.
//
// Readers look the value up at the moment they need it (the discovery
// connectors at every run, the RouteViews reader before every poll), so a
// change applies without a restart.
package sourcecreds

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tjorvenhu/netpulse/backend/internal/routing"
)

// Slot is one setting of a source.
type Slot struct {
	SourceID string
	Key      string
	// Env is the environment variable that applies when nothing is stored.
	Env string
	// Label names the slot in English. The operations center has its own
	// translations and falls back to this.
	Label string
	// Secret slots are write-only: the API never returns their value, only
	// a hint. Non-secret slots (a collector list) are returned in full.
	Secret bool
	// Required is true when the source cannot run without the value.
	Required bool
	// HelpURL is where an operator gets the value.
	HelpURL string
	// Applies says when a change takes effect: "next_run" (the next sync of
	// the source) or "next_poll" (the next poll of the RouteViews archive).
	Applies string
	// normalize checks a value and returns the form that is stored.
	normalize func(string) (string, error)
}

// ID is "<source_id>/<key>", the primary key of the stored row.
func (s Slot) ID() string { return s.SourceID + "/" + s.Key }

// Validation bounds of a secret value. Real tokens of the three sources are
// 40 to 64 characters long.
const (
	MinSecretLength = 8
	MaxSecretLength = 1024
	// hintMinLength: shorter values get no hint, the last four characters
	// would be too large a part of them.
	hintMinLength = 16
)

// Environment variables of the slots.
const (
	EnvPeeringDBKey         = "NETPULSE_PEERINGDB_API_KEY"
	EnvCloudflareRadarToken = "NETPULSE_CLOUDFLARE_RADAR_TOKEN"
	EnvHetznerToken         = "NETPULSE_HETZNER_API_TOKEN"
	EnvRouteViewsCollectors = "NETPULSE_ROUTEVIEWS_COLLECTORS"
)

// slots is the closed list of settings the operations center can change.
// The discovery connectors name their variables in SourceInfo.SecretEnv; a
// test keeps both lists in step.
var slots = []Slot{
	{SourceID: "cloud_regions", Key: "hetzner_api_token", Env: EnvHetznerToken, Label: "Hetzner Cloud API token",
		Secret: true, HelpURL: "https://console.hetzner.cloud/projects", Applies: "next_run", normalize: normalizeSecret},
	{SourceID: "cloudflare_radar", Key: "api_token", Env: EnvCloudflareRadarToken, Label: "Cloudflare API token",
		Secret: true, Required: true, HelpURL: "https://dash.cloudflare.com/profile/api-tokens", Applies: "next_run", normalize: normalizeSecret},
	{SourceID: "peeringdb", Key: "api_key", Env: EnvPeeringDBKey, Label: "PeeringDB API key",
		Secret: true, HelpURL: "https://www.peeringdb.com/profile", Applies: "next_run", normalize: normalizeSecret},
	{SourceID: routing.SourceRouteViews, Key: "collectors", Env: EnvRouteViewsCollectors, Label: "RouteViews collectors",
		HelpURL: "https://archive.routeviews.org/", Applies: "next_poll", normalize: normalizeCollectors},
}

// Slots returns every slot, ordered by source and key.
func Slots() []Slot { return append([]Slot(nil), slots...) }

// Find returns the slot of a source and key.
func Find(sourceID, key string) (Slot, bool) {
	for _, s := range slots {
		if s.SourceID == sourceID && s.Key == key {
			return s, true
		}
	}
	return Slot{}, false
}

// ForEnv returns the slot of an environment variable.
func ForEnv(env string) (Slot, bool) {
	for _, s := range slots {
		if s.Env == env {
			return s, true
		}
	}
	return Slot{}, false
}

// Errors of Normalize. Their text is safe to show: it never contains the value.
var (
	ErrEmpty      = errors.New("the value is empty")
	ErrLength     = fmt.Errorf("the value must be %d to %d characters long", MinSecretLength, MaxSecretLength)
	ErrWhitespace = errors.New("the value must not contain spaces, line breaks or control characters")
)

// Normalize checks a value for the slot and returns the form that is stored.
func (s Slot) Normalize(v string) (string, error) {
	if s.normalize == nil {
		return "", errors.New("sourcecreds: slot without validation")
	}
	return s.normalize(v)
}

// normalizeSecret trims surrounding white space (a pasted token often ends
// with a line break) and rejects anything inside.
func normalizeSecret(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", ErrEmpty
	}
	if !utf8.ValidString(v) {
		return "", ErrWhitespace
	}
	if n := utf8.RuneCountInString(v); n < MinSecretLength || n > MaxSecretLength {
		return "", ErrLength
	}
	for _, r := range v {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", ErrWhitespace
		}
	}
	return v, nil
}

// normalizeCollectors stores the list as routing reads it: sorted, comma
// separated, "off" for none.
func normalizeCollectors(v string) (string, error) {
	if len(v) > 2048 {
		return "", errors.New("the list is too long")
	}
	if strings.TrimSpace(v) == "" {
		return "", ErrEmpty
	}
	cols, err := routing.ParseRouteViewsCollectors(v)
	if err != nil {
		return "", errors.New(strings.TrimPrefix(err.Error(), "routing: "))
	}
	if len(cols) == 0 {
		return "off", nil
	}
	return strings.Join(cols, ","), nil
}

// Hint is what the API may show of a secret value: an ellipsis and its last
// four characters, or nothing for short values.
func Hint(v string) string {
	r := []rune(v)
	if len(r) < hintMinLength {
		return ""
	}
	return "…" + string(r[len(r)-4:])
}
