package dns

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	mdns "github.com/miekg/dns"

	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/modutil"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	transportUDP = "udp"
	transportTCP = "tcp"
	transportDoT = "dot"
	transportDoH = "doh"
	transportDoQ = "doq"

	defaultDoHPath   = "/dns-query"
	maxDoHPath       = 128
	maxExpectAnswers = 16
	maxExpectLen     = 255
	randomLabelLen   = 16 // hex characters
)

// queryTypes is the closed list of record types. ANY, AXFR and IXFR are not
// in it on purpose.
var queryTypes = map[string]uint16{
	"A": mdns.TypeA, "AAAA": mdns.TypeAAAA, "CNAME": mdns.TypeCNAME, "MX": mdns.TypeMX,
	"NS": mdns.TypeNS, "TXT": mdns.TypeTXT, "SOA": mdns.TypeSOA, "CAA": mdns.TypeCAA,
	"HTTPS": mdns.TypeHTTPS, "SVCB": mdns.TypeSVCB, "DS": mdns.TypeDS,
	"DNSKEY": mdns.TypeDNSKEY, "PTR": mdns.TypePTR,
}

// blockedSuffixes are names that belong to private namespaces. A query for
// them would leak local names to a public resolver or probe somebody's
// internal zone.
var blockedSuffixes = []string{
	"local", "localhost", "internal", "lan", "home.arpa", "home", "corp",
	"intranet", "private", "onion",
}

var defaultPorts = map[string]int{
	transportUDP: 53, transportTCP: 53, transportDoT: 853, transportDoH: 443, transportDoQ: 853,
}

// config is a validated task.
type config struct {
	transport     string
	port          int
	qname         string // FQDN, lower case, without the random label
	qtype         uint16
	qtypeName     string
	dohPath       string
	serverName    string // name verified on encrypted transports
	dnssec        bool
	recursive     bool
	nsid          bool
	randomPrefix  bool
	expectRCode   int // -1: not set
	expectAnswers []string
}

func (c config) encrypted() bool {
	return c.transport == transportDoT || c.transport == transportDoH || c.transport == transportDoQ
}

func (c config) hasExpectation() bool { return c.expectRCode >= 0 || len(c.expectAnswers) > 0 }

// parse validates target and params and returns the effective configuration.
func parse(target protocol.Target, raw []byte) (config, error) {
	var p protocol.DNSParams
	if err := modutil.DecodeParams(raw, &p); err != nil {
		return config{}, err
	}
	if err := modutil.CheckHostSyntax(target.Host); err != nil {
		return config{}, err
	}
	if err := modutil.CheckIPVersion(target.IPVersion); err != nil {
		return config{}, err
	}

	c := config{expectRCode: -1, recursive: true}
	c.transport = p.Transport
	if c.transport == "" {
		c.transport = transportUDP
	}
	if _, ok := defaultPorts[c.transport]; !ok {
		return config{}, fmt.Errorf("transport %q is not one of udp, tcp, dot, doh, doq", p.Transport)
	}

	c.port = target.Port
	if c.port == 0 {
		c.port = defaultPorts[c.transport]
	}
	if c.port < 1 || c.port > 65535 {
		return config{}, fmt.Errorf("port %d out of range", c.port)
	}
	if !target.Anchor && !slices.Contains(protocol.AllowedPorts[protocol.TypeDNS], c.port) {
		return config{}, fmt.Errorf("port %d is not an allowed DNS port", c.port)
	}

	qtype := strings.ToUpper(p.QType)
	if qtype == "" {
		qtype = "A"
	}
	t, ok := queryTypes[qtype]
	if !ok {
		return config{}, fmt.Errorf("qtype %q is not supported", p.QType)
	}
	c.qtype, c.qtypeName = t, qtype

	name, err := checkQName(p.QName, p.RandomPrefix)
	if err != nil {
		return config{}, err
	}
	c.qname = name

	if p.DoHPath != "" && c.transport == transportDoH {
		if err := checkDoHPath(p.DoHPath); err != nil {
			return config{}, err
		}
		c.dohPath = p.DoHPath
	}
	if c.dohPath == "" {
		c.dohPath = defaultDoHPath
	}

	if p.TLSServerName != "" {
		if modutil.IsIPLiteral(p.TLSServerName) {
			return config{}, errors.New("tls_server_name must be a hostname")
		}
		if err := modutil.CheckHostname(p.TLSServerName); err != nil {
			return config{}, fmt.Errorf("tls_server_name: %w", err)
		}
		c.serverName = strings.ToLower(strings.TrimSuffix(p.TLSServerName, "."))
	} else {
		c.serverName = strings.ToLower(strings.TrimSuffix(target.Host, "."))
	}

	c.dnssec, c.nsid, c.randomPrefix = p.DNSSEC, p.NSID, p.RandomPrefix
	if p.Recursive != nil {
		c.recursive = *p.Recursive
	}

	if p.ExpectRCode != "" {
		rc, ok := mdns.StringToRcode[strings.ToUpper(p.ExpectRCode)]
		if !ok {
			return config{}, fmt.Errorf("expect_rcode %q is not a known rcode", p.ExpectRCode)
		}
		c.expectRCode = rc
	}
	if len(p.ExpectAnswers) > maxExpectAnswers {
		return config{}, fmt.Errorf("expect_answers has more than %d entries", maxExpectAnswers)
	}
	for _, e := range p.ExpectAnswers {
		if e == "" || len(e) > maxExpectLen {
			return config{}, fmt.Errorf("expect_answers entry empty or longer than %d characters", maxExpectLen)
		}
		c.expectAnswers = append(c.expectAnswers, normalizeExpected(c.qtype, e))
	}
	return c, nil
}

