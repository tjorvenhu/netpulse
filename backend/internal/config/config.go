// Package config reads and validates the server configuration from
// NETPULSE_* environment variables. See .env.example for the full list.
package config

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Role is a part of the server that can be switched on per process.
type Role string

const (
	RoleAPI          Role = "api"
	RoleScheduler    Role = "scheduler"
	RoleIngest       Role = "ingest"
	RoleIntelligence Role = "intelligence"
	RoleRouting      Role = "routing"
	RoleDiscovery    Role = "discovery"
	RoleNotify       Role = "notify"
	// RoleThroughput serves the far end of throughput measurements
	// (docs/architecture/throughput.md). It moves volume, so it is never
	// part of "all" and has to be named.
	RoleThroughput Role = "throughput"
)

// AllRoles lists every role that "all" selects, in the order they are
// documented.
var AllRoles = []Role{RoleAPI, RoleScheduler, RoleIngest, RoleIntelligence, RoleRouting, RoleDiscovery, RoleNotify}

// OptInRoles are roles that only run when NETPULSE_ROLES names them.
var OptInRoles = []Role{RoleThroughput}

// Config is the validated configuration of one server process.
type Config struct {
	BrandName     string
	PublicURL     *url.URL
	AdminURL      *url.URL
	APIURL        *url.URL
	AgentURL      *url.URL
	AgentImage    string
	RepositoryURL string

	// InstanceSilentAfter: a server process without a health report for this
	// long is announced as a platform problem (observability/healthboard).
	InstanceSilentAfter time.Duration

	Listen string
	// AgentInternalListen is the address of the internal agent listener
	// (NETPULSE_AGENT_INTERNAL_LISTEN), empty when there is none. It serves
	// the agent routes only, for the node built into the server stack
	// (agentapi.API.InternalHandler). Never publish it on the host.
	AgentInternalListen string
	// AgentInternalPublicIP is the public address of this host as the
	// operator set it (NETPULSE_AGENT_INTERNAL_PUBLIC_IP). Invalid when not
	// set: the server asks RIPEstat (localnode.Egress).
	AgentInternalPublicIP netip.Addr
	// LocalNodeToken is the enrollment token of the built-in node
	// (NETPULSE_LOCAL_NODE_TOKEN). The server stores its hash at start
	// (localnode.EnsureToken). Empty: no built-in node.
	LocalNodeToken string

	DatabaseURL   string
	ClickHouseURL string
	NATSURL       string
	NATSPrefix    string
	DBMaxConns    int32

	SecretKey []byte
	// SecretKeyPrevious are former values of NETPULSE_SECRET_KEY
	// (NETPULSE_SECRET_KEY_PREVIOUS, comma separated). They only open values
	// sealed before a rotation, see docs/operations/secret-key-rotation.md.
	SecretKeyPrevious [][]byte
	// ReleaseKeys are the public Ed25519 release keys (NETPULSE_RELEASE_KEY,
	// comma separated). Agent releases are offered and accepted only with
	// artifacts signed by one of them.
	ReleaseKeys    []ed25519.PublicKey
	Roles          map[Role]bool
	TrustedProxies platform.TrustedProxies

	PublicEnrollment bool
	DemoMode         bool

	LogLevel     slog.Level
	MetricsToken string
	OTLPEndpoint string

	Enrollment EnrollmentLimits
	Nodes      NodeTuning
	Ingest     IngestTuning
	Throughput ThroughputTuning

	// GeoIP holds the NETPULSE_GEOIP_*, NETPULSE_MAXMIND_*, NETPULSE_IPINFO_*,
	// NETPULSE_RIPESTAT_* and NETPULSE_PEERINGDB_API_KEY settings.
	GeoIP geoip.Config
	// GeoIPFixedFile names a JSON table of prefixes with location and network
	// that is asked before the databases (private measurement networks, the
	// end-to-end environment). See geoip.FixedEntry.
	GeoIPFixedFile string
	// DataDir is the one directory the server writes files to (location
	// databases, cached downloads of external sources).
	DataDir string
	// DiscoverySync switches the scheduled imports from external sources
	// off, for installations without outbound access. A sync started by an
	// administrator still runs.
	DiscoverySync bool
	SMTP          SMTP
	// UpdaterDir is the directory shared with the host updater
	// (NETPULSE_UPDATER_DIR, internal/updater). Empty: the operations
	// center cannot update the stack.
	UpdaterDir string

	// Getenv is the source Load read from. Packages with many options of
	// their own (routing) parse them from it.
	Getenv func(string) string
}

