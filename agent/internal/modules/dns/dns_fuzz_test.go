package dns

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	mdns "github.com/miekg/dns"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Fuzz tests of the DNS module: the params a plan carries and the bytes a
// server answers with. go test runs the seeds only; .github/workflows/fuzz.yml
// runs the fuzzers on a schedule.

func FuzzParams(f *testing.F) {
	for _, s := range []struct {
		params, host string
		port         int
	}{
		{`{"qname":"www.example.org","qtype":"AAAA"}`, "1.1.1.1", 53},
		{`{"transport":"doh","qname":"example.org.","doh_path":"/dns-query","tls_server_name":"cloudflare-dns.com"}`, "1.1.1.1", 443},
		{`{"transport":"dot","qname":".","qtype":"ns","dnssec":true,"nsid":true,"recursive":false}`, "a.root-servers.net", 853},
		{`{"transport":"doq","qname":"4.4.8.8.in-addr.arpa","qtype":"PTR","expect_rcode":"noerror","expect_answers":["dns.google."]}`, "dns.example", 853},
		{`{"qname":"1.0.0.10.in-addr.arpa","qtype":"PTR"}`, "9.9.9.9", 53},
		{`{"qname":"b.a.9.8.7.6.5.0.4.0.0.0.3.0.0.0.2.0.0.0.1.0.0.0.0.0.0.0.1.2.3.4.ip6.arpa","qtype":"PTR"}`, "9.9.9.9", 53},
		{`{"qname":"printer.local"}`, "9.9.9.9", 53},
		{`{"qname":"a..b"}`, "9.9.9.9", 5353},
		{`{"transport":"doh","qname":"x.example","doh_path":"/../admin"}`, "[2606:4700::1111]", 443},
		{`{"qname":"Kexample.org","random_prefix":true}`, "9.9.9.9", 53},
		{`{"qname":"x.example","unknown":true}`, "9.9.9.9", 53},
	} {
		f.Add([]byte(s.params), s.host, s.port, false)
	}
	f.Fuzz(func(t *testing.T, raw []byte, host string, port int, anchor bool) {
		target := protocol.Target{ID: "tg", Host: host, Port: port, Category: "dns_resolver", Anchor: anchor}
		c, err := parse(target, raw)
		if (err == nil) != ((&Module{}).Validate(target, json.RawMessage(raw)) == nil) {
			t.Fatalf("parse and Validate disagree on %s", raw)
		}
		if err != nil {
			return
		}
		switch {
		case c.port < 1 || c.port > 65535 || (!anchor && !slices.Contains(protocol.AllowedPorts[protocol.TypeDNS], c.port)):
			t.Fatalf("port %d accepted", c.port)
		case !strings.HasSuffix(c.qname, ".") || len(c.qname) > 254:
			t.Fatalf("qname %q accepted", c.qname)
		case c.qname != "." && checkName(c.qname) != "":
			t.Fatalf("qname %q: %s", c.qname, checkName(c.qname))
		case c.dohPath != defaultDoHPath && checkDoHPath(c.dohPath) != nil:
			t.Fatalf("doh path %q accepted", c.dohPath)
		case strings.Contains(c.dohPath, "..") || strings.Contains(c.dohPath, "//") || !strings.HasPrefix(c.dohPath, "/"):
			t.Fatalf("doh path %q accepted", c.dohPath)
		case len(c.expectAnswers) > maxExpectAnswers:
			t.Fatalf("%d expected answers accepted", len(c.expectAnswers))
		}
		if _, ok := defaultPorts[c.transport]; !ok {
			t.Fatalf("transport %q accepted", c.transport)
		}
		// What the query carries is the checked name, unchanged.
		q := buildQuery(c, c.qname, 7)
		if _, err := q.Pack(); err != nil && c.qname != "." {
			t.Fatalf("query for %q does not pack: %v", c.qname, err)
		}
	})
}

// checkName returns why a normalized query name is not a plain lower-case
// ASCII DNS name, or "".
func checkName(n string) string {
	n = strings.TrimSuffix(n, ".")
	for _, label := range strings.Split(n, ".") {
		if label == "" || len(label) > 63 {
			return "empty or long label"
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return "character outside a-z 0-9 - _"
			}
		}
	}
	for _, s := range blockedSuffixes {
		if n == s || strings.HasSuffix(n, "."+s) {
			return "private namespace"
		}
	}
	return ""
}

// streamConn is the server side of a TCP or QUIC stream: it swallows the
// query and plays back canned bytes.
type streamConn struct {
	in  bytes.Buffer
	out io.Reader
}

func (s *streamConn) Write(b []byte) (int, error) { return s.in.Write(b) }
func (s *streamConn) Read(b []byte) (int, error)  { return s.out.Read(b) }

func fuzzConfig(qtype string) config {
	c, err := parse(protocol.Target{ID: "tg", Host: "9.9.9.9", Port: 53}, []byte(`{"qname":"www.example.org","qtype":"`+qtype+`","dnssec":true,"nsid":true,"expect_answers":["192.0.2.1"]}`))
	if err != nil {
		panic(err)
	}
	return c
}

