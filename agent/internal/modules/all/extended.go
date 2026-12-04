package all

// The package comment is in core.go. Each import registers its module with
// package measure.
import (
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/dns"
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/ntp"
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/quic"
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/throughput"
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/traceroute"
)
