// Package config reads the agent configuration. Sources, in rising priority:
// an env-style file (KEY=value), environment variables, command line flags.
// Every key has the prefix NETPULSE_; the matching flag is the key without
// the prefix, in lower case with dashes (NETPULSE_STATE_DIR, --state-dir).
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Prefix of every configuration key.
const Prefix = "NETPULSE_"

// Bounds of NETPULSE_MAX_CLOCK_OFFSET. Below a minute the offset could not
// even cover the controller's replay window; above a day the host's clock is
// broken and must be fixed instead.
const (
	MinClockOffset = time.Minute
	MaxClockOffset = 24 * time.Hour
)

// Bounds of NETPULSE_KEY_ROTATE_AFTER. The controller accepts one rotation
// an hour; a key younger than a day gains nothing from being replaced.
const (
	MinKeyRotateAfter = 24 * time.Hour
	MaxKeyRotateAfter = 10 * 365 * 24 * time.Hour
)

// DefaultFile is read when it exists and no other file was named:
// /etc/netpulse/agent.conf, on Windows %ProgramData%\NetPulse\agent.conf.
var DefaultFile = defaultFile()

func defaultFile() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(WindowsDataDir(), "agent.conf")
	}
	return "/etc/netpulse/agent.conf"
}

// WindowsDataDir is %ProgramData%\NetPulse, the directory of configuration,
// state and logs on Windows.
func WindowsDataDir() string {
	pd := os.Getenv("ProgramData")
	if pd == "" || !filepath.IsAbs(pd) {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "NetPulse")
}

// Key documents one configuration key.
type Key struct {
	Name string // without prefix, e.g. STATE_DIR
	Help string
	// Secret values are never printed.
	Secret bool
}

// Flag returns the command line flag of the key, e.g. state-dir.
func (k Key) Flag() string { return strings.ToLower(strings.ReplaceAll(k.Name, "_", "-")) }

// Env returns the environment variable of the key.
func (k Key) Env() string { return Prefix + k.Name }

// Keys lists every configuration key.
var Keys = []Key{
	{Name: "CONTROLLER", Help: "controller base URL (https)"},
	{Name: "ALLOW_INSECURE_CONTROLLER", Help: "accept an http controller URL: for local tests and the node built into the server stack (0/1)"},
	{Name: "CONTROLLER_AUDIENCE", Help: "public URL or host of the controller signed into enrollment proofs, when the agent reaches it under another address (default: host of the controller URL)"},
	{Name: "ENROLLMENT_TOKEN", Help: "binds the node to an organization or private infrastructure", Secret: true},
	{Name: "ENROLLMENT_TOKEN_FILE", Help: "file holding the enrollment token instead; the agent deletes it after the first enrollment, a missing file means no token"},
	{Name: "STATE_DIR", Help: "directory for the node key, state, plan cache and result queue"},
	{Name: "PROFILE", Help: "minimal, balanced, high_performance, anchor or custom"},
	{Name: "CHANNEL", Help: "release channel: stable, beta or canary"},
	{Name: "AUTO_UPDATE", Help: "install signed releases the controller offers, Linux under systemd only (0/1, default 0)"},
	{Name: "RELEASE_KEY", Help: "release public key(s), base64, comma separated, in addition to the key(s) built in"},
	{Name: "UPDATE_HOSTS", Help: "hosts releases may be downloaded from, comma separated (default: the controller host and the hosts built in)"},
	{Name: "ALLOW_DOWNGRADE", Help: "let automatic update install a version lower than the running one (0/1)"},
	{Name: "CONTROLLER_KEY", Help: "pinned controller public key(s), base64, comma separated"},
	{Name: "KEY_ROTATE_AFTER", Help: "replace the node key automatically when it is this old, e.g. 90d or 2160h (default: never, at least 1d)"},
	{Name: "MAX_CONCURRENT", Help: "most measurements running at once"},
	{Name: "MAX_RPS", Help: "most measurement starts per second"},
	{Name: "MAX_TRAFFIC_MB_HOUR", Help: "traffic budget per hour in MB"},
	{Name: "MAX_TRAFFIC_MB_DAY", Help: "traffic budget per day in MB"},
	{Name: "MAX_TRAFFIC_MB_MONTH", Help: "traffic budget per month in MB"},
	{Name: "MAX_QUEUE", Help: "most results buffered while the controller is unreachable"},
	{Name: "ALLOWED_TYPES", Help: "measurement types this node runs, comma separated (default: all)"},
	{Name: "ALLOWED_CATEGORIES", Help: "target categories this node measures, comma separated (default: all)"},
	{Name: "DENIED_CATEGORIES", Help: "target categories this node never measures, comma separated"},
	{Name: "ALLOW_NODE_TO_NODE", Help: "take part in node-to-node measurements (0/1)"},
	{Name: "ALLOW_THROUGHPUT", Help: "allow bandwidth measurements against NetPulse throughput endpoints (0/1, default 0)"},
	{Name: "THROUGHPUT_MB_DAY", Help: "daily budget of throughput tests in MiB (default 100, anchor profile 2048, at most 20480)"},
	{Name: "THROUGHPUT_MAX_TEST_MB", Help: "most MiB one throughput test moves (default 25, at most 200)"},
	{Name: "THROUGHPUT_HOSTS", Help: "throughput endpoints this node may test against, host names or suffixes such as .example.org, comma separated (default: those the plan lists)"},
	{Name: "METERED", Help: "auto (default), 0 or 1: whether this network is metered; auto detects mobile links on Linux and metered connections on Windows and refuses where it cannot tell"},
	{Name: "PUBLIC_VISIBILITY", Help: "aggregate (default) or hidden"},
	{Name: "ALLOW_PRIVATE_CIDRS", Help: "CIDRs exempt from the address policy, for private measurement networks and tests"},
	{Name: "ALLOW_LOOPBACK", Help: "let ALLOW_PRIVATE_CIDRS open loopback addresses, the host itself; for tests only (0/1)"},
	{Name: "PAUSED", Help: "start paused: heartbeat only, no measurements (0/1)"},
	{Name: "DNS_REFERENCE_ZONES", Help: "zones whose name servers DNS measurements may ask with a random label in front of the name (cache busting), comma separated (default: none, off)"},
	{Name: "MAX_CLOCK_OFFSET", Help: "largest correction of the system clock taken from the controller, e.g. 10m (default 10m, at most 24h)"},
	{Name: "INFO_URL", Help: "URL named in the User-Agent of HTTP measurements"},
	{Name: "LOG_LEVEL", Help: "debug, info, warn or error"},
	{Name: "LOG_FORMAT", Help: "json or text"},
}

