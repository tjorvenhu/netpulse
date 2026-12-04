package ping

import (
	"errors"
	"net"
	"net/netip"
	"os"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
	"golang.org/x/sys/unix"
)

// methodOrder is the order in which Run tries the methods.
var methodOrder = []method{methodDatagram, methodRaw}

// openHelper exists on Windows only.
func openHelper(netip.Addr, []byte) (echoConn, error) {
	return nil, errors.New("the IP helper API exists on Windows only")
}

// openDatagram opens an unprivileged ICMP socket (SOCK_DGRAM), which Linux
// permits to the groups in net.ipv4.ping_group_range.
//
// The socket is created by hand instead of through icmp.ListenPacket because
// IP_RECVERR must be set: without it the kernel does not tell a datagram ICMP
// socket about "destination unreachable" answers, and an unreachable host
// would be indistinguishable from one that does not reply.
func openDatagram(v6 bool) (net.PacketConn, *ipv4.PacketConn, *ipv6.PacketConn, error) {
	family, proto := unix.AF_INET, unix.IPPROTO_ICMP
	if v6 {
		family, proto = unix.AF_INET6, unix.IPPROTO_ICMPV6
	}
	fd, err := unix.Socket(family, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return nil, nil, nil, os.NewSyscallError("socket", err)
	}
	f := os.NewFile(uintptr(fd), "icmp")
	defer f.Close() // FilePacketConn works on a duplicate
	var sa unix.Sockaddr = &unix.SockaddrInet4{}
	if v6 {
		sa = &unix.SockaddrInet6{}
		err = unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_RECVERR, 1)
	} else {
		err = unix.SetsockoptInt(fd, unix.IPPROTO_IP, unix.IP_RECVERR, 1)
	}
	if err != nil {
		return nil, nil, nil, os.NewSyscallError("setsockopt", err)
	}
	if err := unix.Bind(fd, sa); err != nil {
		return nil, nil, nil, os.NewSyscallError("bind", err)
	}
	pc, err := net.FilePacketConn(f)
	if err != nil {
		return nil, nil, nil, err
	}
	if v6 {
		return pc, nil, ipv6.NewPacketConn(pc), nil
	}
	return pc, ipv4.NewPacketConn(pc), nil, nil
}