// SMTP is the outgoing mail server for notifications. Without Addr, email
// channels report that no mail server is configured.
type SMTP struct {
	Addr        string
	From        string
	FromName    string
	Username    string
	Password    string
	ImplicitTLS bool
}

// EnrollmentLimits bounds what the unauthenticated enrollment endpoint accepts.
type EnrollmentLimits struct {
	RequestsPerIPMinute int // every enrollment request, with or without token
	NewPerIPHour        int // new nodes from public enrollment per source address
	NewPerPrefixHour    int // per /24 (IPv4) or /48 (IPv6)
	NewGlobalHour       int // across all sources
}

// NodeTuning configures the node state machine and renaming.
type NodeTuning struct {
	OfflineGrace       time.Duration // added to three heartbeat intervals
	RenameDebounce     time.Duration // how long a new location must be stable
	MassOfflineShare   float64       // share of online nodes lost within a minute
	MassOfflineMinimum int           // below this many nodes no alarm is raised
	// The alarm ends when this share of its nodes reports again, or is
	// closed without that after MassOfflineMaxDuration.
	MassOfflineRecoveredShare float64
	MassOfflineMaxDuration    time.Duration
}

// IngestTuning configures the result pipeline.
type IngestTuning struct {
	BatchSize           int
	FlushInterval       time.Duration
	MaxDeliver          int           // attempts before a message is dead-lettered
	BackpressurePending int           // stream backlog above which agents are slowed
	DedupWindow         time.Duration // JetStream duplicate window of the results stream
	SampleRate          float64       // share of results published for live views
	StreamMaxBytes      int64
}

// ThroughputTuning configures the throughput endpoint and the tokens the agent
// API mints for it (docs/architecture/throughput.md).
type ThroughputTuning struct {
	// TokenKey signs and verifies throughput tokens:
	// NETPULSE_THROUGHPUT_TOKEN_KEY, or derived from the secret key.
	TokenKey   []byte
	MaxStreams int // transfers at once in this process
	NodeMBDay  int // MiB one node may move per UTC day
}

// throughputKeyLabel separates the derived token key from every other use of
// the secret key.
const throughputKeyLabel = "netpulse throughput token key v1"

// Has reports whether the process runs role r.
func (c *Config) Has(r Role) bool { return c.Roles[r] }

// RoleList returns the enabled roles in documentation order.
func (c *Config) RoleList() []string {
	var out []string
	for _, r := range append(slices.Clone(AllRoles), OptInRoles...) {
		if c.Roles[r] {
			out = append(out, string(r))
		}
	}
	return out
}

// AgentAudience is the host of the agent URL as agents sign it in their proof
// of possession: lower case, with the port only when it is not the default of
// the scheme.
func (c *Config) AgentAudience() string { return Audience(c.AgentURL) }

// Audience derives the proof audience from an agent base URL.
func Audience(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port == "" || (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		return host
	}
	return host + ":" + port
}

