// Package all links every measurement module into the binary. Importing it
// for its side effect registers the modules with package measure.
//
// core.go lists the core modules. The extended modules (dns, traceroute, ntp,
// quic, throughput) are listed in extended.go of this package.
package all

import (
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/http"
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/ping"
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/tcp"
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/tls"
)
