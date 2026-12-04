// Package loctext carries generated sentences in a form a client can phrase in
// its own language: a stable key and structured parameters.
//
// The server keeps writing the English sentence next to it. A client looks the
// key up in its dictionary (packages/i18n, namespace "texts") and falls back
// to the English sentence when the key or a nested key is unknown.
//
// Parameter values are numbers, strings that are values and not words (names
// of targets and providers, prefixes, codes, UTC times in RFC 3339), booleans,
// a nested *LocalizedText, or a []*LocalizedText that the client joins with a
// comma. They are never parts of an English sentence.
package loctext

import (
	"encoding/json"
	"math"
	"time"
)

// LocalizedText is a sentence as a key with parameters.
type LocalizedText struct {
	Key    string         `json:"key"`
	Params map[string]any `json:"params"`
}

// P is the parameter map of a text.
type P = map[string]any

// New returns a text. A nil map becomes an empty one, so params is always an
// object in JSON.
func New(key string, params P) *LocalizedText {
	if params == nil {
		params = P{}
	}
	return &LocalizedText{Key: key, Params: params}
}

// Time renders a time as a parameter: RFC 3339 in UTC, whole seconds. The
// client shows the clock time, and the date when the times of one text fall on
// different UTC days.
func Time(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }

// Round returns x rounded to the given number of decimals, so that the client
// shows the same digits as the English sentence. NaN and infinities become 0.
func Round(x float64, decimals int) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	p := math.Pow(10, float64(decimals))
	return math.Round(x*p) / p
}

// Duration is the nested text of a short duration: whole hours, whole
// minutes, minutes and seconds, or seconds, as the English sentences of the
// routing observatory write it.
func Duration(d time.Duration) *LocalizedText {
	d = d.Round(time.Second)
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return New("common.duration.hours", P{"count": int(d / time.Hour)})
	case d >= time.Minute && d%time.Minute == 0:
		return New("common.duration.minutes", P{"count": int(d / time.Minute)})
	case d >= time.Minute:
		return New("common.duration.min_sec", P{"min": int(d / time.Minute), "sec": int(d % time.Minute / time.Second)})
	}
	return New("common.duration.seconds", P{"count": int(d / time.Second)})
}

// Minutes is the nested text of a duration in whole minutes.
func Minutes(d time.Duration) *LocalizedText {
	return New("common.duration.minutes", P{"count": int(d.Round(time.Minute) / time.Minute)})
}

// ASN is the nested text of an AS number, for lists of networks.
func ASN(asn uint32) *LocalizedText {
	return New("common.asn", P{"asn": asn})
}

// Parse reads a text from JSON, for example from a details column. Empty
// input, null, invalid JSON and a text without key give nil.
func Parse(raw []byte) *LocalizedText {
	if len(raw) == 0 {
		return nil
	}
	var t *LocalizedText
	if err := json.Unmarshal(raw, &t); err != nil || t == nil || t.Key == "" {
		return nil
	}
	if t.Params == nil {
		t.Params = P{}
	}
	return t
}

// ASNs is a list of AS numbers as nested texts.
func ASNs(asns []uint32) []*LocalizedText {
	out := make([]*LocalizedText, len(asns))
	for i, a := range asns {
		out[i] = ASN(a)
	}
	return out
}