// Load reads the configuration through getenv (os.Getenv in production). All
// problems are collected and reported together.
func Load(getenv func(string) string) (*Config, error) {
	l := loader{getenv: getenv}
	c := &Config{
		BrandName:     l.str("NETPULSE_BRAND_NAME", "NetPulse"),
		AgentImage:    l.str("NETPULSE_AGENT_IMAGE", ""),
		RepositoryURL: l.str("NETPULSE_REPOSITORY_URL", ""),
		Listen:        l.str("NETPULSE_LISTEN", ":8080"),
		DatabaseURL:   l.required("NETPULSE_DATABASE_URL"),
		ClickHouseURL: l.required("NETPULSE_CLICKHOUSE_URL"),
		NATSURL:       l.required("NETPULSE_NATS_URL"),
		NATSPrefix:    l.str("NETPULSE_NATS_PREFIX", ""),
		DBMaxConns:    int32(l.integer("NETPULSE_DB_MAX_CONNS", 20, 2, 1000)),

		PublicEnrollment: l.boolean("NETPULSE_PUBLIC_ENROLLMENT", false),
		DataDir:          l.str("NETPULSE_DATA_DIR", "data"),
		GeoIPFixedFile:   l.str("NETPULSE_GEOIP_FIXED_FILE", ""),
		DiscoverySync:    l.boolean("NETPULSE_DISCOVERY_SYNC", true),
		UpdaterDir:       l.str("NETPULSE_UPDATER_DIR", ""),
		SMTP: SMTP{
			Addr:        l.str("NETPULSE_SMTP_ADDR", ""),
			From:        l.str("NETPULSE_SMTP_FROM", ""),
			FromName:    l.str("NETPULSE_SMTP_FROM_NAME", ""),
			Username:    l.str("NETPULSE_SMTP_USERNAME", ""),
			Password:    getenv("NETPULSE_SMTP_PASSWORD"),
			ImplicitTLS: l.boolean("NETPULSE_SMTP_IMPLICIT_TLS", false),
		},
		Getenv:       getenv,
		DemoMode:     l.boolean("NETPULSE_DEMO_MODE", false),
		MetricsToken: l.str("NETPULSE_METRICS_TOKEN", ""),
		OTLPEndpoint: strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_ENDPOINT")),

		Enrollment: EnrollmentLimits{
			RequestsPerIPMinute: l.integer("NETPULSE_ENROLL_REQUESTS_PER_IP_MINUTE", 10, 1, 1_000_000),
			NewPerIPHour:        l.integer("NETPULSE_ENROLL_NEW_PER_IP_HOUR", 5, 1, 1_000_000),
			NewPerPrefixHour:    l.integer("NETPULSE_ENROLL_NEW_PER_PREFIX_HOUR", 20, 1, 1_000_000),
			NewGlobalHour:       l.integer("NETPULSE_ENROLL_NEW_GLOBAL_HOUR", 500, 1, 10_000_000),
		},
		Nodes: NodeTuning{
			OfflineGrace:              l.duration("NETPULSE_NODE_OFFLINE_GRACE", 15*time.Second, 0, time.Hour),
			RenameDebounce:            l.duration("NETPULSE_NODE_RENAME_DEBOUNCE", 6*time.Hour, 0, 30*24*time.Hour),
			MassOfflineShare:          l.float("NETPULSE_NODE_MASS_OFFLINE_SHARE", 0.3, 0.01, 1),
			MassOfflineMinimum:        l.integer("NETPULSE_NODE_MASS_OFFLINE_MINIMUM", 5, 1, 1_000_000),
			MassOfflineRecoveredShare: l.float("NETPULSE_NODE_MASS_OFFLINE_RECOVERED_SHARE", 0.8, 0.01, 1),
			MassOfflineMaxDuration:    l.duration("NETPULSE_NODE_MASS_OFFLINE_MAX_DURATION", 24*time.Hour, 10*time.Minute, 30*24*time.Hour),
		},
		InstanceSilentAfter: l.duration("NETPULSE_INSTANCE_SILENT_AFTER", 5*time.Minute, 2*time.Minute, 24*time.Hour),
		Throughput: ThroughputTuning{
			MaxStreams: l.integer("NETPULSE_THROUGHPUT_MAX_STREAMS", 16, 1, 1024),
			NodeMBDay:  l.integer("NETPULSE_THROUGHPUT_NODE_MB_DAY", 1024, 1, 1<<20),
		},
		Ingest: IngestTuning{
			BatchSize:           l.integer("NETPULSE_INGEST_BATCH_SIZE", 5000, 1, 100_000),
			FlushInterval:       l.duration("NETPULSE_INGEST_FLUSH_INTERVAL", time.Second, 10*time.Millisecond, time.Minute),
			MaxDeliver:          l.integer("NETPULSE_INGEST_MAX_DELIVER", 5, 1, 1000),
			BackpressurePending: l.integer("NETPULSE_INGEST_BACKPRESSURE_PENDING", 200_000, 1, 1_000_000_000),
			DedupWindow:         l.duration("NETPULSE_INGEST_DEDUP_WINDOW", 10*time.Minute, time.Second, 24*time.Hour),
			SampleRate:          l.float("NETPULSE_INGEST_SAMPLE_RATE", 0.02, 0, 1),
			StreamMaxBytes:      int64(l.integer("NETPULSE_RESULTS_STREAM_MAX_MB", 2048, 16, 1<<30)) << 20,
		},
	}

	c.PublicURL = l.url("NETPULSE_PUBLIC_URL", true)
	c.AgentURL = l.url("NETPULSE_AGENT_URL", true)
	c.AdminURL = l.url("NETPULSE_ADMIN_URL", false)
	c.APIURL = l.url("NETPULSE_API_URL", false)
	if c.APIURL == nil {
		c.APIURL = c.PublicURL
	}

	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		l.fail("NETPULSE_LISTEN", "must be host:port or :port, got %q", c.Listen)
	}
	c.AgentInternalListen = l.str("NETPULSE_AGENT_INTERNAL_LISTEN", "")
	if c.AgentInternalListen != "" {
		_, port, err := net.SplitHostPort(c.AgentInternalListen)
		_, mainPort, _ := net.SplitHostPort(c.Listen)
		switch {
		case err != nil:
			l.fail("NETPULSE_AGENT_INTERNAL_LISTEN", "must be host:port or :port, got %q", c.AgentInternalListen)
		case port == mainPort && port != "0":
			l.fail("NETPULSE_AGENT_INTERNAL_LISTEN", "must use another port than NETPULSE_LISTEN")
		}
	}
	if raw := l.str("NETPULSE_AGENT_INTERNAL_PUBLIC_IP", ""); raw != "" {
		if a, err := netip.ParseAddr(raw); err != nil || !geoip.IsPublic(a) {
			l.fail("NETPULSE_AGENT_INTERNAL_PUBLIC_IP", "must be a public IP address, got %q", raw)
		} else {
			c.AgentInternalPublicIP = a.Unmap()
		}
	}
	c.LocalNodeToken = strings.TrimSpace(getenv("NETPULSE_LOCAL_NODE_TOKEN"))
	if n := len(c.LocalNodeToken); n > 0 && (n < 32 || n > 512) {
		l.fail("NETPULSE_LOCAL_NODE_TOKEN", "must have 32 to 512 characters (generate with: openssl rand -hex 32)")
	}
	if raw := getenv("NETPULSE_SECRET_KEY"); strings.TrimSpace(raw) == "" {
		l.fail("NETPULSE_SECRET_KEY", "is required (32 random bytes, base64; generate with: openssl rand -base64 32)")
	} else if key, err := platform.ParseSecretKey(raw); err != nil {
		l.fail("NETPULSE_SECRET_KEY", "%v", err)
	} else {
		c.SecretKey = key
	}
	if raw := getenv("NETPULSE_THROUGHPUT_TOKEN_KEY"); strings.TrimSpace(raw) != "" {
		if key, err := platform.ParseSecretKey(raw); err != nil {
			l.fail("NETPULSE_THROUGHPUT_TOKEN_KEY", "%v", err)
		} else {
			c.Throughput.TokenKey = key
		}
	} else if c.SecretKey != nil {
		mac := hmac.New(sha256.New, c.SecretKey)
		mac.Write([]byte(throughputKeyLabel))
		c.Throughput.TokenKey = mac.Sum(nil)
	}
	if keys, err := platform.ParseSecretKeyList(getenv("NETPULSE_SECRET_KEY_PREVIOUS")); err != nil {
		l.fail("NETPULSE_SECRET_KEY_PREVIOUS", "%v", err)
	} else {
		c.SecretKeyPrevious = keys
	}
	for name, v := range map[string]string{"NETPULSE_DATABASE_URL": c.DatabaseURL, "NETPULSE_CLICKHOUSE_URL": c.ClickHouseURL, "NETPULSE_NATS_URL": c.NATSURL} {
		if v == "" {
			continue
		}
		if u, err := url.Parse(v); err != nil || u.Scheme == "" || u.Host == "" {
			l.fail(name, "is not a valid URL")
		}
	}
	if c.NATSPrefix != "" && strings.ContainsAny(c.NATSPrefix, ".*> \t") {
		l.fail("NETPULSE_NATS_PREFIX", "must not contain dots, wildcards or spaces")
	}

	if keys, err := protocol.ParseReleaseKeys(getenv("NETPULSE_RELEASE_KEY")); err != nil {
		l.fail("NETPULSE_RELEASE_KEY", "%v (base64 Ed25519 public keys, comma separated; see docs/operations/deployment.md)", err)
	} else {
		c.ReleaseKeys = keys
	}

	roles, err := ParseRoles(getenv("NETPULSE_ROLES"))
	if err != nil {
		l.fail("NETPULSE_ROLES", "%v", err)
	}
	c.Roles = roles

	proxies, err := platform.ParseTrustedProxies(getenv("NETPULSE_TRUSTED_PROXIES"))
	if err != nil {
		l.fail("NETPULSE_TRUSTED_PROXIES", "%v", err)
	}
	c.TrustedProxies = proxies

	if c.SMTP.Addr != "" {
		if _, _, err := net.SplitHostPort(c.SMTP.Addr); err != nil {
			l.fail("NETPULSE_SMTP_ADDR", "must be host:port, got %q", c.SMTP.Addr)
		}
		if c.SMTP.From == "" {
			l.fail("NETPULSE_SMTP_FROM", "is required when NETPULSE_SMTP_ADDR is set")
		}
	}

	if c.GeoIP, err = geoip.ConfigFromEnv(func(k string) string {
		if k == "NETPULSE_GEOIP_DIR" && strings.TrimSpace(getenv(k)) == "" {
			return filepath.Join(c.DataDir, "geoip")
		}
		return getenv(k)
	}); err != nil {
		l.problems = append(l.problems, strings.TrimPrefix(err.Error(), "geoip: "))
	}

	level, err := platform.ParseLogLevel(getenv("NETPULSE_LOG_LEVEL"))
	if err != nil {
		l.fail("NETPULSE_LOG_LEVEL", "%v", err)
	}
	c.LogLevel = level

	if len(l.problems) > 0 {
		sort.Strings(l.problems)
		return nil, errors.New("invalid configuration:\n  " + strings.Join(l.problems, "\n  "))
	}
	return c, nil
}

