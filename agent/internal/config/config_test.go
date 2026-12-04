package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.conf")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaults(t *testing.T) {
	// A named file that is empty keeps the test independent of the host.
	c, err := Load(Input{File: writeFile(t, "")})
	if err != nil {
		t.Fatal(err)
	}
	if c.Controller != nil || c.RequireController() == nil {
		t.Error("controller must be unset by default")
	}
	if c.StateDir != DefaultStateDir() || c.Profile != protocol.ProfileBalanced || c.Channel != "stable" {
		t.Errorf("defaults: %+v", c)
	}
	if c.AutoUpdate || c.Paused || c.AllowInsecureController || len(c.AllowPrivate) != 0 {
		t.Errorf("flags must default to off: %+v", c)
	}
	if c.LogLevel != slog.LevelInfo || c.LogFormat != "json" {
		t.Errorf("log defaults: %v %s", c.LogLevel, c.LogFormat)
	}
	if l := c.Limits; l.MaxConcurrent != 0 || l.AllowNodeToNode || l.AllowThroughput || len(l.PolicyOverrides) != 0 {
		t.Errorf("limits: %+v", l)
	}
	if c.Metered != "auto" || c.ThroughputMaxTestMB != 0 || len(c.ThroughputHosts) != 0 || c.Limits.ThroughputMBDay != 0 {
		t.Errorf("throughput defaults: %+v", c)
	}
}

func TestMissingFiles(t *testing.T) {
	// The default file is optional. This holds on any host without it.
	if _, err := os.Stat(DefaultFile); os.IsNotExist(err) {
		if _, err := Load(Input{}); err != nil {
			t.Errorf("missing default file: %v", err)
		}
	}
	if _, err := Load(Input{File: filepath.Join(t.TempDir(), "nope.conf")}); err == nil {
		t.Error("a named file that does not exist must be an error")
	}
}

