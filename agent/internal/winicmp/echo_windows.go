//go:build windows

package winicmp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi            = windows.NewLazySystemDLL("iphlpapi.dll")
	procIcmpCreateFile  = iphlpapi.NewProc("IcmpCreateFile")
	procIcmp6CreateFile = iphlpapi.NewProc("Icmp6CreateFile")
	procIcmpCloseHandle = iphlpapi.NewProc("IcmpCloseHandle")
	procIcmpSendEcho2   = iphlpapi.NewProc("IcmpSendEcho2")
	procIcmp6SendEcho2  = iphlpapi.NewProc("Icmp6SendEcho2")

	kernel32                      = windows.NewLazySystemDLL("kernel32.dll")
	procQueryPerformanceCounter   = kernel32.NewProc("QueryPerformanceCounter")
	procQueryPerformanceFrequency = kernel32.NewProc("QueryPerformanceFrequency")
)

// Status codes of the IP helper API (ipexport.h). For IPv6 the API reuses
// them: 11002 is "no route", 11003 "address unreachable", 11004
// "administratively prohibited", 11013 "hop limit exceeded".
const (
	StatusSuccess             = 0
	StatusDestNetUnreachable  = 11002
	StatusDestHostUnreachable = 11003
	StatusDestProtUnreachable = 11004
	StatusDestPortUnreachable = 11005
	StatusNoResources         = 11006
	StatusPacketTooBig        = 11009
	StatusReqTimedOut         = 11010
	StatusBadRoute            = 11012
	StatusTTLExpiredTransit   = 11013
	StatusTTLExpiredReassem   = 11014
	StatusParamProblem        = 11015
	StatusBadDestination      = 11018
	StatusGeneralFailure      = 11050
)

// MaxData is the largest payload Echo sends.
const MaxData = 1500

// Reply is the answer to one echo request.
type Reply struct {
	// From is the address that answered: the destination, or a router on
	// the way for an ICMP error. Invalid when nothing came back.
	From netip.Addr
	// Status is one of the Status constants. StatusReqTimedOut: no answer
	// within the timeout.
	Status uint32
	// RTT is the time the call took, from the performance counter. The Go
	// clock on Windows advances in steps too coarse for short paths.
	RTT time.Duration
	// TTL is the time to live of an IPv4 answer, 0 when unknown. The API
	// does not report the hop limit of IPv6 answers.
	TTL int
	// Data is the echoed payload of a successful IPv4 answer, nil otherwise.
	Data []byte
}

// Answered reports whether something came back: an echo reply or an ICMP
// error from a router.
func (r Reply) Answered() bool { return r.From.IsValid() && r.Status != StatusReqTimedOut }

// ipOptionInformation is IP_OPTION_INFORMATION.
type ipOptionInformation struct {
	TTL         uint8
	TOS         uint8
	Flags       uint8
	OptionsSize uint8
	OptionsData uintptr
}

// icmpEchoReply is ICMP_ECHO_REPLY. The pointer fields make it the same
// layout as the C structure on 32 and 64 bit.
type icmpEchoReply struct {
	Address       [4]byte
	Status        uint32
	RoundTripTime uint32
	DataSize      uint16
	Reserved      uint16
	Data          uintptr
	Options       ipOptionInformation
}

// icmpv6EchoReplySize is the size of ICMPV6_ECHO_REPLY: a packed
// IPV6_ADDRESS_EX (port 2, flow info 4, address 16, scope 4 bytes), then
// status and round trip time, aligned to four bytes.
const icmpv6EchoReplySize = 36

// ioStatusBlockSize is room for IO_STATUS_BLOCK, which the reply buffer must
// hold as well.
const ioStatusBlockSize = 16

// Available reports whether the API can be used for the address family.
func Available(v6 bool) error {
	h, err := open(v6)
	if err != nil {
		return err
	}
	closeHandle(h)
	return nil
}

func open(v6 bool) (windows.Handle, error) {
	proc := procIcmpCreateFile
	if v6 {
		proc = procIcmp6CreateFile
	}
	if err := proc.Find(); err != nil {
		return 0, fmt.Errorf("winicmp: %w", err)
	}
	h, _, err := proc.Call()
	if windows.Handle(h) == windows.InvalidHandle {
		return 0, fmt.Errorf("winicmp: open: %w", err)
	}
	return windows.Handle(h), nil
}

func closeHandle(h windows.Handle) { _, _, _ = procIcmpCloseHandle.Call(uintptr(h)) }

func perfCounter() int64 {
	var v int64
	_, _, _ = procQueryPerformanceCounter.Call(uintptr(unsafe.Pointer(&v)))
	return v
}

var perfFrequency = func() int64 {
	var v int64
	_, _, _ = procQueryPerformanceFrequency.Call(uintptr(unsafe.Pointer(&v)))
	if v <= 0 {
		return 1
	}
	return v
}()

func since(begin int64) time.Duration {
	return time.Duration(float64(perfCounter()-begin) / float64(perfFrequency) * float64(time.Second))
}

