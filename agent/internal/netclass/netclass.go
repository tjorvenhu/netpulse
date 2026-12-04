// Package netclass tells whether the node reaches the Internet over a mobile
// or tethered link. Throughput tests never run on such a link, and never
// where the agent cannot tell unless the operator says the link is not
// metered (docs/architecture/throughput.md).
//
// The detection reads files only, without privileges and without external
// tools: the default routes from /proc/net/route and /proc/net/ipv6_route,
// and per interface /sys/class/net/<if>/uevent and the uevent of its device.
// It exists on Linux outside containers.
//
// On Windows the agent reads the adapter of the default route (IP helper API)
// and the connection cost of the Network List Manager, which also covers
// links the user or Windows marked as metered (ClassifyWindows). Everywhere
// else the answer is "unknown".
package netclass

import (
	"bufio"
	"io/fs"
	"slices"
	"strings"
)

// Verdict is the outcome of one detection.
type Verdict struct {
	// Known is false when the agent cannot tell.
	Known bool
	// Mobile is true for a mobile or tethered link. Only meaningful when
	// Known.
	Mobile bool
	// Reason explains the verdict in a few words, for logs and results.
	Reason string
}

// Unknown builds a verdict for a host where detection is not possible.
func Unknown(reason string) Verdict { return Verdict{Reason: reason} }

// mobilePrefixes are interface names used by modem drivers.
var mobilePrefixes = []string{"wwan", "wwp", "rmnet", "ccmni"}

// mobileDrivers are the drivers of USB modems and of phones that share their
// mobile connection over USB. cdc_ether also drives some wired USB adapters:
// they are treated as tethering, which errs on the side of not testing.
var mobileDrivers = []string{
	"rndis_host", "ipheth", "cdc_ncm", "cdc_mbim", "qmi_wwan", "huawei_cdc_ncm", "cdc_ether", "option", "sierra_net",
}

// DetectFS runs the detection against a file system rooted at "/" of the
// host. It is the whole logic; Detect calls it with the real root on Linux.
func DetectFS(root fs.FS) Verdict {
	ifaces, err := defaultInterfaces(root)
	if err != nil {
		return Unknown("routing table unreadable")
	}
	if len(ifaces) == 0 {
		return Unknown("no default route")
	}
	for _, name := range ifaces {
		if why := mobileReason(root, name); why != "" {
			return Verdict{Known: true, Mobile: true, Reason: "default route via " + name + ": " + why}
		}
	}
	return Verdict{Known: true, Reason: "default route via " + strings.Join(ifaces, ", ")}
}

// defaultInterfaces returns the interfaces that carry a default route, IPv4
// and IPv6, without duplicates, in table order. An IPv6 table that is missing
// (IPv6 switched off) is not an error.
func defaultInterfaces(root fs.FS) ([]string, error) {
	var out []string
	add := func(name string) {
		if name != "" && name != "lo" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	f, err := root.Open("proc/net/route")
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		if first {
			first = false
			continue // header
		}
		// Iface Destination Gateway Flags RefCnt Use Metric Mask ...
		fields := strings.Fields(sc.Text())
		if len(fields) < 8 {
			continue
		}
		if fields[1] == "00000000" && fields[7] == "00000000" && routeUp(fields[3]) {
			add(fields[0])
		}
	}
	f.Close()
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if f6, err := root.Open("proc/net/ipv6_route"); err == nil {
		sc := bufio.NewScanner(f6)
		for sc.Scan() {
			// dest destlen src srclen nexthop metric refcnt use flags iface
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 {
				continue
			}
			if fields[0] == strings.Repeat("0", 32) && fields[1] == "00" && routeUp(fields[8]) {
				add(fields[9])
			}
		}
		f6.Close()
	}
	return out, nil
}

// routeUp reports whether the hex route flags have RTF_UP (0x1) and not
// RTF_REJECT (0x200).
func routeUp(hex string) bool {
	var v uint64
	for i := 0; i < len(hex); i++ {
		c := hex[i]
		var d uint64
		switch {
		case c >= '0' && c <= '9':
			d = uint64(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint64(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint64(c-'A') + 10
		default:
			return false
		}
		v = v<<4 | d
	}
	return v&0x1 != 0 && v&0x200 == 0
}

// mobileReason returns why an interface counts as mobile, or "".
func mobileReason(root fs.FS, name string) string {
	if strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return ""
	}
	for _, p := range mobilePrefixes {
		if strings.HasPrefix(name, p) {
			return "modem interface name"
		}
	}
	if v := ueventValue(root, "sys/class/net/"+name+"/uevent", "DEVTYPE"); v == "wwan" {
		return "device type wwan"
	}
	if d := ueventValue(root, "sys/class/net/"+name+"/device/uevent", "DRIVER"); d != "" && slices.Contains(mobileDrivers, d) {
		return "driver " + d
	}
	return ""
}

// ueventValue reads KEY=value from a uevent file, "" when absent.
func ueventValue(root fs.FS, path, key string) string {
	b, err := fs.ReadFile(root, path)
	if err != nil || len(b) > 64<<10 {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), key+"="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