// checkQName validates the query name and returns it as a lower-case FQDN.
func checkQName(qname string, randomPrefix bool) (string, error) {
	if qname == "" {
		return "", errors.New("qname is empty")
	}
	if qname == "." {
		// The root itself (". NS", ". SOA"), or with a random label below it
		// the classic "does the root answer NXDOMAIN" probe.
		return ".", nil
	}
	name := strings.ToLower(strings.TrimSuffix(qname, "."))
	limit := 253
	if randomPrefix {
		limit -= randomLabelLen + 1
	}
	if len(name) > limit {
		return "", errors.New("qname is too long")
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", errors.New("qname has an empty label or one longer than 63 characters")
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			switch {
			case ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9', ch == '-', ch == '_':
			default:
				return "", errors.New("qname has a character outside letters, digits, hyphen and underscore")
			}
		}
	}
	for _, suffix := range blockedSuffixes {
		if name == suffix || strings.HasSuffix(name, "."+suffix) {
			return "", fmt.Errorf("qname is in the private namespace .%s", suffix)
		}
	}
	if err := checkReverseName(labels); err != nil {
		return "", err
	}
	return name + ".", nil
}

// inZone reports whether the lower-case FQDN name is one of zones or below
// one of them. Zones are lower case without dots at either end.
func inZone(name string, zones []string) bool {
	name = strings.TrimSuffix(name, ".")
	if name == "" {
		return false
	}
	for _, z := range zones {
		if z != "" && (name == z || strings.HasSuffix(name, "."+z)) {
			return true
		}
	}
	return false
}

// checkReverseName refuses reverse lookups for address space the agent would
// not measure: a PTR query for 10.1.2.3 asks a public resolver about
// somebody's internal network.
func checkReverseName(labels []string) error {
	n := len(labels)
	if n < 2 || labels[n-1] != "arpa" {
		return nil
	}
	switch labels[n-2] {
	case "in-addr":
		parts := labels[:n-2]
		if len(parts) > 4 {
			return errors.New("qname is not a valid in-addr.arpa name")
		}
		if len(parts) == 0 {
			return nil
		}
		var b [4]byte
		for i, part := range parts {
			v, err := strconv.ParseUint(part, 10, 8)
			if err != nil {
				return errors.New("qname is not a valid in-addr.arpa name")
			}
			b[len(parts)-1-i] = byte(v)
		}
		if r := netguard.CheckAddr(netip.AddrFrom4(b)); r != netguard.Allowed {
			return fmt.Errorf("qname is a reverse lookup in blocked address space (%s)", r)
		}
	case "ip6":
		parts := labels[:n-2]
		if len(parts) > 32 {
			return errors.New("qname is not a valid ip6.arpa name")
		}
		if len(parts) == 0 {
			return nil
		}
		var b [16]byte
		for i, part := range parts {
			if len(part) != 1 {
				return errors.New("qname is not a valid ip6.arpa name")
			}
			v, err := strconv.ParseUint(part, 16, 4)
			if err != nil {
				return errors.New("qname is not a valid ip6.arpa name")
			}
			pos := len(parts) - 1 - i // nibble index from the left
			if pos%2 == 0 {
				b[pos/2] |= byte(v) << 4
			} else {
				b[pos/2] |= byte(v)
			}
		}
		if r := netguard.CheckAddr(netip.AddrFrom16(b)); r != netguard.Allowed {
			return fmt.Errorf("qname is a reverse lookup in blocked address space (%s)", r)
		}
	}
	return nil
}

func checkDoHPath(path string) error {
	if len(path) > maxDoHPath || !strings.HasPrefix(path, "/") {
		return fmt.Errorf("doh_path must start with / and have at most %d characters", maxDoHPath)
	}
	if strings.Contains(path, "..") || strings.Contains(path, "//") {
		return errors.New("doh_path must not contain .. or //")
	}
	for i := 0; i < len(path); i++ {
		ch := path[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9',
			ch == '/', ch == '-', ch == '.', ch == '_', ch == '~':
		default:
			return errors.New("doh_path has a character outside letters, digits and /-._~")
		}
	}
	return nil
}