// Echo sends one echo request with data to dst and waits for the answer at
// most timeout. ttl limits the hops, 0 keeps the system default. The call
// blocks; run it on a goroutine of its own when several probes overlap.
//
// An error means the request could not be sent at all. A request without an
// answer is a Reply with StatusReqTimedOut.
func Echo(dst netip.Addr, ttl int, data []byte, timeout time.Duration) (Reply, error) {
	if !dst.IsValid() || dst.Is4In6() {
		return Reply{}, errors.New("winicmp: destination must be an IPv4 or IPv6 address")
	}
	if len(data) > MaxData {
		return Reply{}, fmt.Errorf("winicmp: payload of %d bytes, at most %d", len(data), MaxData)
	}
	if ttl < 0 || ttl > 255 {
		return Reply{}, fmt.Errorf("winicmp: ttl %d", ttl)
	}
	ms := timeout.Milliseconds()
	switch {
	case ms < 1:
		ms = 1
	case ms > 60_000:
		ms = 60_000
	}
	v6 := dst.Is6()
	h, err := open(v6)
	if err != nil {
		return Reply{}, err
	}
	defer closeHandle(h)

	payload := data
	if len(payload) == 0 {
		payload = []byte{0} // the API wants a buffer even for an empty payload
	}
	var opts *ipOptionInformation
	if ttl > 0 {
		opts = &ipOptionInformation{TTL: uint8(ttl)}
	}
	// Room for the reply structure, the echoed data, an ICMP error with the
	// quoted header and the IO_STATUS_BLOCK.
	reply := make([]byte, 64+len(payload)+8+ioStatusBlockSize+128)

	var (
		n     uintptr
		errno error
		begin = perfCounter()
	)
	if v6 {
		var src, to windows.RawSockaddrInet6
		src.Family = windows.AF_INET6
		to.Family = windows.AF_INET6
		to.Addr = dst.As16()
		n, _, errno = procIcmp6SendEcho2.Call(uintptr(h), 0, 0, 0,
			uintptr(unsafe.Pointer(&src)), uintptr(unsafe.Pointer(&to)),
			uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)),
			uintptr(unsafe.Pointer(opts)),
			uintptr(unsafe.Pointer(&reply[0])), uintptr(len(reply)), uintptr(ms))
	} else {
		a := dst.As4()
		n, _, errno = procIcmpSendEcho2.Call(uintptr(h), 0, 0, 0,
			// IPAddr: the address in network byte order, as it lies in memory.
			uintptr(binary.LittleEndian.Uint32(a[:])),
			uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)),
			uintptr(unsafe.Pointer(opts)),
			uintptr(unsafe.Pointer(&reply[0])), uintptr(len(reply)), uintptr(ms))
	}
	rtt := since(begin)
	if n == 0 {
		// Nothing in the buffer: the status is the last error.
		var en windows.Errno
		if !errors.As(errno, &en) {
			return Reply{}, fmt.Errorf("winicmp: send: %v", errno)
		}
		switch st := uint32(en); st {
		case StatusReqTimedOut, StatusDestNetUnreachable, StatusDestHostUnreachable,
			StatusDestProtUnreachable, StatusDestPortUnreachable, StatusTTLExpiredTransit:
			return Reply{Status: st, RTT: rtt}, nil
		default:
			return Reply{Status: st}, fmt.Errorf("winicmp: send: %w", errno)
		}
	}
	var r Reply
	if v6 {
		r = parse6(reply)
	} else {
		r = parse4(reply, uintptr(unsafe.Pointer(&reply[0])))
	}
	r.RTT = rtt
	return r, nil
}

// parse4 reads an ICMP_ECHO_REPLY at the start of buf. base is the address
// of buf in memory, to locate the echoed data the reply points to.
func parse4(buf []byte, base uintptr) Reply {
	if len(buf) < int(unsafe.Sizeof(icmpEchoReply{})) {
		return Reply{Status: StatusGeneralFailure}
	}
	var er icmpEchoReply
	er.Address = [4]byte(buf[0:4])
	er.Status = binary.LittleEndian.Uint32(buf[4:8])
	er.DataSize = binary.LittleEndian.Uint16(buf[12:14])
	dataOff := unsafe.Offsetof(er.Data)
	optOff := unsafe.Offsetof(er.Options)
	if unsafe.Sizeof(uintptr(0)) == 8 {
		er.Data = uintptr(binary.LittleEndian.Uint64(buf[dataOff:]))
	} else {
		er.Data = uintptr(binary.LittleEndian.Uint32(buf[dataOff:]))
	}
	r := Reply{From: netip.AddrFrom4(er.Address), Status: er.Status}
	if r.From.IsUnspecified() {
		r.From = netip.Addr{}
	}
	if r.Status == StatusSuccess {
		r.TTL = int(buf[optOff])
		if er.Data >= base {
			off := er.Data - base
			if end := off + uintptr(er.DataSize); end <= uintptr(len(buf)) && end >= off {
				r.Data = append([]byte(nil), buf[off:end]...)
			}
		}
	}
	return r
}

// parse6 reads an ICMPV6_ECHO_REPLY at the start of buf.
func parse6(buf []byte) Reply {
	if len(buf) < icmpv6EchoReplySize {
		return Reply{Status: StatusGeneralFailure}
	}
	r := Reply{From: netip.AddrFrom16([16]byte(buf[6:22])), Status: binary.LittleEndian.Uint32(buf[28:32])}
	if r.From.IsUnspecified() {
		r.From = netip.Addr{}
	}
	return r
}
