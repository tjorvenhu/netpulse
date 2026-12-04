package installer

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

func TestPSQuote(t *testing.T) {
	for in, want := range map[string]string{
		"":                    "''",
		"NetPulse":            "'NetPulse'",
		"Net'Pulse":           "'Net''Pulse'",
		"$(Remove-Item x) `n": "'$(Remove-Item x) `n'",
		"a‘b’c‚d":             "'a‘‘b’’c‚‚d'",
		"x‛y“z":               "'x‛‛y“z'",
	} {
		if got := psQuote(in); got != want {
			t.Errorf("psQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPowerShellScript(t *testing.T) {
	cfg := testConfig
	cfg.Brand = "Net'Pulse $(id) ’x"
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	cfg.ReleaseKeys = []ed25519.PublicKey{pub}
	h, err := New(cfg, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	script := string(h.ps)
	if !strings.HasPrefix(script, "\ufeff# Net'Pulse") {
		t.Errorf("the script does not start with a byte order mark and the header: %q", firstLines(script, 1))
	}
	for _, want := range []string{
		"$Brand = 'Net''Pulse $(id) ’’x'",
		"$Controller = 'https://agent.netpulse.example'",
		"$ManifestUrl = 'https://netpulse.example/install/manifest.json'",
		"$PublicUrl = 'https://netpulse.example'",
		"$ReleaseKeys = '" + protocol.EncodePublicKey(pub) + "'",
		"Invoke-WebRequest -UseBasicParsing https://agent.netpulse.example/install.ps1 -OutFile netpulse-install.ps1",
		"os=windows&arch=$Arch",
		"'service', 'install', '--config', $Conf",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q", want)
		}
	}

	mux := http.NewServeMux()
	h.Mount(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/install.ps1", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != script || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("GET /install.ps1: %d %v", rec.Code, rec.Header())
	}
}

// powershell finds Windows PowerShell or PowerShell 7.
func powershell(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"powershell.exe", "pwsh"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Skip("no PowerShell on this machine")
	return ""
}

func runPowerShell(t *testing.T, ps, file string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(ps, append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", file}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return code, stdout.String(), stderr.String()
}

func writeScript(t *testing.T, h *Handler) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "netpulse-install.ps1")
	if err := os.WriteFile(path, h.ps, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPowerShellSyntax(t *testing.T) {
	ps := powershell(t)
	h, err := New(testConfig, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	path := writeScript(t, h)
	check := filepath.Join(t.TempDir(), "check.ps1")
	if err := os.WriteFile(check, []byte(`param([string]$Path)
$errors = $null
$null = [System.Management.Automation.Language.Parser]::ParseFile($Path, [ref]$null, [ref]$errors)
foreach ($e in $errors) { [Console]::Error.WriteLine("$($e.Extent.StartLineNumber): $($e.Message)") }
exit $errors.Count
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runPowerShell(t, ps, check, "-Path", path); code != 0 {
		t.Fatalf("the PowerShell script does not parse:\n%s", stderr)
	}
}

// TestPowerShellOptions runs the parts of the script that change nothing:
// help, the checks of the options, and an uninstall with -DryRun.
func TestPowerShellOptions(t *testing.T) {
	ps := powershell(t)
	h, err := New(testConfig, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	path := writeScript(t, h)
	tests := []struct {
		args       []string
		code       int
		out, error string
	}{
		{args: []string{"-Help"}, out: "-TokenFile FILE"},
		{args: []string{"-Channel", "nightly"}, code: 1, error: "unknown channel nightly"},
		{args: []string{"-Profile", "huge"}, code: 1, error: "unknown profile huge"},
		{args: []string{"-Token", "a b"}, code: 1, error: "characters a token never has"},
		{args: []string{"-ReleaseKey", "not base64!"}, code: 1, error: "base64 Ed25519 public key"},
		{args: []string{"-Purge"}, code: 1, error: "-Purge only works together with -Uninstall"},
		{args: []string{"-Token", "abc", "-TokenFile", path}, code: 1, error: "not both"},
		{args: []string{"-Uninstall", "-Purge", "-DryRun"}, out: "would delete"},
	}
	for _, tt := range tests {
		code, stdout, stderr := runPowerShell(t, ps, path, tt.args...)
		if code != tt.code || !strings.Contains(stdout, tt.out) || !strings.Contains(stderr, tt.error) {
			t.Errorf("%q: code %d\nstdout %s\nstderr %s", tt.args, code, stdout, stderr)
		}
	}

	// Nothing answers on port 1: the lookup fails before anything is
	// downloaded or changed.
	cfg := testConfig
	cfg.APIURL = "https://127.0.0.1:1"
	h, err = New(cfg, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runPowerShell(t, ps, writeScript(t, h), "-DryRun")
	if code != 1 || !strings.Contains(stdout, "Looking up the current stable release for windows/") || !strings.Contains(stderr, "no release for windows/") {
		t.Errorf("-DryRun without a server: code %d\nstdout %s\nstderr %s", code, stdout, stderr)
	}
}

// TestPowerShellEd25519 runs the signature check of the script against Go's
// crypto/ed25519: valid signatures of a release manifest verify, changed or
// foreign ones do not.
func TestPowerShellEd25519(t *testing.T) {
	ps := powershell(t)
	h, err := New(testConfig, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	script := string(h.ps)
	begin := strings.Index(script, "# --- Ed25519 (RFC 8032), begin ---")
	end := strings.Index(script, "# Save-Https")
	if begin < 0 || end < begin {
		t.Fatal("the Ed25519 part of the script was not found")
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	manifest, _ := json.Marshal(protocol.ReleaseManifest{Version: "1.5.0", OS: "windows", Arch: "amd64", SHA256: strings.Repeat("ab", 32), Size: 11})
	sig := ed25519.Sign(priv, protocol.ReleaseSigningMessage(manifest))
	tampered := append([]byte(nil), manifest...)
	tampered[len(tampered)-2] ^= 1
	// S + L is the same scalar, but not in canonical form: rejected.
	order, _ := new(big.Int).SetString("7237005577332262213973186563042994763544275306153779316044716493398990962909", 10)
	s := new(big.Int).SetBytes(reverse(sig[32:]))
	s.Add(s, order)
	malleable := append(append([]byte(nil), sig[:32]...), reverse(s.FillBytes(make([]byte, 32)))...)
	notOnCurve := make([]byte, 32)
	notOnCurve[0] = 2 // y = 2 has no x on the curve

	type c struct {
		Name, Pub, Msg, Sig string
		Release, Want       bool
	}
	b64 := base64.StdEncoding.EncodeToString
	cases := []c{
		{Name: "release", Pub: b64(pub), Msg: b64(manifest), Sig: b64(sig), Release: true, Want: true},
		{Name: "tampered", Pub: b64(pub), Msg: b64(tampered), Sig: b64(sig), Release: true},
		{Name: "foreign-key", Pub: b64(other), Msg: b64(manifest), Sig: b64(sig), Release: true},
		{Name: "not-release-message", Pub: b64(pub), Msg: b64(manifest), Sig: b64(sig)},
		{Name: "malleable-s", Pub: b64(pub), Msg: b64(manifest), Sig: b64(malleable), Release: true},
		{Name: "not-on-curve", Pub: b64(notOnCurve), Msg: b64(manifest), Sig: b64(sig), Release: true},
		{Name: "short", Pub: b64(pub), Msg: b64(manifest), Sig: b64(sig[:63]), Release: true},
	}
	if ed25519.Verify(pub, protocol.ReleaseSigningMessage(manifest), malleable) {
		t.Fatal("crypto/ed25519 accepts a non-canonical S, the case would test nothing")
	}
	raw, _ := json.Marshal(cases)
	dir := t.TempDir()
	casesFile := filepath.Join(dir, "cases.json")
	if err := os.WriteFile(casesFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	test := "param([string]$Cases)\nSet-StrictMode -Version 3.0\n$ErrorActionPreference = 'Stop'\n" + script[begin:end] + `
"works=$(Test-Ed25519Works)"
foreach ($c in (Get-Content -Raw -LiteralPath $Cases | ConvertFrom-Json)) {
	$msg = [Convert]::FromBase64String($c.Msg)
	if ($c.Release) { $msg = [Text.Encoding]::ASCII.GetBytes("NP1-RELEASE` + "`" + `n" + (Get-Sha256Hex $msg)) }
	"$($c.Name)=$(Test-Ed25519 ([Convert]::FromBase64String($c.Pub)) $msg ([Convert]::FromBase64String($c.Sig)))"
}
`
	testFile := filepath.Join(dir, "ed25519.ps1")
	if err := os.WriteFile(testFile, []byte("\ufeff"+test), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runPowerShell(t, ps, testFile, "-Cases", casesFile)
	if code != 0 {
		t.Fatalf("exit status %d\n%s\n%s", code, stdout, stderr)
	}
	want := []string{"works=True"}
	for _, tc := range cases {
		res := "False"
		if tc.Want {
			res = "True"
		}
		want = append(want, tc.Name+"="+res)
	}
	got := strings.Fields(stdout)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("results:\n%s\nwant\n%s\nstderr: %s", strings.Join(got, "\n"), strings.Join(want, "\n"), stderr)
	}
}

func reverse(b []byte) []byte {
	out := make([]byte, len(b))
	for i, v := range b {
		out[len(b)-1-i] = v
	}
	return out
}
