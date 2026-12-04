package chq

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

func TestErrMapsClickHouseExceptions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		cause  bool
	}{
		{"rows cap", &clickhouse.Exception{Code: 158, Message: "Limit for rows to read exceeded"}, http.StatusBadRequest, true},
		{"query memory cap", &clickhouse.Exception{Code: 241, Message: "Memory limit (for query) exceeded: would use 1.01 GiB"}, http.StatusBadRequest, true},
		{"server memory", &clickhouse.Exception{Code: 241, Message: "Memory limit (total) exceeded: would use 3.52 GiB"}, http.StatusServiceUnavailable, true},
		{"timeout", &clickhouse.Exception{Code: 159, Message: "Timeout exceeded"}, http.StatusBadRequest, true},
		{"wrapped cap", fmt.Errorf("read: %w", &clickhouse.Exception{Code: 396, Message: "too many"}), http.StatusBadRequest, true},
		{"deadline", context.DeadlineExceeded, http.StatusBadRequest, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var he *httpx.Error
			if !errors.As(Err(tc.err), &he) {
				t.Fatalf("Err(%v) is no httpx.Error", tc.err)
			}
			if he.Status != tc.status {
				t.Errorf("status %d, want %d", he.Status, tc.status)
			}
			if (he.Err != nil) != tc.cause {
				t.Errorf("cause kept = %v, want %v", he.Err != nil, tc.cause)
			}
		})
	}
	// The shared value must not pick up the cause of one request.
	_ = Err(&clickhouse.Exception{Code: 158})
	if ErrTooExpensive.Err != nil {
		t.Fatal("ErrTooExpensive was modified")
	}
}
