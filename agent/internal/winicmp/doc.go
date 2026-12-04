// Package winicmp sends ICMP echo requests through the IP helper API of
// Windows (IcmpSendEcho2 and Icmp6SendEcho2 in iphlpapi.dll). The API needs
// no privilege: it is what ping.exe and tracert.exe use. It builds the ICMP
// header itself and matches the replies to the request, so identifier,
// sequence number and checksum are not under the caller's control.
//
// The calls go through golang.org/x/sys/windows, without cgo. On other
// systems the package is empty.
package winicmp