// ParseRoles parses NETPULSE_ROLES. Empty or "all" selects every role of
// AllRoles; an opt-in role is added by name, as in "all,throughput".
func ParseRoles(s string) (map[Role]bool, error) {
	roles := map[Role]bool{}
	s = strings.TrimSpace(s)
	if s == "" {
		s = "all"
	}
	known := map[Role]bool{}
	for _, r := range append(slices.Clone(AllRoles), OptInRoles...) {
		known[r] = true
	}
	for _, part := range strings.Split(s, ",") {
		r := Role(strings.ToLower(strings.TrimSpace(part)))
		switch {
		case r == "":
			continue
		case r == "all":
			for _, a := range AllRoles {
				roles[a] = true
			}
			continue
		case !known[r]:
			return nil, fmt.Errorf("unknown role %q (known: all, api, scheduler, ingest, intelligence, routing, discovery, notify, throughput)", r)
		}
		roles[r] = true
	}
	if len(roles) == 0 {
		return nil, errors.New("no role selected")
	}
	return roles, nil
}

type loader struct {
	getenv   func(string) string
	problems []string
}

func (l *loader) fail(name, format string, args ...any) {
	l.problems = append(l.problems, name+" "+fmt.Sprintf(format, args...))
}

func (l *loader) str(name, def string) string {
	if v := strings.TrimSpace(l.getenv(name)); v != "" {
		return v
	}
	return def
}

