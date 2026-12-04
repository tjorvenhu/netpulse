package installer

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// TestInstallInContainer runs the generated script as root in a Debian
// container against a local HTTPS server: install, a refused download with a
// wrong checksum, a signed release checked with OpenSSL, a foreign signature,
// and uninstall. systemctl is replaced by a stub that records
// its calls, because containers do not run systemd. Needs Docker and the image
// buildpack-deps:bookworm-curl; runs only with NETPULSE_TEST_DOCKER=1.
func TestInstallInContainer(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_DOCKER") != "1" {
		t.Skip("set NETPULSE_TEST_DOCKER=1 to run the install script in a container")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("docker not found")
	}

	agent := []byte("#!/bin/sh\n[ \"$1\" = version ] && echo 1.1.0\nexit 0\n")
	sum := sha256.Sum256(agent)
	goodSum := hex.EncodeToString(sum[:])
	badSum := strings.Repeat("0", 64)

	certPEM, tlsCert := selfSigned(t, "host.docker.internal")
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	base := fmt.Sprintf("https://host.docker.internal:%d", port)
	wantSum := goodSum

	releasePub, releasePriv, _ := ed25519.GenerateKey(rand.Reader)
	_, strangerPriv, _ := ed25519.GenerateKey(rand.Reader)
	signed, _ := json.Marshal(protocol.ReleaseManifest{Version: "1.1.0", OS: "linux", Arch: "amd64", SHA256: goodSum, Size: int64(len(agent))})
	var signWith ed25519.PrivateKey

	mux := http.NewServeMux()
	mux.HandleFunc("GET /install/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "text" || r.URL.Query().Get("arch") == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		fmt.Fprintf(w, "version=1.1.0\nurl=%s/dl/netpulse-agent\nsha256=%s\nsize=%d\n", base, wantSum, len(agent))
		if signWith != nil {
			fmt.Fprintf(w, "manifest=%s\nsignature=%s\n", base64.StdEncoding.EncodeToString(signed),
				protocol.Sign(signWith, protocol.ReleaseSigningMessage(signed)))
		}
	})
	mux.HandleFunc("GET /dl/netpulse-agent", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(agent) })
	srv := &http.Server{Handler: mux, TLSConfig: &tls.Config{Certificates: []tls.Certificate{tlsCert}}, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })

	cfg := testConfig
	cfg.APIURL = base
	h, err := New(cfg, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, data []byte, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("install.sh", h.script, 0o644)
	cfg.ReleaseKeys = []ed25519.PublicKey{releasePub}
	hs, err := New(cfg, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	write("install-signed.sh", hs.script, 0o644)
	write("ca.pem", certPEM, 0o644)
	write("stub/systemctl", []byte("#!/bin/sh\necho \"$*\" >> /tmp/systemctl.log\nexit 0\n"), 0o755)

	runIn := func(script string) (string, error) {
		cmd := exec.Command(docker, "run", "--rm", "--add-host=host.docker.internal:host-gateway",
			"-v", dir+":/t:ro", "-e", "CURL_CA_BUNDLE=/t/ca.pem",
			"buildpack-deps:bookworm-curl@sha256:47829a8a72a39ce95fd43d0676572a3e6b7488caa2d6cadae9fe90b0ff77e755", "sh", "-ec",
			"mkdir -p /run/systemd/system /tmp/bin && cp /t/stub/systemctl /tmp/bin/ && chmod +x /tmp/bin/systemctl && export PATH=/tmp/bin:$PATH\n"+script)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	t.Run("install and uninstall", func(t *testing.T) {
		out, err := runIn(`
printf 'tok_123.abc\n' | sh /t/install.sh --token-file - --profile minimal
test -x /usr/local/bin/netpulse-agent
test "$(stat -c '%a %U %G' /etc/netpulse/agent.conf)" = "640 root netpulse"
grep -qx 'NETPULSE_CONTROLLER=https://agent.netpulse.example' /etc/netpulse/agent.conf
grep -qx 'NETPULSE_PROFILE=minimal' /etc/netpulse/agent.conf
echo "--- the token is not in the configuration, but in a file only the agent reads and may delete"
! grep -q 'tok_123' /etc/netpulse/agent.conf
grep -qx 'NETPULSE_ENROLLMENT_TOKEN_FILE=/var/lib/netpulse/enrollment-token' /etc/netpulse/agent.conf
test "$(stat -c '%a %U %G' /var/lib/netpulse/enrollment-token)" = "600 netpulse netpulse"
test "$(stat -c '%a %U' /var/lib/netpulse)" = "700 netpulse"
grep -qx 'tok_123.abc' /var/lib/netpulse/enrollment-token
grep -qx 'NETPULSE_AUTO_UPDATE=1' /etc/netpulse/agent.conf
grep -qx 'ExecStart=/usr/local/bin/netpulse-agent run' /etc/systemd/system/netpulse-agent.service
id netpulse
grep -qx 'enable --now netpulse-agent.service' /tmp/systemctl.log
echo "--- second run keeps the configuration"
sh /t/install.sh --profile anchor
grep -qx 'NETPULSE_PROFILE=minimal' /etc/netpulse/agent.conf
mkdir -p /var/lib/netpulse && touch /var/lib/netpulse/node.key
echo "--- uninstall"
sh /t/install.sh --uninstall
test ! -e /usr/local/bin/netpulse-agent
test ! -e /etc/netpulse
test ! -e /etc/systemd/system/netpulse-agent.service
test -e /var/lib/netpulse/node.key
sh /t/install.sh --uninstall --purge
test ! -e /var/lib/netpulse
echo ALL-OK`)
		if err != nil || !strings.Contains(out, "ALL-OK") {
			t.Fatalf("container run failed: %v\n%s", err, out)
		}
	})

	t.Run("token from a file, and an old configuration with the token", func(t *testing.T) {
		out, err := runIn(`
printf 'tok_file.1\n' >/tmp/token
NETPULSE_ENROLLMENT_TOKEN_FILE=/tmp/token sh /t/install.sh
grep -qx 'tok_file.1' /var/lib/netpulse/enrollment-token
! grep -q 'tok_file' /etc/netpulse/agent.conf
if sh /t/install.sh --token a --token-file /tmp/token 2>/dev/null; then echo "two tokens accepted"; exit 1; fi
if printf 'bad token\n' | sh /t/install.sh --token-file - 2>/dev/null; then echo "bad token accepted"; exit 1; fi
echo "--- an install from before keeps the token in the configuration until the node is enrolled"
sh /t/install.sh --uninstall --purge
mkdir -p /etc/netpulse
printf 'NETPULSE_CONTROLLER=https://agent.netpulse.example\nNETPULSE_ENROLLMENT_TOKEN=tok_old\n' >/etc/netpulse/agent.conf
sh /t/install.sh
grep -qx 'NETPULSE_ENROLLMENT_TOKEN=tok_old' /etc/netpulse/agent.conf
mkdir -p /var/lib/netpulse
printf '{\n  "node_id": "0195f0aa-0000-7000-8000-000000000001"\n}\n' >/var/lib/netpulse/state.json
sh /t/install.sh
! grep -q 'tok_old' /etc/netpulse/agent.conf
grep -qx 'NETPULSE_CONTROLLER=https://agent.netpulse.example' /etc/netpulse/agent.conf
test "$(stat -c '%a %U %G' /etc/netpulse/agent.conf)" = "640 root netpulse"
echo TOKEN-OK`)
		if err != nil || !strings.Contains(out, "TOKEN-OK") {
			t.Fatalf("container run: %v\n%s", err, out)
		}
	})

	t.Run("wrong checksum installs nothing", func(t *testing.T) {
		wantSum = badSum
		defer func() { wantSum = goodSum }()
		out, err := runIn(`
if sh /t/install.sh; then echo "install succeeded"; exit 1; fi
test ! -e /usr/local/bin/netpulse-agent
test ! -e /etc/systemd/system/netpulse-agent.service
echo REFUSED-OK`)
		if err != nil || !strings.Contains(out, "REFUSED-OK") || !strings.Contains(out, "checksum mismatch") {
			t.Fatalf("container run: %v\n%s", err, out)
		}
	})

	t.Run("signed release is checked with OpenSSL", func(t *testing.T) {
		signWith = releasePriv
		defer func() { signWith = nil }()
		out, err := runIn(`
sh /t/install-signed.sh --require-signature --no-auto-update
test -x /usr/local/bin/netpulse-agent
grep -qx 'NETPULSE_AUTO_UPDATE=0' /etc/netpulse/agent.conf
echo SIGNED-OK`)
		if err != nil || !strings.Contains(out, "SIGNED-OK") || !strings.Contains(out, "Signature checked") {
			t.Fatalf("container run: %v\n%s", err, out)
		}
	})

	t.Run("foreign signature installs nothing", func(t *testing.T) {
		signWith = strangerPriv
		defer func() { signWith = nil }()
		out, err := runIn(`
if sh /t/install-signed.sh; then echo "install succeeded"; exit 1; fi
test ! -e /usr/local/bin/netpulse-agent
echo "--- a key passed by hand replaces the built-in ones"
if sh /t/install.sh --release-key ` + protocol.EncodePublicKey(releasePub) + `; then echo "install succeeded"; exit 1; fi
test ! -e /usr/local/bin/netpulse-agent
echo REFUSED-OK`)
		if err != nil || !strings.Contains(out, "REFUSED-OK") || !strings.Contains(out, "does not verify") {
			t.Fatalf("container run: %v\n%s", err, out)
		}
	})

	t.Run("unsigned release with a known key installs nothing", func(t *testing.T) {
		out, err := runIn(`
if sh /t/install-signed.sh; then echo "install succeeded"; exit 1; fi
test ! -e /usr/local/bin/netpulse-agent
echo REFUSED-OK`)
		if err != nil || !strings.Contains(out, "REFUSED-OK") || !strings.Contains(out, "carries no signature") {
			t.Fatalf("container run: %v\n%s", err, out)
		}
	})

	t.Run("dry run changes nothing", func(t *testing.T) {
		out, err := runIn(`
sh /t/install.sh --dry-run
test ! -e /usr/local/bin/netpulse-agent
test ! -e /etc/netpulse
echo DRY-OK`)
		if err != nil || !strings.Contains(out, "DRY-OK") {
			t.Fatalf("container run: %v\n%s", err, out)
		}
	})
}

func selfSigned(t *testing.T, host string) ([]byte, tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: host},
		DNSNames:              []string{host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(certPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	if err != nil {
		t.Fatal(err)
	}
	return certPEM, pair
}
