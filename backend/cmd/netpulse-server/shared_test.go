package main

import (
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/config"
)

func TestSharedStateSetting(t *testing.T) {
	for _, tc := range []struct {
		value  string
		shared bool
		bad    bool
	}{
		{"", false, false},
		{"memory", false, false},
		{" NATS ", true, false},
		{"redis", false, true},
	} {
		a := &app{cfg: &config.Config{Getenv: func(k string) string {
			if k == envSharedState {
				return tc.value
			}
			return ""
		}}}
		shared, err := a.sharedState()
		if shared != tc.shared || (err != nil) != tc.bad {
			t.Errorf("%q: shared=%v err=%v", tc.value, shared, err)
		}
	}
	if shared, err := (&app{cfg: &config.Config{}}).sharedState(); shared || err != nil {
		t.Errorf("without Getenv: %v %v", shared, err)
	}
}
