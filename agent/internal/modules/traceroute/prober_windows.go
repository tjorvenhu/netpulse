//go:build windows

package traceroute

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/netip"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
)

// On Windows the IP helper API sends ICMP echo requests with a chosen hop
// limit and returns the address of the router that answered, without any
// privilege. It is what tracert uses. The API builds the ICMP header itself,
// so identifier, sequence number and checksum are not under the module's
// control: Paris mode cannot be honored here, and UDP and TCP probes have no
// equivalent.

var (
	iphlpapi            = windows.NewLazySystemDLL("iphlpapi.dll")
	procIcmpCreateFile  = iphlpapi.NewProc("IcmpCreateFile")
	procIcmp6CreateFile = iphlpapi.NewProc("Icmp6CreateFile")
	procIcmpCloseHandle = iphlpapi.NewProc("IcmpCloseHandle")
	procIcmpSendEcho    = iphlpapi.NewProc("IcmpSendEcho")
	procIcmp6SendEcho2  = iphlpapi.NewProc("Icmp6SendEcho2")

	kernel32                      = windows.NewLazySystemDLL("kernel32.dll")
	procQueryPerformanceCounter   = kernel32.NewProc("QueryPerformanceCounter")
	procQueryPerformanceFrequency = kernel32.NewProc("QueryPerformanceFrequency")
)

// Status codes of the IP helper API (ipexport.h).
const (
	ipSuccess             = 0
	ipDestNetUnreachable  = 11002 // IPv6: no route
	ipDestHostUnreachable = 11003 // IPv6: address unreachable
	ipDestProtUnreachable = 11004 // IPv6: administratively prohibited
	ipDestPortUnreachable = 11005
	ipTTLExpiredTransit   = 11013 // IPv6: hop limit exceeded
)

// ipOptionInformation is IP_OPTION_INFORMATION.
type ipOptionInformation struct {
	TTL         uint8
	TOS         uint8
	Flags       uint8
	OptionsSize uint8
	OptionsData uintptr
}

// perfCounter reads the high-resolution counter. The Go clock on Windows
// advances in steps of about half a millisecond, too coarse for the first
// hops of a path.
func perfCounter() int64 {
	var v int64
	_, _, _ = procQueryPerformanceCounter.Call(uintptr(unsafe.Pointer(&v)))
	return v
}

func perfFrequency() int64 {
	var v int64
	_, _, _ = procQueryPerformanceFrequency.Call(uintptr(unsafe.Pointer(&v)))
	return v
}

type winProber struct {
	guard   *netguard.Guard
	dst     netip.Addr
	cfg     config
	payload []byte
	freq    int64
	replies chan probeReply

	sent, received atomic.Int64
}

func openIcmpHandle(v6 bool) (windows.Handle, error) {
	proc := procIcmpCreateFile
	if v6 {
		proc = procIcmp6CreateFile
	}
	if err := proc.Find(); err != nil {
		return 0, err
	}
	h, _, err := proc.Call()
	if windows.Handle(h) == windows.InvalidHandle {
		return 0, err
	}
	return windows.Handle(h), nil
}

func openProber(env *measure.Env, cfg config, dst netip.Addr) (prober, error) {
	if cfg.method != methodICMP {
		return nil, &errUnsupported{cfg.method + ": " + noPortProbes}
	}
	if err := env.Guard.CheckAddr(dst); err != nil {
		return nil, err
	}
	h, err := openIcmpHandle(dst.Is6())
	if err != nil {
		return nil, &errUnsupported{"icmp: IP helper API not usable: " + err.Error()}
	}
	_, _, _ = procIcmpCloseHandle.Call(uintptr(h))

	payload := make([]byte, echoPayloadLen)
	if _, err := rand.Read(payload[:4]); err != nil {
		return nil, errors.New("no random source")
	}
	copy(payload[4:], "netpulse traceroute")
	freq := perfFrequency()
	if freq <= 0 {
		freq = 1
	}
	return &winProber{
		guard: env.Guard, dst: dst, cfg: cfg, payload: payload, freq: freq,
		// Room for every probe of the run: a sender never blocks, even if
		// nobody reads any more.
		replies: make(chan probeReply, cfg.maxProbes()),
	}, nil
}

const noPortProbes = "not available on Windows, which offers no unprivileged way to read the ICMP errors for UDP or TCP probes"

func (p *winProber) Sequential() bool { return false }

func (p *winProber) Counters() (int64, int64) { return p.sent.Load(), p.received.Load() }

// Close returns at once. Probes still waiting for a reply end on their own
// within the hop timeout and release their handles.
func (p *winProber) Close() {}

