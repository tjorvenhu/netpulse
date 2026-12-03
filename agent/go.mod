module github.com/tjorvenhu/netpulse/agent

go 1.27

require (
	github.com/google/uuid v1.6.0
	github.com/klauspost/compress v1.20.5
	github.com/miekg/dns v1.1.74
	github.com/quic-go/quic-go v0.66.0
	github.com/tjorvenhu/netpulse/protocol v0.0.0
	golang.org/x/net v0.63.0
	golang.org/x/sync v0.25.0
	golang.org/x/sys v0.50.0
	golang.org/x/time v0.16.0
)

require (
	github.com/quic-go/qpack v0.6.0 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace github.com/tjorvenhu/netpulse/protocol => ../protocol
