//go:build deps

// Package agent pins the dependency set of the agent module so that parallel
// work does not have to touch go.mod for the common libraries. The file is
// never compiled into a binary.
package agent

import (
	_ "github.com/google/uuid"
	_ "github.com/klauspost/compress/gzip"
	_ "github.com/miekg/dns"
	_ "github.com/quic-go/quic-go/http3"
	_ "github.com/tjorvenhu/netpulse/protocol"
	_ "golang.org/x/net/http2"
	_ "golang.org/x/net/icmp"
	_ "golang.org/x/sync/errgroup"
	_ "golang.org/x/sys/cpu"
	_ "golang.org/x/time/rate"
)