var (
	loopback4 = netip.MustParsePrefix("127.0.0.0/8")
	loopback6 = netip.MustParseAddr("::1")
)

func known(name string) bool {
	return slices.ContainsFunc(Keys, func(k Key) bool { return k.Name == name })
}

// Config is the validated configuration.
type Config struct {
	Controller              *url.URL // nil when not configured
	AllowInsecureController bool
	EnrollmentToken         string
	StateDir                string
	Profile                 protocol.Profile
	Channel                 string
	AutoUpdate              bool
	// ReleaseKeys are the configured release keys (base64). The keys built
	// into the binary are added by the caller.
	ReleaseKeys []string
	// UpdateHosts are lower case host names. Empty: the default list.
	UpdateHosts    []string
	AllowDowngrade bool
	ControllerKeys []string
	Limits         protocol.LocalLimits
	AllowPrivate   []netip.Prefix
	AllowLoopback  bool
	Paused         bool
	InfoURL        string
	LogLevel       slog.Level
	LogFormat      string

	// EnrollmentTokenFile is the file the token was read from, empty if
	// it came from NETPULSE_ENROLLMENT_TOKEN.
	EnrollmentTokenFile string

	// ControllerAudience replaces the host of Controller in the enrollment
	// and key rotation proofs (NETPULSE_CONTROLLER_AUDIENCE). Empty: the
	// host of Controller.
	ControllerAudience string

	// MaxClockOffset bounds the offset to the controller's clock. Zero
	// selects the agent's default.
	MaxClockOffset time.Duration

	// KeyRotateAfter is the age at which the node key is replaced
	// automatically. Zero: never.
	KeyRotateAfter time.Duration

	// DNSReferenceZones are the zones in which a DNS measurement may put a
	// random label in front of the query name. Lower case, without dots at
	// either end.
	DNSReferenceZones []string

	// ThroughputMaxTestMB caps one throughput test, 0 for the default.
	// ThroughputHosts narrows the far ends of the plan: lower case host
	// names, suffixes with a leading dot. Metered is limits.MeteredAuto,
	// MeteredNo or MeteredYes. The daily budget is Limits.ThroughputMBDay.
	ThroughputMaxTestMB int
	ThroughputHosts     []string
	Metered             string

	// File is the configuration file that was read, empty if none.
	File string
	// Source names where each set key came from: file, env or flag.
	Source map[string]string
}

