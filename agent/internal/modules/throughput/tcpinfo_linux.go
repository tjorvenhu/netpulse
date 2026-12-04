package throughput

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// tcpRetransmits sums the segments the kernel retransmitted on the
// connections, from TCP_INFO, which needs no privileges. nil when no
// connection could be asked.
func tcpRetransmits(conns []net.Conn) *int64 {
	var total int64
	asked := false
	for _, c := range conns {
		sc, ok := c.(syscall.Conn)
		if !ok {
			continue
		}
		raw, err := sc.SyscallConn()
		if err != nil {
			continue
		}
		var info *unix.TCPInfo
		var ierr error
		if err := raw.Control(func(fd uintptr) {
			info, ierr = unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
		}); err != nil || ierr != nil || info == nil {
			continue
		}
		total += int64(info.Total_retrans)
		asked = true
	}
	if !asked {
		return nil
	}
	return &total
}
