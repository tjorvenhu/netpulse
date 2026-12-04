package tls

import (
	"encoding/json"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Fuzz test of the TLS module params. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzer on a schedule.

func FuzzDecode(f *testing.F) {
	for _, p := range []string{``, `{}`, `{"server_name":"example.org","alpn":["h2","http/1.1"],"min_version":"TLS1.3"}`, `{"server_name":"192.0.2.1"}`,
		`{"server_name":"Kexample.org"}`, `{"alpn":[""]}`, `{"alpn":["a b"]}`, `{"min_version":"SSL3"}`, `{"server_name":"a..b"}`, `{"x":1}`} {
		f.Add([]byte(p), "example.org", 443, false)
	}
	f.Fuzz(func(t *testing.T, raw []byte, host string, port int, anchor bool) {
		target := protocol.Target{ID: "tg", Host: host, Port: port, Anchor: anchor}
		p, err := decode(target, json.RawMessage(raw))
		if (err == nil) != (Module{}.Validate(target, json.RawMessage(raw)) == nil) {
			t.Fatal("decode and Validate disagree")
		}
		if err != nil {
			return
		}
		if _, ok := versions[p.MinVersion]; !ok {
			t.Fatalf("min version %q", p.MinVersion)
		}
		if len(p.ALPN) > 8 {
			t.Fatalf("%d alpn protocols", len(p.ALPN))
		}
		for _, a := range p.ALPN {
			for i := 0; i < len(a); i++ {
				if a[i] <= 0x20 || a[i] >= 0x7f {
					t.Fatalf("alpn %q", a)
				}
			}
		}
		// The server name goes into the ClientHello as it is: plain ASCII only.
		for i := 0; i < len(p.ServerName); i++ {
			if p.ServerName[i] >= 0x80 || p.ServerName[i] <= 0x20 {
				t.Fatalf("server name %q is not plain ASCII", p.ServerName)
			}
		}
		if !anchor && port != 0 && port != 443 && port != 853 && port != 8443 {
			t.Fatalf("port %d accepted", port)
		}
	})
}