func TestPrecedence(t *testing.T) {
	file := writeFile(t, `
# comment
NETPULSE_CONTROLLER=https://file.example.org
export NETPULSE_PROFILE="minimal"
NETPULSE_MAX_CONCURRENT = 3
NETPULSE_CHANNEL='beta'
NETPULSE_LOG_LEVEL=debug
`)
	env := []string{
		"NETPULSE_PROFILE=anchor",
		"NETPULSE_MAX_RPS=2.5",
		"NETPULSE_LOG_LEVEL=warn",
		"NETPULSE_TEST_POSTGRES_URL=postgres://ignored", // server-side variable, not ours
		"PATH=/usr/bin",
	}
	c, err := Load(Input{File: file, Environ: env, Flags: map[string]string{"LOG_LEVEL": "error", "STATE_DIR": "/tmp/np"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Controller.String() != "https://file.example.org" || c.Source["CONTROLLER"] != "file" {
		t.Errorf("controller from file: %v (%s)", c.Controller, c.Source["CONTROLLER"])
	}
	if c.Profile != protocol.ProfileAnchor || c.Source["PROFILE"] != "env" {
		t.Errorf("env must override file: %s (%s)", c.Profile, c.Source["PROFILE"])
	}
	if c.LogLevel != slog.LevelError || c.Source["LOG_LEVEL"] != "flag" {
		t.Errorf("flag must override env and file: %v (%s)", c.LogLevel, c.Source["LOG_LEVEL"])
	}
	if c.Limits.MaxConcurrent != 3 || c.Limits.MaxRequestsPerSec != 2.5 || c.Channel != "beta" || c.StateDir != "/tmp/np" {
		t.Errorf("merged values: %+v channel=%s dir=%s", c.Limits, c.Channel, c.StateDir)
	}
	if c.File != file {
		t.Errorf("File = %q", c.File)
	}
}

func TestAllKeys(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	key := protocol.EncodePublicKey(pub)
	env := []string{
		"NETPULSE_CONTROLLER=https://Controller.Example.org:8443/agents/",
		"NETPULSE_ENROLLMENT_TOKEN= tok-123 ",
		"NETPULSE_AUTO_UPDATE=yes",
		"NETPULSE_RELEASE_KEY=" + key,
		"NETPULSE_UPDATE_HOSTS=Downloads.Example.org, github.com",
		"NETPULSE_ALLOW_DOWNGRADE=1",
		"NETPULSE_CONTROLLER_KEY=" + key + "," + key,
		"NETPULSE_MAX_CONCURRENT=8",
		"NETPULSE_MAX_RPS=4",
		"NETPULSE_MAX_TRAFFIC_MB_HOUR=10",
		"NETPULSE_MAX_TRAFFIC_MB_DAY=100",
		"NETPULSE_MAX_TRAFFIC_MB_MONTH=1000",
		"NETPULSE_MAX_QUEUE=500",
		"NETPULSE_ALLOWED_TYPES=ping, TCP,http",
		"NETPULSE_ALLOWED_CATEGORIES=dns_resolver,cdn",
		"NETPULSE_DENIED_CATEGORIES=Service",
		"NETPULSE_ALLOW_NODE_TO_NODE=1",
		"NETPULSE_ALLOW_THROUGHPUT=true",
		"NETPULSE_THROUGHPUT_MB_DAY=300",
		"NETPULSE_THROUGHPUT_MAX_TEST_MB=50",
		"NETPULSE_THROUGHPUT_HOSTS=Speed.Example.org., .netpulse.example",
		"NETPULSE_METERED=0",
		"NETPULSE_PUBLIC_VISIBILITY=hidden",
		"NETPULSE_ALLOW_PRIVATE_CIDRS=127.0.0.0/8, fd00::/8",
		"NETPULSE_ALLOW_LOOPBACK=1",
		"NETPULSE_PAUSED=on",
		"NETPULSE_INFO_URL=https://example.org/about",
		"NETPULSE_LOG_FORMAT=text",
		"NETPULSE_MAX_CLOCK_OFFSET=2h",
		"NETPULSE_DNS_REFERENCE_ZONES=Ref.Example.ORG., probe.example.net",
		"NETPULSE_KEY_ROTATE_AFTER=90d",
	}
	c, err := Load(Input{File: writeFile(t, ""), Environ: env})
	if err != nil {
		t.Fatal(err)
	}
	if c.Controller.String() != "https://controller.example.org:8443/agents" {
		t.Errorf("controller = %s", c.Controller)
	}
	if c.Audience() != "controller.example.org:8443" {
		t.Errorf("audience = %s", c.Audience())
	}
	if c.EnrollmentToken != "tok-123" || !c.AutoUpdate || !c.Paused || c.LogFormat != "text" || c.MaxClockOffset != 2*time.Hour {
		t.Errorf("%+v", c)
	}
	if c.KeyRotateAfter != 90*24*time.Hour {
		t.Errorf("key rotate after = %s", c.KeyRotateAfter)
	}
	if !slices.Equal(c.DNSReferenceZones, []string{"ref.example.org", "probe.example.net"}) {
		t.Errorf("dns reference zones = %q", c.DNSReferenceZones)
	}
	if len(c.ControllerKeys) != 1 || c.ControllerKeys[0] != key {
		t.Errorf("controller keys = %v", c.ControllerKeys)
	}
	if len(c.ReleaseKeys) != 1 || c.ReleaseKeys[0] != key || strings.Join(c.UpdateHosts, ",") != "downloads.example.org,github.com" || !c.AllowDowngrade {
		t.Errorf("update settings: keys %v hosts %v downgrade %v", c.ReleaseKeys, c.UpdateHosts, c.AllowDowngrade)
	}
	l := c.Limits
	if l.MaxConcurrent != 8 || l.MaxRequestsPerSec != 4 || l.MaxTrafficMBHour != 10 || l.MaxTrafficMBDay != 100 ||
		l.MaxTrafficMBMonth != 1000 || l.MaxQueueResults != 500 {
		t.Errorf("limits = %+v", l)
	}
	if len(l.AllowedTypes) != 3 || l.AllowedTypes[1] != protocol.TypeTCP {
		t.Errorf("allowed types = %v", l.AllowedTypes)
	}
	if strings.Join(l.AllowedCategories, ",") != "dns_resolver,cdn" || strings.Join(l.DeniedCategories, ",") != "service" {
		t.Errorf("categories = %v / %v", l.AllowedCategories, l.DeniedCategories)
	}
	if !l.AllowNodeToNode || !l.AllowThroughput || l.PublicVisibility != "hidden" {
		t.Errorf("limits = %+v", l)
	}
	if l.ThroughputMBDay != 300 || c.ThroughputMaxTestMB != 50 || c.Metered != "no" ||
		!slices.Equal(c.ThroughputHosts, []string{"speed.example.org", ".netpulse.example"}) {
		t.Errorf("throughput: day %d test %d metered %q hosts %q", l.ThroughputMBDay, c.ThroughputMaxTestMB, c.Metered, c.ThroughputHosts)
	}
	if len(c.AllowPrivate) != 2 || !c.AllowLoopback || strings.Join(l.PolicyOverrides, ",") != "127.0.0.0/8,fd00::/8" {
		t.Errorf("private cidrs = %v, reported %v", c.AllowPrivate, l.PolicyOverrides)
	}
	if got := c.UserAgent("1.2.3"); got != "NetPulse-Agent/1.2.3 (+https://example.org/about)" {
		t.Errorf("user agent = %q", got)
	}
}

func TestAudienceAndUserAgent(t *testing.T) {
	cases := map[string]string{
		"https://np.example.org":       "np.example.org",
		"https://NP.Example.org:443":   "np.example.org",
		"https://np.example.org:8443":  "np.example.org:8443",
		"https://[2001:db8::1]":        "[2001:db8::1]",
		"https://[2001:db8::1]:8443/x": "[2001:db8::1]:8443",
	}
	for in, want := range cases {
		c, err := Load(Input{File: writeFile(t, ""), Environ: []string{"NETPULSE_CONTROLLER=" + in}})
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if got := c.Audience(); got != want {
			t.Errorf("Audience(%s) = %q, want %q", in, got, want)
		}
	}
	c, _ := Load(Input{File: writeFile(t, ""), Environ: []string{"NETPULSE_CONTROLLER=http://127.0.0.1:80", "NETPULSE_ALLOW_INSECURE_CONTROLLER=1"}})
	if c.Audience() != "127.0.0.1" {
		t.Errorf("default http port must be dropped: %q", c.Audience())
	}
	if got := c.UserAgent("dev"); got != "NetPulse-Agent/dev (+http://127.0.0.1:80/about/measurements)" {
		t.Errorf("user agent = %q", got)
	}
	empty, _ := Load(Input{File: writeFile(t, "")})
	if empty.Audience() != "" || empty.UserAgent("dev") != "NetPulse-Agent/dev" {
		t.Errorf("without controller: %q %q", empty.Audience(), empty.UserAgent("dev"))
	}
}

// The built-in node of the server stack connects to http://server:8081 and
// signs its proofs for the public agent host.
func TestControllerAudience(t *testing.T) {
	cases := map[string]string{
		"https://Agents.Example.org":       "agents.example.org",
		"https://agents.example.org/":      "agents.example.org",
		"https://agents.example.org:443":   "agents.example.org",
		"https://agents.example.org:8443":  "agents.example.org:8443",
		"http://agents.example.org:80":     "agents.example.org",
		"agents.example.org":               "agents.example.org",
		"agents.example.org:8443":          "agents.example.org:8443",
		"https://[2001:db8::1]:8443":       "[2001:db8::1]:8443",
		"https://agents.example.org:443//": "agents.example.org",
	}
	for in, want := range cases {
		c, err := Load(Input{File: writeFile(t, ""), Environ: []string{
			"NETPULSE_CONTROLLER=http://server:8081", "NETPULSE_ALLOW_INSECURE_CONTROLLER=1", "NETPULSE_CONTROLLER_AUDIENCE=" + in,
		}})
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if got := c.Audience(); got != want {
			t.Errorf("audience %s = %q, want %q", in, got, want)
		}
		if c.Controller.Host != "server:8081" {
			t.Errorf("the audience changed the controller URL: %s", c.Controller)
		}
	}
	for _, bad := range []string{"ftp://agents.example.org", "https://agents.example.org/agent", "https://u:p@agents.example.org",
		"https://agents.example.org?x=1", "https://", "://"} {
		if _, err := Load(Input{File: writeFile(t, ""), Environ: []string{"NETPULSE_CONTROLLER_AUDIENCE=" + bad}}); err == nil {
			t.Errorf("audience %q was accepted", bad)
		}
	}
}

func TestInvalidValues(t *testing.T) {
	cases := []string{
		"NETPULSE_CONTROLLER=http://np.example.org", // http without the override
		"NETPULSE_CONTROLLER=ftp://np.example.org",
		"NETPULSE_CONTROLLER=https://user:pw@np.example.org",
		"NETPULSE_CONTROLLER=https://np.example.org/?x=1",
		"NETPULSE_CONTROLLER=np.example.org",
		"NETPULSE_CONTROLLER=https://",
		"NETPULSE_ALLOW_INSECURE_CONTROLLER=maybe",
		"NETPULSE_PROFILE=turbo",
		"NETPULSE_CHANNEL=nightly",
		"NETPULSE_AUTO_UPDATE=2",
		"NETPULSE_RELEASE_KEY=AAAA",
		"NETPULSE_UPDATE_HOSTS=https://github.com",
		"NETPULSE_UPDATE_HOSTS=a b/c",
		"NETPULSE_ALLOW_DOWNGRADE=sometimes",
		"NETPULSE_CONTROLLER_KEY=not-base64",
		"NETPULSE_CONTROLLER_KEY=AAAA",
		"NETPULSE_MAX_CONCURRENT=-1",
		"NETPULSE_MAX_CONCURRENT=many",
		"NETPULSE_MAX_RPS=fast",
		"NETPULSE_MAX_RPS=-2",
		"NETPULSE_MAX_TRAFFIC_MB_DAY=1.5",
		"NETPULSE_ALLOWED_TYPES=ping,shell",
		"NETPULSE_PUBLIC_VISIBILITY=public",
		"NETPULSE_ALLOW_PRIVATE_CIDRS=0.0.0.0/0",
		"NETPULSE_ALLOW_PRIVATE_CIDRS=::/0",
		"NETPULSE_ALLOW_PRIVATE_CIDRS=10.0.0.0/8,nonsense",
		"NETPULSE_ALLOW_PRIVATE_CIDRS=127.0.0.0/8", // loopback needs NETPULSE_ALLOW_LOOPBACK as well
		"NETPULSE_ALLOW_PRIVATE_CIDRS=127.0.0.1",
		"NETPULSE_ALLOW_PRIVATE_CIDRS=::1",
		"NETPULSE_ALLOW_PRIVATE_CIDRS=::/8",
		"NETPULSE_ALLOW_LOOPBACK=perhaps",
		"NETPULSE_INFO_URL=javascript:alert(1)",
		"NETPULSE_LOG_LEVEL=loud",
		"NETPULSE_LOG_FORMAT=xml",
		"NETPULSE_MAX_CLOCK_OFFSET=10",
		"NETPULSE_MAX_CLOCK_OFFSET=30s",
		"NETPULSE_MAX_CLOCK_OFFSET=720h",
		"NETPULSE_MAX_CLOCK_OFFSET=-1h",
		"NETPULSE_KEY_ROTATE_AFTER=12h",
		"NETPULSE_KEY_ROTATE_AFTER=0d",
		"NETPULSE_KEY_ROTATE_AFTER=-5d",
		"NETPULSE_KEY_ROTATE_AFTER=5000d",
		"NETPULSE_KEY_ROTATE_AFTER=99999999999d",
		"NETPULSE_KEY_ROTATE_AFTER=quarterly",
		"NETPULSE_DNS_REFERENCE_ZONES=.",   // the root
		"NETPULSE_DNS_REFERENCE_ZONES=org", // a top level domain
		"NETPULSE_DNS_REFERENCE_ZONES=ref.example.org,bad name.example",
		"NETPULSE_DNS_REFERENCE_ZONES=ref..example.org",
		"NETPULSE_ENROLLMENT_TOKEN=" + strings.Repeat("x", 600),
		"NETPULSE_THROUGHPUT_MB_DAY=20481",
		"NETPULSE_THROUGHPUT_MB_DAY=-1",
		"NETPULSE_THROUGHPUT_MAX_TEST_MB=201",
		"NETPULSE_THROUGHPUT_HOSTS=org",
		"NETPULSE_THROUGHPUT_HOSTS=https://speed.example.org/",
		"NETPULSE_METERED=sometimes",
	}
	for _, kv := range cases {
		if c, err := Load(Input{File: writeFile(t, ""), Environ: []string{kv}}); err == nil {
			t.Errorf("%s accepted: %+v", kv[:min(len(kv), 60)], c)
		} else if strings.Contains(kv, "ENROLLMENT_TOKEN") && strings.Contains(err.Error(), "xxxx") {
			t.Errorf("the error message leaks the token: %v", err)
		}
	}
	if _, err := Load(Input{File: writeFile(t, ""), Flags: map[string]string{"NO_SUCH_KEY": "1"}}); err == nil {
		t.Error("unknown flag key accepted")
	}
}

func TestLoopbackNeedsItsOwnSwitch(t *testing.T) {
	env := []string{"NETPULSE_ALLOW_PRIVATE_CIDRS=127.0.0.0/8,::1,10.0.0.0/8", "NETPULSE_ALLOW_LOOPBACK=1"}
	c, err := Load(Input{File: writeFile(t, ""), Environ: env})
	if err != nil || !c.AllowLoopback || len(c.AllowPrivate) != 3 {
		t.Fatalf("%+v %v", c, err)
	}
	// Without the switch a private network alone is fine.
	c, err = Load(Input{File: writeFile(t, ""), Environ: []string{"NETPULSE_ALLOW_PRIVATE_CIDRS=10.0.0.0/8"}})
	if err != nil || c.AllowLoopback || len(c.AllowPrivate) != 1 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestInsecureControllerNeedsOptIn(t *testing.T) {
	env := []string{"NETPULSE_CONTROLLER=http://127.0.0.1:9999", "NETPULSE_ALLOW_INSECURE_CONTROLLER=1"}
	c, err := Load(Input{File: writeFile(t, ""), Environ: env})
	if err != nil || c.Controller.Scheme != "http" || !c.AllowInsecureController {
		t.Fatalf("%+v %v", c, err)
	}
}

// TestEnrollmentTokenFile: the token can come from a file, so it appears
// neither in the configuration nor on a command line. The agent deletes the
// file after enrolling, so a missing file is no error.
func TestEnrollmentTokenFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "enrollment-token")
	if err := os.WriteFile(path, []byte("  tok_file.1  \nsecond line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(Input{File: writeFile(t, "NETPULSE_ENROLLMENT_TOKEN_FILE="+path+"\n")})
	if err != nil || c.EnrollmentToken != "tok_file.1" || c.EnrollmentTokenFile != path {
		t.Fatalf("token %q from %q: %v", c.EnrollmentToken, c.EnrollmentTokenFile, err)
	}
	c, err = Load(Input{File: writeFile(t, "NETPULSE_ENROLLMENT_TOKEN_FILE="+filepath.Join(dir, "used-up")+"\n")})
	if err != nil || c.EnrollmentToken != "" {
		t.Fatalf("missing file: token %q, %v", c.EnrollmentToken, err)
	}
	if _, err := Load(Input{File: writeFile(t, "NETPULSE_ENROLLMENT_TOKEN=a\nNETPULSE_ENROLLMENT_TOKEN_FILE="+path+"\n")}); err == nil {
		t.Fatal("token and token file accepted together")
	}
	long := filepath.Join(dir, "long")
	if err := os.WriteFile(long, []byte(strings.Repeat("x", 600)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(Input{File: writeFile(t, "NETPULSE_ENROLLMENT_TOKEN_FILE="+long+"\n")}); err == nil || strings.Contains(err.Error(), "xxxx") {
		t.Fatalf("long token file: %v", err)
	}
}

func TestParseFileErrors(t *testing.T) {
	for name, content := range map[string]string{
		"unknown key":    "NETPULSE_CONTROLER=https://typo.example.org\n",
		"foreign key":    "PATH=/usr/bin\n",
		"no equals sign": "NETPULSE_PROFILE\n",
		"empty key":      "=value\n",
	} {
		if _, err := Load(Input{File: writeFile(t, content)}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	vals, err := ParseFile(writeFile(t, "\n  # only comments\n\nNETPULSE_INFO_URL=https://example.org/?a=b\n"))
	if err != nil || vals["INFO_URL"] != "https://example.org/?a=b" {
		t.Errorf("value containing '=': %v %v", vals, err)
	}
	// Written by Windows PowerShell 5.1 or an older Notepad: byte order mark
	// and CRLF line ends.
	vals, err = ParseFile(writeFile(t, "\ufeffNETPULSE_PROFILE=minimal\r\nNETPULSE_STATE_DIR=C:\\ProgramData\\NetPulse\\state\r\n"))
	if err != nil || vals["PROFILE"] != "minimal" || vals["STATE_DIR"] != `C:\ProgramData\NetPulse\state` {
		t.Errorf("file with byte order mark and CRLF: %v %v", vals, err)
	}
	if _, err := ParseFile(writeFile(t, "NETPULSE_PROFILE=minimal\n\ufeffNETPULSE_CHANNEL=beta\n")); err == nil {
		t.Error("a byte order mark after the first line was accepted")
	}
}

func TestWindowsDefaults(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows paths")
	}
	t.Setenv("ProgramData", `D:\Data`)
	if got := WindowsDataDir(); got != `D:\Data\NetPulse` {
		t.Errorf("WindowsDataDir = %q", got)
	}
	if got := DefaultStateDir(); got != `D:\Data\NetPulse\state` {
		t.Errorf("DefaultStateDir = %q", got)
	}
	if got := defaultFile(); got != `D:\Data\NetPulse\agent.conf` {
		t.Errorf("defaultFile = %q", got)
	}
	t.Setenv("ProgramData", `relative`)
	if got := WindowsDataDir(); got != `C:\ProgramData\NetPulse` {
		t.Errorf("WindowsDataDir with a relative ProgramData = %q", got)
	}
}

func TestKeysAreConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range Keys {
		if seen[k.Name] || k.Help == "" || k.Name != strings.ToUpper(k.Name) {
			t.Errorf("key %q is duplicated, undocumented or not upper case", k.Name)
		}
		seen[k.Name] = true
		if k.Env() != "NETPULSE_"+k.Name || strings.ContainsAny(k.Flag(), "_ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			t.Errorf("key %q: env %q flag %q", k.Name, k.Env(), k.Flag())
		}
	}
	// Every key must be accepted by Load when set to its empty value.
	for _, k := range Keys {
		if _, err := Load(Input{File: writeFile(t, ""), Environ: []string{k.Env() + "="}}); err != nil {
			t.Errorf("empty %s: %v", k.Env(), err)
		}
	}
	for _, name := range []string{"ENROLLMENT_TOKEN"} {
		for _, k := range Keys {
			if k.Name == name && !k.Secret {
				t.Errorf("%s must be marked secret", name)
			}
		}
	}
}
