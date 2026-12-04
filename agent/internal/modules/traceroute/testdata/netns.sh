#!/bin/sh
# Builds a path of two Linux routers out of network namespaces and runs the
# traceroute tests that need a real multi-hop path (TestNetnsPath):
#
#   prober -- r1 -- r2 -- dst
#
# Needs root with CAP_NET_ADMIN and iproute2, for example a throwaway
# container started with --privileged. Nothing outside the namespaces it
# creates is touched, and they are removed at the end.
#
# Usage: netns.sh <traceroute test binary> [go test flags]
#
# The addresses are documentation ranges (RFC 5737, RFC 3849) and are repeated
# in linux_test.go.
set -eu

bin=$1
shift

spaces="p r1 r2 d"
cleanup() {
	for ns in $spaces; do ip netns del "np-$ns" 2>/dev/null || true; done
}
trap cleanup EXIT
cleanup
for ns in $spaces; do
	ip netns add "np-$ns"
	ip -n "np-$ns" link set lo up
done

# link <namespace a> <namespace b>: a veth pair, each end named after the peer.
link() {
	ip link add "to-$2" netns "np-$1" type veth peer name "to-$1" netns "np-$2"
	ip -n "np-$1" link set "to-$2" up
	ip -n "np-$2" link set "to-$1" up
}
# addr <namespace> <peer> <address>...
addr() {
	ns=$1
	dev="to-$2"
	shift 2
	for a in "$@"; do ip -n "np-$ns" addr add "$a" dev "$dev" nodad; done
}
# set <namespace> <sysctl path below /proc/sys> <value>
set_sysctl() {
	ip netns exec "np-$1" sh -c "echo '$3' > /proc/sys/$2"
}

link p r1
link r1 r2
link r2 d

addr p r1 192.0.2.2/30 2001:db8:1::2/64
addr r1 p 192.0.2.1/30 2001:db8:1::1/64
addr r1 r2 192.0.2.5/30 2001:db8:2::1/64
addr r2 r1 192.0.2.6/30 2001:db8:2::2/64
addr r2 d 192.0.2.9/30 2001:db8:3::1/64
addr d r2 192.0.2.10/30 2001:db8:3::2/64

for r in r1 r2; do
	set_sysctl $r net/ipv4/ip_forward 1
	set_sysctl $r net/ipv6/conf/all/forwarding 1
done
# Routers limit ICMP errors to one per second and destination by default. The
# tests want every probe answered.
for ns in r1 r2 d; do
	set_sysctl $ns net/ipv4/icmp_ratelimit 0
	set_sysctl $ns net/ipv6/icmp/ratelimit 0
done
# A new namespace allows datagram ICMP sockets to nobody.
set_sysctl p net/ipv4/ping_group_range "0 2147483647"

ip -n np-p route add default via 192.0.2.1
ip -n np-p -6 route add default via 2001:db8:1::1
ip -n np-d route add default via 192.0.2.9
ip -n np-d -6 route add default via 2001:db8:3::1

ip -n np-r1 route add 192.0.2.8/30 via 192.0.2.6
ip -n np-r1 route add 192.0.2.64/26 via 192.0.2.6
ip -n np-r1 route add 192.0.2.128/25 via 192.0.2.6
ip -n np-r1 -6 route add 2001:db8:3::/64 via 2001:db8:2::2
ip -n np-r1 -6 route add 2001:db8:f::/64 via 2001:db8:2::2

ip -n np-r2 route add 192.0.2.0/30 via 192.0.2.5
ip -n np-r2 -6 route add 2001:db8:1::/64 via 2001:db8:2::1
# r2 drops one prefix without a word and refuses another.
ip -n np-r2 route add blackhole 192.0.2.64/26
ip -n np-r2 route add prohibit 192.0.2.128/25
ip -n np-r2 -6 route add prohibit 2001:db8:f::/64

NETPULSE_TEST_NETNS=1 ip netns exec np-p "$bin" -test.run 'TestNetnsPath' "$@"