func (p *winProber) Send(ttl, seq int) (time.Time, error) {
	if err := p.guard.CheckAddr(p.dst); err != nil {
		return time.Time{}, err
	}
	ipHeader := int64(20)
	if p.dst.Is6() {
		ipHeader = 40
	}
	p.sent.Add(ipHeader + 8 + int64(len(p.payload)))
	sentAt := time.Now()
	go func() {
		if r, ok := p.echo(ttl, seq); ok {
			p.received.Add(ipHeader + 8 + ipHeader + 8)
			p.replies <- r
		}
	}()
	return sentAt, nil
}

func (p *winProber) Recv(ctx context.Context, deadline time.Time) (probeReply, bool) {
	wait := time.Until(deadline)
	if wait <= 0 {
		select {
		case r := <-p.replies:
			return r, true
		default:
			return probeReply{}, false
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case r := <-p.replies:
		return r, true
	case <-timer.C:
	case <-ctx.Done():
	}
	return probeReply{}, false
}

// echo sends one echo request and blocks until the reply, an ICMP error or
// the hop timeout.
func (p *winProber) echo(ttl, seq int) (probeReply, bool) {
	v6 := p.dst.Is6()
	h, err := openIcmpHandle(v6)
	if err != nil {
		return probeReply{}, false
	}
	defer procIcmpCloseHandle.Call(uintptr(h))

	opts := ipOptionInformation{TTL: uint8(ttl)}
	reply := make([]byte, 512)
	timeoutMs := uintptr(p.cfg.hopTimeout / time.Millisecond)

	var (
		n        uintptr
		from     netip.Addr
		status   uint32
		begin    = perfCounter()
		received time.Time
	)
	if v6 {
		var src, dst windows.RawSockaddrInet6
		src.Family = windows.AF_INET6
		dst.Family = windows.AF_INET6
		dst.Addr = p.dst.As16()
		n, _, _ = procIcmp6SendEcho2.Call(uintptr(h), 0, 0, 0,
			uintptr(unsafe.Pointer(&src)), uintptr(unsafe.Pointer(&dst)),
			uintptr(unsafe.Pointer(&p.payload[0])), uintptr(len(p.payload)),
			uintptr(unsafe.Pointer(&opts)),
			uintptr(unsafe.Pointer(&reply[0])), uintptr(len(reply)), timeoutMs)
		// ICMPV6_ECHO_REPLY: a packed IPV6_ADDRESS_EX (port 2, flow info 4,
		// address 16, scope 4), then status and round trip time, aligned
		// to four bytes.
		from = netip.AddrFrom16([16]byte(reply[6:22]))
		status = binary.LittleEndian.Uint32(reply[28:])
	} else {
		a := p.dst.As4()
		n, _, _ = procIcmpSendEcho.Call(uintptr(h), uintptr(binary.LittleEndian.Uint32(a[:])),
			uintptr(unsafe.Pointer(&p.payload[0])), uintptr(len(p.payload)),
			uintptr(unsafe.Pointer(&opts)),
			uintptr(unsafe.Pointer(&reply[0])), uintptr(len(reply)), timeoutMs)
		// ICMP_ECHO_REPLY: address, status, round trip time, each 4 bytes.
		from = netip.AddrFrom4([4]byte(reply[0:4]))
		status = binary.LittleEndian.Uint32(reply[4:])
	}
	elapsed := perfCounter() - begin
	received = time.Now()
	if n == 0 && status == 0 {
		return probeReply{}, false // timeout or local failure, nothing in the buffer
	}
	if from.IsUnspecified() {
		return probeReply{}, false
	}

	r := probeReply{
		seq: seq, from: from, at: received, hasRTT: true,
		rtt: time.Duration(float64(elapsed) / float64(p.freq) * float64(time.Second)),
	}
	switch status {
	case ipSuccess:
		r.kind = kindDestination
	case ipTTLExpiredTransit:
		r.kind = kindTimeExceeded
	case ipDestNetUnreachable:
		r.kind, r.icmpErr = kindUnreachable, "net_unreachable"
		if v6 {
			r.icmpErr = "no_route"
		}
	case ipDestHostUnreachable:
		r.kind, r.icmpErr = kindUnreachable, "host_unreachable"
	case ipDestProtUnreachable:
		r.kind, r.icmpErr = kindUnreachable, "protocol_unreachable"
		if v6 {
			r.icmpErr = "admin_prohibited"
		}
	case ipDestPortUnreachable:
		r.kind, r.icmpErr = kindUnreachable, "port_unreachable"
	default:
		return probeReply{}, false
	}
	return r, true
}

func capabilities() Caps {
	caps := Caps{Missing: map[string]string{
		methodUDP:       noPortProbes,
		methodTCP:       noPortProbes,
		"icmp_raw":      "not used on Windows",
		"icmp_datagram": "not used on Windows",
	}}
	h, err := openIcmpHandle(false)
	if err != nil {
		caps.Missing[methodICMP] = "IP helper API not usable: " + err.Error()
		return caps
	}
	_, _, _ = procIcmpCloseHandle.Call(uintptr(h))
	caps.ICMP, caps.ICMPMode = true, "iphlpapi"
	return caps
}