// DefaultStateDir returns the state directory used when none is configured:
// /var/lib/netpulse, on Windows %ProgramData%\NetPulse\state. On Windows the
// state has a directory of its own, because the service may write there and
// must not be able to replace the configuration next to it.
func DefaultStateDir() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(WindowsDataDir(), "state")
	}
	return "/var/lib/netpulse"
}

// Input holds the raw sources of a configuration.
type Input struct {
	// Flags maps key names without prefix to values given on the command
	// line.
	Flags map[string]string
	// Environ is os.Environ().
	Environ []string
	// File is the path of the configuration file. Empty selects
	// DefaultFile, which may be absent; a file named here must exist.
	File string
}

// ParseFile parses an env-style file: one KEY=value per line, '#' comments,
// optional "export " prefix, optional single or double quotes around the
// value. Keys must carry the NETPULSE_ prefix and be known.
func ParseFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	for line := 1; sc.Scan(); line++ {
		text := sc.Text()
		if line == 1 {
			// Editors on Windows may start the file with a byte order mark.
			text = strings.TrimPrefix(text, "\ufeff")
		}
		text = strings.TrimSpace(text)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		text = strings.TrimSpace(strings.TrimPrefix(text, "export "))
		k, v, ok := strings.Cut(text, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" {
			return nil, fmt.Errorf("%s:%d: expected KEY=value", path, line)
		}
		name, hasPrefix := strings.CutPrefix(k, Prefix)
		if !hasPrefix || !known(name) {
			return nil, fmt.Errorf("%s:%d: unknown key %s", path, line, k)
		}
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		out[name] = v
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "", "0", "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("not a boolean: %q", s)
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if f != "" && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// Load merges the sources and validates every value. It does not require a
// controller URL: commands that only read local state work without one. Use
// RequireController where the network is needed.
func Load(in Input) (*Config, error) {
	values := map[string]string{}
	source := map[string]string{}
	c := &Config{Source: source}

	path, explicit := in.File, in.File != ""
	if !explicit {
		path = DefaultFile
	}
	fileValues, err := ParseFile(path)
	switch {
	case err == nil:
		c.File = path
		for k, v := range fileValues {
			values[k], source[k] = v, "file"
		}
	case errors.Is(err, os.ErrNotExist) && !explicit:
		// The default file is optional.
	default:
		return nil, fmt.Errorf("config file: %w", err)
	}
	for _, kv := range in.Environ {
		k, v, ok := strings.Cut(kv, "=")
		name, hasPrefix := strings.CutPrefix(k, Prefix)
		// Unknown NETPULSE_ variables are left alone: the server shares
		// the prefix and may run on the same host.
		if ok && hasPrefix && known(name) {
			values[name], source[name] = v, "env"
		}
	}
	for name, v := range in.Flags {
		if !known(name) {
			return nil, fmt.Errorf("unknown flag for key %s", name)
		}
		values[name], source[name] = v, "flag"
	}

	fail := func(name string, err error) (*Config, error) {
		return nil, fmt.Errorf("%s%s: %w", Prefix, name, err)
	}
	boolean := func(name string, dst *bool) error {
		v, err := parseBool(values[name])
		if err != nil {
			return fmt.Errorf("%s%s: %w", Prefix, name, err)
		}
		*dst = v
		return nil
	}
	integer := func(name string, dst *int) error {
		s := strings.TrimSpace(values[name])
		if s == "" {
			return nil
		}
		v, err := strconv.Atoi(s)
		if err != nil || v < 0 {
			return fmt.Errorf("%s%s: not a non-negative integer: %q", Prefix, name, s)
		}
		*dst = v
		return nil
	}

	if err := boolean("ALLOW_INSECURE_CONTROLLER", &c.AllowInsecureController); err != nil {
		return nil, err
	}
	if raw := strings.TrimSpace(values["CONTROLLER"]); raw != "" {
		u, err := parseController(raw, c.AllowInsecureController)
		if err != nil {
			return fail("CONTROLLER", err)
		}
		c.Controller = u
	}
	if raw := strings.TrimSpace(values["CONTROLLER_AUDIENCE"]); raw != "" {
		aud, err := parseAudience(raw)
		if err != nil {
			return fail("CONTROLLER_AUDIENCE", err)
		}
		c.ControllerAudience = aud
	}
	c.EnrollmentToken = strings.TrimSpace(values["ENROLLMENT_TOKEN"])
	if len(c.EnrollmentToken) > 512 {
		return fail("ENROLLMENT_TOKEN", errors.New("longer than 512 characters"))
	}
	if path := strings.TrimSpace(values["ENROLLMENT_TOKEN_FILE"]); path != "" {
		if c.EnrollmentToken != "" {
			return fail("ENROLLMENT_TOKEN_FILE", errors.New("set either NETPULSE_ENROLLMENT_TOKEN or NETPULSE_ENROLLMENT_TOKEN_FILE"))
		}
		token, err := readTokenFile(path)
		if err != nil {
			return fail("ENROLLMENT_TOKEN_FILE", err)
		}
		c.EnrollmentToken, c.EnrollmentTokenFile = token, path
	}
	c.StateDir = strings.TrimSpace(values["STATE_DIR"])
	if c.StateDir == "" {
		c.StateDir = DefaultStateDir()
	}

	c.Profile = protocol.Profile(strings.ToLower(strings.TrimSpace(values["PROFILE"])))
	switch c.Profile {
	case "":
		c.Profile = protocol.ProfileBalanced
	case protocol.ProfileMinimal, protocol.ProfileBalanced, protocol.ProfileHighPerformance,
		protocol.ProfileAnchor, protocol.ProfileCustom:
	default:
		return fail("PROFILE", fmt.Errorf("unknown profile %q", c.Profile))
	}
	c.Channel = strings.ToLower(strings.TrimSpace(values["CHANNEL"]))
	switch c.Channel {
	case "":
		c.Channel = "stable"
	case "stable", "beta", "canary":
	default:
		return fail("CHANNEL", fmt.Errorf("unknown channel %q", c.Channel))
	}
	if err := boolean("AUTO_UPDATE", &c.AutoUpdate); err != nil {
		return nil, err
	}
	for _, k := range splitList(values["RELEASE_KEY"]) {
		if _, err := protocol.DecodePublicKey(k); err != nil {
			return fail("RELEASE_KEY", errors.New("not a base64 Ed25519 public key"))
		}
		c.ReleaseKeys = append(c.ReleaseKeys, k)
	}
	for _, h := range splitList(strings.ToLower(values["UPDATE_HOSTS"])) {
		if !netguard.ValidHostname(h) {
			return fail("UPDATE_HOSTS", fmt.Errorf("%q is not a host name", h))
		}
		c.UpdateHosts = append(c.UpdateHosts, h)
	}
	if err := boolean("ALLOW_DOWNGRADE", &c.AllowDowngrade); err != nil {
		return nil, err
	}
	for _, k := range splitList(values["CONTROLLER_KEY"]) {
		if _, err := protocol.DecodePublicKey(k); err != nil {
			return fail("CONTROLLER_KEY", errors.New("not a base64 Ed25519 public key"))
		}
		c.ControllerKeys = append(c.ControllerKeys, k)
	}

	l := &c.Limits
	for name, dst := range map[string]*int{
		"MAX_CONCURRENT": &l.MaxConcurrent, "MAX_TRAFFIC_MB_HOUR": &l.MaxTrafficMBHour,
		"MAX_TRAFFIC_MB_DAY": &l.MaxTrafficMBDay, "MAX_TRAFFIC_MB_MONTH": &l.MaxTrafficMBMonth,
		"MAX_QUEUE": &l.MaxQueueResults,
	} {
		if err := integer(name, dst); err != nil {
			return nil, err
		}
	}
	if s := strings.TrimSpace(values["MAX_RPS"]); s != "" {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v < 0 || v > 100000 {
			return fail("MAX_RPS", fmt.Errorf("not a rate: %q", s))
		}
		l.MaxRequestsPerSec = v
	}
	for _, t := range splitList(strings.ToLower(values["ALLOWED_TYPES"])) {
		mt := protocol.MeasurementType(t)
		if !slices.Contains(protocol.AllTypes, mt) {
			return fail("ALLOWED_TYPES", fmt.Errorf("unknown measurement type %q", t))
		}
		l.AllowedTypes = append(l.AllowedTypes, mt)
	}
	l.AllowedCategories = splitList(strings.ToLower(values["ALLOWED_CATEGORIES"]))
	l.DeniedCategories = splitList(strings.ToLower(values["DENIED_CATEGORIES"]))
	if err := boolean("ALLOW_NODE_TO_NODE", &l.AllowNodeToNode); err != nil {
		return nil, err
	}
	if err := boolean("ALLOW_THROUGHPUT", &l.AllowThroughput); err != nil {
		return nil, err
	}
	if err := integer("THROUGHPUT_MB_DAY", &l.ThroughputMBDay); err != nil {
		return nil, err
	}
	if l.ThroughputMBDay > limits.ThroughputDayCeilingMB {
		return fail("THROUGHPUT_MB_DAY", fmt.Errorf("at most %d, not %d", limits.ThroughputDayCeilingMB, l.ThroughputMBDay))
	}
	if err := integer("THROUGHPUT_MAX_TEST_MB", &c.ThroughputMaxTestMB); err != nil {
		return nil, err
	}
	if c.ThroughputMaxTestMB > protocol.ThroughputMaxBytes>>20 {
		return fail("THROUGHPUT_MAX_TEST_MB", fmt.Errorf("at most %d, not %d", protocol.ThroughputMaxBytes>>20, c.ThroughputMaxTestMB))
	}
	for _, h := range splitList(strings.ToLower(values["THROUGHPUT_HOSTS"])) {
		h = strings.TrimSuffix(h, ".")
		name := strings.TrimPrefix(h, ".")
		if !netguard.ValidHostname(name) || !strings.Contains(name, ".") {
			return fail("THROUGHPUT_HOSTS", fmt.Errorf("%q is not a host name or a suffix with at least two labels", h))
		}
		c.ThroughputHosts = append(c.ThroughputHosts, h)
	}
	switch strings.ToLower(strings.TrimSpace(values["METERED"])) {
	case "", "auto":
		c.Metered = limits.MeteredAuto
	case "0", "no", "false", "off":
		c.Metered = limits.MeteredNo
	case "1", "yes", "true", "on":
		c.Metered = limits.MeteredYes
	default:
		return fail("METERED", fmt.Errorf("must be auto, 0 or 1, not %q", values["METERED"]))
	}
	l.PublicVisibility = strings.ToLower(strings.TrimSpace(values["PUBLIC_VISIBILITY"]))
	switch l.PublicVisibility {
	case "", "aggregate", "hidden":
	default:
		return fail("PUBLIC_VISIBILITY", fmt.Errorf("must be aggregate or hidden, not %q", l.PublicVisibility))
	}

	c.AllowPrivate, err = netguard.ParseAllowPrivate(values["ALLOW_PRIVATE_CIDRS"])
	if err != nil {
		return fail("ALLOW_PRIVATE_CIDRS", err)
	}
	if err := boolean("ALLOW_LOOPBACK", &c.AllowLoopback); err != nil {
		return nil, err
	}
	for _, p := range c.AllowPrivate {
		if !c.AllowLoopback && (p.Overlaps(loopback4) || p.Contains(loopback6)) {
			return fail("ALLOW_PRIVATE_CIDRS", fmt.Errorf("%s covers loopback addresses, which also needs NETPULSE_ALLOW_LOOPBACK=1", p))
		}
		l.PolicyOverrides = append(l.PolicyOverrides, p.String())
	}
	if err := boolean("PAUSED", &c.Paused); err != nil {
		return nil, err
	}
	if s := strings.TrimSpace(values["MAX_CLOCK_OFFSET"]); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d < MinClockOffset || d > MaxClockOffset {
			return fail("MAX_CLOCK_OFFSET", fmt.Errorf("must be a duration between %s and %s, not %q", MinClockOffset, MaxClockOffset, s))
		}
		c.MaxClockOffset = d
	}
	if s := strings.TrimSpace(values["KEY_ROTATE_AFTER"]); s != "" {
		d, err := parseAge(s)
		if err != nil || d < MinKeyRotateAfter || d > MaxKeyRotateAfter {
			return fail("KEY_ROTATE_AFTER", fmt.Errorf("must be a duration between 1d and 3650d, such as 90d or 2160h, not %q", s))
		}
		c.KeyRotateAfter = d
	}
	for _, z := range splitList(strings.ToLower(values["DNS_REFERENCE_ZONES"])) {
		z = strings.Trim(z, ".")
		if !referenceZone(z) {
			return fail("DNS_REFERENCE_ZONES", fmt.Errorf("%q is not a DNS name with at least two labels", z))
		}
		c.DNSReferenceZones = append(c.DNSReferenceZones, z)
	}
	if raw := strings.TrimSpace(values["INFO_URL"]); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
			return fail("INFO_URL", errors.New("not an http(s) URL"))
		}
		c.InfoURL = u.String()
	}

	switch strings.ToLower(strings.TrimSpace(values["LOG_LEVEL"])) {
	case "", "info":
		c.LogLevel = slog.LevelInfo
	case "debug":
		c.LogLevel = slog.LevelDebug
	case "warn", "warning":
		c.LogLevel = slog.LevelWarn
	case "error":
		c.LogLevel = slog.LevelError
	default:
		return fail("LOG_LEVEL", fmt.Errorf("unknown level %q", values["LOG_LEVEL"]))
	}
	c.LogFormat = strings.ToLower(strings.TrimSpace(values["LOG_FORMAT"]))
	switch c.LogFormat {
	case "":
		c.LogFormat = "json"
	case "json", "text":
	default:
		return fail("LOG_FORMAT", fmt.Errorf("must be json or text, not %q", c.LogFormat))
	}
	return c, nil
}