func (l *loader) required(name string) string {
	v := strings.TrimSpace(l.getenv(name))
	if v == "" {
		l.fail(name, "is required")
	}
	return v
}

func (l *loader) boolean(name string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(l.getenv(name)))
	switch v {
	case "":
		return def
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	}
	l.fail(name, "must be true or false, got %q", v)
	return def
}

func (l *loader) integer(name string, def, minimum, maximum int) int {
	v := strings.TrimSpace(l.getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < minimum || n > maximum {
		l.fail(name, "must be an integer between %d and %d, got %q", minimum, maximum, v)
		return def
	}
	return n
}

func (l *loader) float(name string, def, minimum, maximum float64) float64 {
	v := strings.TrimSpace(l.getenv(name))
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < minimum || f > maximum {
		l.fail(name, "must be a number between %g and %g, got %q", minimum, maximum, v)
		return def
	}
	return f
}

func (l *loader) duration(name string, def, minimum, maximum time.Duration) time.Duration {
	v := strings.TrimSpace(l.getenv(name))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < minimum || d > maximum {
		l.fail(name, "must be a duration between %s and %s (for example 90s or 6h), got %q", minimum, maximum, v)
		return def
	}
	return d
}

func (l *loader) url(name string, required bool) *url.URL {
	v := strings.TrimSpace(l.getenv(name))
	if v == "" {
		if required {
			l.fail(name, "is required")
		}
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		l.fail(name, "must be an http or https URL, got %q", v)
		return nil
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u
}