var fuzzQTypes = []string{"A", "AAAA", "TXT", "MX", "CNAME", "NS", "SOA", "PTR", "CAA", "DS", "DNSKEY", "HTTPS"}

// FuzzStreamResponse feeds a length-prefixed answer through the stream
// exchange of TCP, DoT and DoQ and the summary the module reports.
func FuzzStreamResponse(f *testing.F) {
	frame := func(m *mdns.Msg) []byte {
		wire, err := m.Pack()
		if err != nil {
			f.Fatal(err)
		}
		out := binary.BigEndian.AppendUint16(nil, uint16(len(wire)))
		return append(out, wire...)
	}
	const id = 0x4e50
	for i, rrs := range [][]string{
		{"www.example.org. 300 IN A 192.0.2.1", "www.example.org. 300 IN A 192.0.2.2"},
		{"www.example.org. 60 IN CNAME edge.example.net.", "edge.example.net. 20 IN AAAA 2001:db8::1"},
		{`www.example.org. 3600 IN TXT "v=spf1 -all" "\001\255"`},
		{"www.example.org. 300 IN MX 10 Mail.Example.Org."},
		{"www.example.org. 300 IN SOA ns1.example.org. hostmaster.example.org. 1 7200 3600 1209600 300"},
		{`www.example.org. 300 IN CAA 0 issue "letsencrypt.org"`},
		{"www.example.org. 300 IN HTTPS 1 . alpn=h2,h3 ipv4hint=192.0.2.1"},
		{"www.example.org. 4294967295 IN A 192.0.2.9"},
	} {
		qt := fuzzQTypes[[]int{0, 1, 2, 3, 6, 9, 11, 0}[i]]
		c := fuzzConfig(qt)
		q := buildQuery(c, c.qname, id)
		r := new(mdns.Msg)
		r.SetReply(q)
		for _, s := range rrs {
			rr, err := mdns.NewRR(s)
			if err != nil {
				f.Fatal(err)
			}
			r.Answer = append(r.Answer, rr)
		}
		opt := &mdns.OPT{Hdr: mdns.RR_Header{Name: ".", Rrtype: mdns.TypeOPT}}
		opt.Option = append(opt.Option, &mdns.EDNS0_NSID{Code: mdns.EDNS0NSID, Nsid: "6e73312e66726131"},
			&mdns.EDNS0_EDE{InfoCode: 6, ExtraText: "bogus"})
		r.Extra = append(r.Extra, opt)
		f.Add(frame(r), uint8(i), uint16(id))
		r.Rcode = mdns.RcodeServerFailure
		f.Add(frame(r), uint8(i), uint16(id))
	}
	f.Add([]byte{0, 5, 1, 2, 3, 4, 5}, uint8(0), uint16(0))
	f.Add([]byte{0xff, 0xff, 0}, uint8(0), uint16(0))
	f.Add([]byte{}, uint8(0), uint16(0))

	f.Fuzz(func(t *testing.T, stream []byte, qt uint8, qid uint16) {
		c := fuzzConfig(fuzzQTypes[int(qt)%len(fuzzQTypes)])
		q := buildQuery(c, c.qname, qid)
		conn := &streamConn{out: bytes.NewReader(stream)}
		resp, size, err := streamExchange(conn, nil, q)
		if conn.in.Len() < 2 || int(binary.BigEndian.Uint16(conn.in.Bytes())) != conn.in.Len()-2 {
			t.Fatal("query was not sent with a correct length prefix")
		}
		if err != nil {
			return
		}
		if size < 12 || size > len(stream)-2 {
			t.Fatalf("size %d from a stream of %d bytes", size, len(stream))
		}
		if !resp.Response || resp.Id != qid {
			t.Fatal("accepted a message that does not answer the query")
		}
		if len(resp.Question) > 0 && (!strings.EqualFold(resp.Question[0].Name, c.qname) || resp.Question[0].Qtype != c.qtype) {
			t.Fatal("accepted an answer to another question")
		}

		s := summarize(resp, c.qtype)
		if len(s.answers) > maxAnswers || s.count < 0 || s.minTTL < 0 {
			t.Fatalf("summary %+v", s)
		}
		for _, a := range append(append([]string(nil), s.answers...), s.typed...) {
			if len(a) > maxAnswerLen+len("nsec3param:") {
				t.Fatalf("answer of %d bytes: %q", len(a), a)
			}
			if !utf8.ValidString(a) {
				t.Fatalf("answer is not valid UTF-8: %q", a)
			}
		}
		if !slices.IsSorted(s.answers) {
			t.Fatal("answers not sorted")
		}
		_ = matchExpectation(c, resp.Rcode, s)
		class, text := classifyRCode(resp, mdns.RcodeSuccess)
		if class == "" || text == "" {
			t.Fatal("rcode without class")
		}
		if code, ok := dnssecEDE(resp); ok && (code < 5 || code > 12) {
			t.Fatalf("EDE %d taken as a DNSSEC failure", code)
		}
		n := nsid(resp)
		if len(n) > 64 {
			t.Fatalf("nsid of %d bytes", len(n))
		}
		for i := 0; i < len(n); i++ {
			if n[i] < 0x20 || n[i] > 0x7e {
				t.Fatalf("nsid %q is not printable", n)
			}
		}
	})
}
