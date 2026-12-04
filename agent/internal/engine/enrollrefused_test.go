package engine

import (
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/client"
)

// A refused enrollment waits at least enrollRefusedDelay (minus jitter), so a
// node with a bad token does not collect 403s that get its address banned by a
// WAF in front of the controller. Other failures keep the normal backoff.
func TestRefusedEnrollmentWaitsLong(t *testing.T) {
	e := &Engine{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	floor := enrollRefusedDelay - enrollRefusedDelay/10
	for _, tc := range []struct {
		name string
		what string
		err  error
		long bool
	}{
		{"403 unsigned", "enrollment", &client.APIError{Status: 403, Unverified: true}, true},
		{"401", "enrollment", &client.APIError{Status: 401}, true},
		{"400", "enrollment", &client.APIError{Status: 400}, true},
		{"429", "enrollment", &client.APIError{Status: 429}, false},
		{"503", "enrollment", &client.APIError{Status: 503}, false},
		{"transport", "enrollment", errors.New("connection refused"), false},
		{"403 on heartbeat", "heartbeat", &client.APIError{Status: 403}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bo := &client.Backoff{Base: time.Second, Max: 5 * time.Minute, Min: 500 * time.Millisecond}
			got := e.failDelay(tc.what, tc.err, bo)
			if long := got >= floor; long != tc.long {
				t.Fatalf("delay %v, want long=%v", got, tc.long)
			}
		})
	}
}