// parseController validates the controller base URL. https is required: the
// enrollment token, the pinned keys delivered at enrollment and every plan
// travel over this connection.
func parseController(raw string, allowInsecure bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("not a URL")
	}
	switch {
	case u.Host == "" || u.Hostname() == "":
		return nil, errors.New("URL has no host")
	case u.User != nil:
		return nil, errors.New("URL must not carry credentials")
	case u.RawQuery != "" || u.Fragment != "":
		return nil, errors.New("URL must not carry a query or fragment")
	case u.Scheme == "https":
	case u.Scheme == "http" && allowInsecure:
	case u.Scheme == "http":
		return nil, errors.New("https is required (http only with NETPULSE_ALLOW_INSECURE_CONTROLLER=1, for local tests)")
	default:
		return nil, fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

// RequireController returns an error when no controller is configured.
func (c *Config) RequireController() error {
	if c.Controller == nil {
		return errors.New(Prefix + "CONTROLLER is not set")
	}
	return nil
}

// Audience returns the controller host as it is signed into the enrollment
// proof: lower case, with the port only if it is not the scheme's default.
// NETPULSE_CONTROLLER_AUDIENCE replaces it.
func (c *Config) Audience() string {
	if c.ControllerAudience != "" {
		return c.ControllerAudience
	}
	return urlAudience(c.Controller)
}

// parseAudience reads NETPULSE_CONTROLLER_AUDIENCE: a URL such as
// https://agents.example.org (the controller's NETPULSE_AGENT_URL) or a host
// with an optional port. A bare host is taken as https.
func parseAudience(raw string) (string, error) {
	s := raw
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	switch {
	case err != nil:
		return "", errors.New("not a URL or host")
	case u.Scheme != "https" && u.Scheme != "http":
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	case u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "":
		return "", errors.New("must be a URL without path, query or credentials, or a host with an optional port")
	}
	u.Host = strings.ToLower(u.Host)
	return urlAudience(u), nil
}

func urlAudience(u *url.URL) string {
	if u == nil {
		return ""
	}
	port := u.Port()
	if port == "" || (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		host := u.Hostname()
		if strings.Contains(host, ":") {
			return "[" + host + "]"
		}
		return host
	}
	return u.Host
}

// UserAgent returns the User-Agent of HTTP measurements.
func (c *Config) UserAgent(version string) string {
	info := c.InfoURL
	if info == "" && c.Controller != nil {
		info = c.Controller.Scheme + "://" + c.Controller.Host + "/about/measurements"
	}
	if info == "" {
		return "NetPulse-Agent/" + version
	}
	return "NetPulse-Agent/" + version + " (+" + info + ")"
}

// referenceZone accepts a DNS name of at least two labels. The root and top
// level domains are refused: a random label below them loads name servers
// that nobody running a node operates.
func referenceZone(z string) bool {
	if len(z) > 200 {
		return false
	}
	labels := strings.Split(z, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := 0; i < len(l); i++ {
			ch := l[i]
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
				return false
			}
		}
	}
	return true
}

// readTokenFile returns the first line of the token file. A missing file is
// no token: the agent deletes the file after the first enrollment, while the
// configuration still names it.
func readTokenFile(path string) (string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 4096))
	token := ""
	if sc.Scan() {
		token = strings.TrimSpace(sc.Text())
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	if len(token) > 512 {
		return "", errors.New("the token is longer than 512 characters")
	}
	return token, nil
}

// parseAge reads a duration in days ("90d") or in the form of
// time.ParseDuration ("2160h").
func parseAge(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 || n > 100_000 {
			return 0, fmt.Errorf("invalid number of days %q", days)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}
