package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

// fakeResult builds one plausible result for a task, shaped like what the
// real module reports (protocol/protocol.go), with the detail of the task's
// type. base is the typical round trip of this agent to this target, so the
// series of one pair is steady and the rollups see realistic spreads.
// Nothing here is a measurement: the generator stands in for the network.
func fakeResult(rng *rand.Rand, t protocol.Task, scheduled, started time.Time, base float64, successRate float64) protocol.Result {
	ok := rng.Float64() < successRate
	rtt := base * (0.9 + 0.3*rng.Float64())
	r := protocol.Result{
		ID: uuid.Must(uuid.NewV7()).String(), TaskID: t.ID, Target: t.Target.ID, Type: t.Type,
		ScheduledAt: scheduled.UTC(), StartedAt: started.UTC(), DurationMs: round3(rtt * 1.5),
		IPVersion: 4, ResolvedIP: fakeAddr(t.Target.ID), Success: ok,
		BytesSent: 120, BytesReceived: 400,
	}
	if t.Target.IPVersion == 6 {
		r.IPVersion, r.ResolvedIP = 6, fakeAddr6(t.Target.ID)
	}
	port := t.Target.Port
	switch t.Type {
	case protocol.TypePing:
		p := &protocol.PingResult{Method: "icmp_datagram", Sent: 3, Received: 3, PacketSize: 56, TTL: 57}
		if !ok {
			p.Received = 0
			p.LossPct = 100
			r.ErrorClass = protocol.ErrPacketLoss
			p.RTTsMs = []float64{-1, -1, -1}
		} else {
			rtts := []float64{round3(rtt), round3(rtt * 1.02), round3(rtt * 0.98)}
			p.RTTsMs = rtts
			p.MinMs, p.MaxMs, p.MedianMs = rtts[2], rtts[1], rtts[0]
			p.AvgMs = round3((rtts[0] + rtts[1] + rtts[2]) / 3)
			p.StddevMs = round3(rtt * 0.016)
			p.JitterMs = round3(rtt * 0.03)
		}
		r.Ping = p
	case protocol.TypeDNS:
		d := &protocol.DNSResult{Transport: "udp", Server: r.ResolvedIP, QName: "example.org.", QType: "A",
			RCode: "NOERROR", ResolveMs: round3(rtt), AnswerCount: 1, Answers: []string{"192.0.2.10"}, MinTTL: 300, ResponseSz: 56}
		if !ok {
			d.RCode, d.AnswerCount, d.Answers, d.MinTTL = "SERVFAIL", 0, nil, 0
			r.ErrorClass = protocol.ErrDNSServFail
		}
		r.DNS = d
	case protocol.TypeHTTP:
		if port == 0 {
			port = 443
		}
		h := &protocol.HTTPResult{URL: fmt.Sprintf("https://target-%s:%d/", short(t.Target.ID), port), Method: "GET", StatusCode: 200,
			HTTPVersion: "2", DNSMs: round3(rtt * 0.2), ConnectMs: round3(rtt), TLSMs: round3(rtt * 1.1), TTFBMs: round3(rtt * 2.3),
			TotalMs: round3(rtt * 2.6), BodyBytes: 15320, TLSVersion: "TLS1.3", ALPN: "h2"}
		if !ok {
			h.StatusCode, h.FailedPhase = 503, "response"
			r.ErrorClass = protocol.ErrHTTPStatus
		}
		r.HTTP = h
	case protocol.TypeTCP:
		if port == 0 {
			port = 443
		}
		r.TCP = &protocol.TCPResult{Port: port, ConnectMs: round3(rtt)}
		if !ok {
			r.TCP = nil
			r.ErrorClass = protocol.ErrTimeout
		}
	case protocol.TypeTLS:
		if port == 0 {
			port = 443
		}
		nb := started.Add(-40 * 24 * time.Hour).UTC().Truncate(time.Second)
		tl := &protocol.TLSResult{Port: port, ServerName: "target-" + short(t.Target.ID), HandshakeMs: round3(rtt * 1.1), ConnectMs: round3(rtt),
			Version: "TLS1.3", CipherSuite: "TLS_AES_128_GCM_SHA256", ALPN: "h2", ChainValid: true, HostnameValid: true,
			NotBefore: nb, NotAfter: nb.Add(90 * 24 * time.Hour), DaysRemaining: 50, Issuer: "Load Test CA", Subject: "CN=target",
			SANCount: 2, ChainLength: 2, LeafFingerprint: fingerprint(t.Target.ID), KeyType: "ECDSA-P256"}
		if !ok {
			tl = nil
			r.ErrorClass = protocol.ErrTLSHandshake
		}
		r.TLS = tl
	case protocol.TypeTraceroute:
		hops := make([]protocol.TracerouteHop, 0, 8)
		addrs := ""
		for ttl := 1; ttl <= 8; ttl++ {
			h := protocol.TracerouteHop{TTL: ttl, Replies: 2, RTTsMs: []float64{round3(rtt * float64(ttl) / 8), round3(rtt * float64(ttl) / 8 * 1.05)}}
			switch {
			case ttl == 1:
				h.Masked = []string{"private"}
			case ttl == 5:
				h.Replies, h.RTTsMs = 0, nil
			default:
				a := fmt.Sprintf("198.51.100.%d", ttl*10)
				h.Addrs = []string{a}
				addrs += a
			}
			hops = append(hops, h)
		}
		sum := sha256.Sum256([]byte(addrs))
		r.Traceroute = &protocol.TracerouteResult{Method: "icmp", Reached: ok, HopCount: len(hops), MaxTTL: 30, ProbesPer: 2, Hops: hops,
			PathHash: hex.EncodeToString(sum[:8])}
		if !ok {
			r.ErrorClass = protocol.ErrNoICMPReply
		}
	case protocol.TypeNTP:
		r.NTP = &protocol.NTPResult{Stratum: 2, OffsetMs: round3(rng.Float64()*4 - 2), DelayMs: round3(rtt), RootDelayMs: 1.2, RootDispMs: 0.8,
			ReferenceID: "192.0.2.123", Synchronized: true, Version: 4}
		if !ok {
			r.NTP = nil
			r.ErrorClass = protocol.ErrTimeout
		}
	case protocol.TypeQUIC:
		r.QUIC = &protocol.QUICResult{HandshakeMs: round3(rtt * 1.2), QUICVersion: "v1", ALPN: "h3"}
		if !ok {
			r.QUIC = nil
			r.ErrorClass = protocol.ErrQUICHandshake
		}
	default:
		// A type this generator does not know (throughput): report it as
		// unsupported, like an agent without the module.
		r.Success = false
		r.ErrorClass = protocol.ErrUnsupported
	}
	if !r.Success && r.ErrorDetail == "" {
		r.ErrorDetail = "simulated failure"
	}
	return r
}

// fakeAddr derives a stable documentation address (TEST-NET-2) from the
// target ID, so the same target always "resolves" to the same address.
func fakeAddr(targetID string) string {
	sum := sha256.Sum256([]byte(targetID))
	return fmt.Sprintf("198.51.100.%d", 1+int(sum[0])%250)
}

func fakeAddr6(targetID string) string {
	sum := sha256.Sum256([]byte(targetID))
	return fmt.Sprintf("2001:db8::%x", 1+int(sum[0])<<8|int(sum[1]))
}

func fingerprint(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func round3(v float64) float64 {
	return float64(int64(v*1000+0.5)) / 1000
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}
