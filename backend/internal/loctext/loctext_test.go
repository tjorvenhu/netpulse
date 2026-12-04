package loctext

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
	"time"
)

func TestDuration(t *testing.T) {
	tests := []struct {
		d      time.Duration
		key    string
		params P
	}{
		{0, "common.duration.seconds", P{"count": 0}},
		{1400 * time.Millisecond, "common.duration.seconds", P{"count": 1}},
		{59 * time.Second, "common.duration.seconds", P{"count": 59}},
		{time.Minute, "common.duration.minutes", P{"count": 1}},
		{61 * time.Second, "common.duration.min_sec", P{"min": 1, "sec": 1}},
		{time.Hour, "common.duration.hours", P{"count": 1}},
		{time.Hour + time.Minute, "common.duration.minutes", P{"count": 61}},
		{time.Hour + time.Second, "common.duration.min_sec", P{"min": 60, "sec": 1}},
	}
	for _, tt := range tests {
		got := Duration(tt.d)
		if got.Key != tt.key || !reflect.DeepEqual(got.Params, tt.params) {
			t.Errorf("%s: %s %v, want %s %v", tt.d, got.Key, got.Params, tt.key, tt.params)
		}
	}
}

func TestRound(t *testing.T) {
	tests := []struct {
		x        float64
		decimals int
		want     float64
	}{
		{3.26, 1, 3.3},
		{3.24, 1, 3.2},
		{155.95, 0, 156},
		{0.125, 2, 0.13},
		{math.NaN(), 1, 0},
		{math.Inf(1), 0, 0},
	}
	for _, tt := range tests {
		if got := Round(tt.x, tt.decimals); got != tt.want {
			t.Errorf("Round(%v, %d) = %v, want %v", tt.x, tt.decimals, got, tt.want)
		}
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want *LocalizedText
	}{
		{"empty", "", nil},
		{"null", "null", nil},
		{"not JSON", "{", nil},
		{"an empty string from a missing column", `""`, nil},
		{"no key", `{"params":{"a":1}}`, nil},
		{"no params", `{"key":"routing.rpki"}`, &LocalizedText{Key: "routing.rpki", Params: P{}}},
		{"nested", `{"key":"a","params":{"n":2,"t":{"key":"b","params":{}}}}`,
			&LocalizedText{Key: "a", Params: P{"n": 2.0, "t": map[string]any{"key": "b", "params": map[string]any{}}}}},
	}
	for _, tt := range tests {
		if got := Parse([]byte(tt.raw)); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %#v, want %#v", tt.name, got, tt.want)
		}
	}
}

// A text without params is still an object in JSON, never null.
func TestNewParamsAreAnObject(t *testing.T) {
	b, err := json.Marshal(New("incident.state.resolved", nil))
	if err != nil || string(b) != `{"key":"incident.state.resolved","params":{}}` {
		t.Errorf("%s %v", b, err)
	}
}
