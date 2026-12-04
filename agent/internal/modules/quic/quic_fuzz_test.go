package quic

import (
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Fuzz test of the QUIC module params. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzer on a schedule.

func FuzzParse(f *testing.F) {
	for _, p := range []string{``, `{}`, `{"server_name":"example.org","h3_path":"/"}`, `{"h3_path":"/x?y=1&z=%41"}`, `{"h3_path":"//evil/"}`,
		`{"h3_path":"/a b"}`, `{"h3_path":"/\r\nX: y"}`, `{"server_name":"192.0.2.1"}`, `{"server_name":"K.example"}`, `{"h3_path":"/#f"}`, `{"x":1}`} {
		f.Add([]byte(p), "example.org", 443, false)
	}
	f.Add([]byte(`{"h3_path":"/"}`), "dns.example", 853, false)
	f.Add([]byte(`{}`), "fe80::1%eth0", 443, false)
	f.Fuzz(func(t *testing.T, raw []byte, host string, port int, anchor bool) {
		c, err := parse(protocol.Target{ID: "tg", Host: host, Port: port, Anchor: anchor}, raw)
		if err != nil {
			return
		}
		switch {
		case c.port < 1 || c.port > 65535 || (!anchor && c.port != 443 && c.port != 853):
			t.Fatalf("port %d accepted", c.port)
		case c.alpn != alpnH3 && c.alpn != alpnDoQ:
			t.Fatalf("alpn %q", c.alpn)
		case c.h3Path != "" && (c.alpn != alpnH3 || checkPath(c.h3Path) != nil):
			t.Fatalf("path %q accepted", c.h3Path)
		case strings.ContainsAny(c.h3Path, " \r\n\t#\x00") || strings.HasPrefix(c.h3Path, "//"):
			t.Fatalf("path %q accepted", c.h3Path)
		case c.serverName == "" || strings.ToLower(c.serverName) != c.serverName || strings.HasSuffix(c.serverName, "."):
			t.Fatalf("server name %q", c.serverName)
		}
		for i := 0; i < len(c.serverName); i++ {
			if c.serverName[i] >= 0x80 || c.serverName[i] <= 0x20 {
				t.Fatalf("server name %q is not plain ASCII", c.serverName)
			}
		}
	})
}
