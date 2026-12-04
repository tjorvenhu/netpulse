package routing

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Options configures the observatory. Every field with a cfg tag can be set
// with the environment variable NETPULSE_<TAG IN UPPER CASE>, for example
// cfg:"ris_client" is NETPULSE_RIS_CLIENT. Durations use Go syntax ("90s",
// "5m"), lists are comma separated. The value "off" disables a URL or a list.
//
// DefaultOptions holds the defaults; docs/architecture/routing.md explains
// each one.
type Options struct {
	// BrandName and SiteURL come from the server configuration
	// (NETPULSE_BRAND_NAME, NETPULSE_PUBLIC_URL). They are only used to build
	// the client identification sent to RIPE NCC services.
	BrandName string
	SiteURL   string
	// TempDir holds downloads while they are read. Empty: os.TempDir(). The
	// server sets a directory on its data volume, its root file system is
	// read-only.
	TempDir string

	// RIS Live connection.
	RISURL                   string        `cfg:"ris_url"`
	RISClient                string        `cfg:"ris_client"`
	RISCollectors            []string      `cfg:"ris_collectors"`
	RISRawRowsPerSec         int           `cfg:"ris_raw_rows_per_sec"`
	RISPeerState             bool          `cfg:"ris_peer_state"`
	RISMaxWatchSubscriptions int           `cfg:"ris_max_watch_subscriptions"`
	RISMaxMessageBytes       int64         `cfg:"ris_max_message_bytes"`
	RISSilenceTimeout        time.Duration `cfg:"ris_silence_timeout"`
	RISPingInterval          time.Duration `cfg:"ris_ping_interval"`
	RISDialTimeout           time.Duration `cfg:"ris_dial_timeout"`
	RISBackoffMin            time.Duration `cfg:"ris_backoff_min"`
	RISBackoffMax            time.Duration `cfg:"ris_backoff_max"`
	RISBackoffReset          time.Duration `cfg:"ris_backoff_reset"`

	// Queues between reader, processor and writer.
	QueueWatched      int           `cfg:"routing_queue_watched"`
	QueueGlobal       int           `cfg:"routing_queue_global"`
	WriterWatchedRows int           `cfg:"routing_writer_watched_rows"`
	WriterGlobalRows  int           `cfg:"routing_writer_global_rows"`
	WriteBatchRows    int           `cfg:"routing_write_batch_rows"`
	WriteInterval     time.Duration `cfg:"routing_write_interval"`
	AggFlushInterval  time.Duration `cfg:"routing_agg_flush_interval"`
	AggMaxTuples      int           `cfg:"routing_agg_max_tuples"`

	// In-memory state of watched prefixes.
	StateMaxPrefixes int           `cfg:"routing_state_max_prefixes"`
	StateMaxRoutes   int           `cfg:"routing_state_max_routes"`
	Warmup           time.Duration `cfg:"routing_warmup"`
	ReconnectWarmup  time.Duration `cfg:"routing_reconnect_warmup"`
	Seed             bool          `cfg:"routing_seed"`

	// Watchlist maintenance.
	WatchlistRefresh    time.Duration `cfg:"routing_watchlist_refresh"`
	WatchlistAuto       bool          `cfg:"routing_watchlist_auto"`
	WatchlistTargetIPs  int           `cfg:"routing_watchlist_target_ips"`
	WatchlistMaxLookups int           `cfg:"routing_watchlist_max_lookups"`

	// RIPEstat (covering prefix of an address, state seed).
	RIPEstatURL string `cfg:"ripestat_url"`

	// RouteViews archive: UPDATES files (MRT, bzip2) of the listed
	// collectors. No collector, no request: the reader is off by default.
	RouteViewsURL             string        `cfg:"routeviews_url"`
	RouteViewsCollectors      []string      `cfg:"routeviews_collectors"`
	RouteViewsInterval        time.Duration `cfg:"routeviews_interval"`
	RouteViewsSettle          time.Duration `cfg:"routeviews_settle"`
	RouteViewsScope           string        `cfg:"routeviews_scope"`
	RouteViewsMaxFileBytes    int64         `cfg:"routeviews_max_file_bytes"`
	RouteViewsMaxMRTBytes     int64         `cfg:"routeviews_max_mrt_bytes"`
	RouteViewsMaxFilesPerPoll int           `cfg:"routeviews_max_files_per_poll"`
	// RouteViewsCatchUpFiles bounds the backlog of one collector after a
	// restart or a pause: older files beyond it are skipped.
	RouteViewsCatchUpFiles int           `cfg:"routeviews_catch_up_files"`
	RouteViewsTimeout      time.Duration `cfg:"routeviews_timeout"`

	// RPKI validated ROA payloads.
	RPKIURL       string        `cfg:"rpki_url"`
	RPKIRefresh   time.Duration `cfg:"rpki_refresh"`
	RPKIMaxAge    time.Duration `cfg:"rpki_max_age"`
	RPKITimeout   time.Duration `cfg:"rpki_timeout"`
	RPKIMaxBytes  int64         `cfg:"rpki_max_bytes"`
	RPKIMinVRPs   int           `cfg:"rpki_min_vrps"`
	RPKIMaxShrink float64       `cfg:"rpki_max_shrink"`
	RPKIForce     bool          `cfg:"rpki_force"`

	// HealthInterval is how often external_sources is updated.
	HealthInterval time.Duration `cfg:"routing_health_interval"`

	Detect DetectorOptions
}

// DetectorOptions holds the thresholds of the detectors. They can be set by
// environment variable like the other options and overridden at runtime with
// the system_settings key "routing.detectors" (a JSON object keyed by the cfg
// tags, for example {"routing_origin_min_peers": 8}).
type DetectorOptions struct {
	// Origin change.
	OriginMinPeers      int           `cfg:"routing_origin_min_peers"`
	OriginMinCollectors int           `cfg:"routing_origin_min_collectors"`
	OriginMinPeerASNs   int           `cfg:"routing_origin_min_peer_asns"`
	OriginWindow        time.Duration `cfg:"routing_origin_window"`
	OriginClearAfter    time.Duration `cfg:"routing_origin_clear_after"`
	// Siblings lists groups of ASNs that belong together, e.g.
	// "701+702+703,3356+3549".
	Siblings string `cfg:"routing_siblings"`

	// Loss of visibility.
	VisibilityLossShare    float64       `cfg:"routing_visibility_loss_share"`
	VisibilityRecoverShare float64       `cfg:"routing_visibility_recover_share"`
	VisibilityLossAfter    time.Duration `cfg:"routing_visibility_loss_after"`
	VisibilityRecoverAfter time.Duration `cfg:"routing_visibility_recover_after"`
	VisibilityMinPeers     int           `cfg:"routing_visibility_min_peers"`
	VisibilityForgetAfter  time.Duration `cfg:"routing_visibility_forget_after"`

	// Mass withdrawal.
	WithdrawalWindow          time.Duration `cfg:"routing_withdrawal_window"`
	WithdrawalMinPeerASNs     int           `cfg:"routing_withdrawal_min_peer_asns"`
	WithdrawalMinPrefixes     int           `cfg:"routing_withdrawal_min_prefixes"`
	WithdrawalMinShare        float64       `cfg:"routing_withdrawal_min_share"`
	WithdrawalRateZ           float64       `cfg:"routing_withdrawal_rate_z"`
	WithdrawalRateMin         int           `cfg:"routing_withdrawal_rate_min"`
	WithdrawalBaselineMinutes int           `cfg:"routing_withdrawal_baseline_minutes"`
	WithdrawalBaselineMin     int           `cfg:"routing_withdrawal_baseline_min"`
	WithdrawalResetMin        int           `cfg:"routing_withdrawal_reset_min"`
	WithdrawalMaxAge          time.Duration `cfg:"routing_withdrawal_max_age"`
	WithdrawalMaxTracked      int           `cfg:"routing_withdrawal_max_tracked"`
	OriginCacheSize           int           `cfg:"routing_origin_cache_size"`

	// Route leak suspicion.
	LeakEnabled     bool          `cfg:"routing_leak_enabled"`
	LeakMinPeerASNs int           `cfg:"routing_leak_min_peer_asns"`
	LeakWindow      time.Duration `cfg:"routing_leak_window"`
	LeakClearAfter  time.Duration `cfg:"routing_leak_clear_after"`

	// RPKI-invalid announcements of watched prefixes.
	RPKIInvalidMinPeers   int           `cfg:"routing_rpki_invalid_min_peers"`
	RPKIInvalidClearAfter time.Duration `cfg:"routing_rpki_invalid_clear_after"`

	// Instability (update churn).
	ChurnWindow          time.Duration `cfg:"routing_churn_window"`
	ChurnMinUpdates      int           `cfg:"routing_churn_min_updates"`
	ChurnFactor          float64       `cfg:"routing_churn_factor"`
	ChurnZ               float64       `cfg:"routing_churn_z"`
	ChurnBaselineWindows int           `cfg:"routing_churn_baseline_windows"`
	ChurnBaselineMin     int           `cfg:"routing_churn_baseline_min"`
}

// DefaultRISURL is the RIS Live WebSocket endpoint.
const DefaultRISURL = "wss://ris-live.ripe.net/v1/ws/"

// DefaultRPKIURL is the JSON export of the Routinator instance that the RIPE
// NCC hosts. See docs/architecture/routing.md for why and for how to use an
// own validator instead.
const DefaultRPKIURL = "https://rpki-validator.ripe.net/json"

// DefaultRIPEstatURL is the base URL of the RIPEstat Data API.
const DefaultRIPEstatURL = "https://stat.ripe.net"

// DefaultOptions returns the defaults documented in
// docs/architecture/routing.md.
func DefaultOptions() Options {
	return Options{
		RISURL:                   DefaultRISURL,
		RISCollectors:            []string{"rrc00"},
		RISRawRowsPerSec:         100,
		RISPeerState:             true,
		RISMaxWatchSubscriptions: 1000,
		RISMaxMessageBytes:       4 << 20,
		RISSilenceTimeout:        90 * time.Second,
		RISPingInterval:          30 * time.Second,
		RISDialTimeout:           20 * time.Second,
		RISBackoffMin:            time.Second,
		RISBackoffMax:            5 * time.Minute,
		RISBackoffReset:          time.Minute,

		QueueWatched:      8192,
		QueueGlobal:       2048,
		WriterWatchedRows: 200_000,
		WriterGlobalRows:  20_000,
		WriteBatchRows:    20_000,
		WriteInterval:     time.Second,
		AggFlushInterval:  time.Minute,
		AggMaxTuples:      500_000,

		StateMaxPrefixes: 50_000,
		StateMaxRoutes:   500_000,
		Warmup:           10 * time.Minute,
		ReconnectWarmup:  2 * time.Minute,
		Seed:             true,

		WatchlistRefresh:    5 * time.Minute,
		WatchlistAuto:       true,
		WatchlistTargetIPs:  4,
		WatchlistMaxLookups: 200,

		RIPEstatURL: DefaultRIPEstatURL,

		RouteViewsURL:             DefaultRouteViewsURL,
		RouteViewsInterval:        5 * time.Minute,
		RouteViewsSettle:          3 * time.Minute,
		RouteViewsScope:           RouteViewsScopeWatched,
		RouteViewsMaxFileBytes:    64 << 20,
		RouteViewsMaxMRTBytes:     1 << 30,
		RouteViewsMaxFilesPerPoll: 4,
		RouteViewsCatchUpFiles:    24,
		RouteViewsTimeout:         5 * time.Minute,

		RPKIURL:       DefaultRPKIURL,
		RPKIRefresh:   time.Hour,
		RPKIMaxAge:    24 * time.Hour,
		RPKITimeout:   2 * time.Minute,
		RPKIMaxBytes:  512 << 20,
		RPKIMinVRPs:   100_000,
		RPKIMaxShrink: 0.2,

		HealthInterval: 30 * time.Second,

		Detect: DefaultDetectorOptions(),
	}
}

// DefaultDetectorOptions returns the default thresholds.
func DefaultDetectorOptions() DetectorOptions {
	return DetectorOptions{
		OriginMinPeers:      5,
		OriginMinCollectors: 2,
		OriginMinPeerASNs:   3,
		OriginWindow:        15 * time.Minute,
		OriginClearAfter:    30 * time.Minute,

		VisibilityLossShare:    0.5,
		VisibilityRecoverShare: 0.8,
		VisibilityLossAfter:    3 * time.Minute,
		VisibilityRecoverAfter: 5 * time.Minute,
		VisibilityMinPeers:     10,
		VisibilityForgetAfter:  24 * time.Hour,

		WithdrawalWindow:          5 * time.Minute,
		WithdrawalMinPeerASNs:     3,
		WithdrawalMinPrefixes:     10,
		WithdrawalMinShare:        0.5,
		WithdrawalRateZ:           8,
		WithdrawalRateMin:         200,
		WithdrawalBaselineMinutes: 60,
		WithdrawalBaselineMin:     20,
		WithdrawalResetMin:        5000,
		WithdrawalMaxAge:          6 * time.Hour,
		WithdrawalMaxTracked:      300_000,
		OriginCacheSize:           500_000,

		LeakEnabled:     true,
		LeakMinPeerASNs: 3,
		LeakWindow:      15 * time.Minute,
		LeakClearAfter:  30 * time.Minute,

		RPKIInvalidMinPeers:   3,
		RPKIInvalidClearAfter: 30 * time.Minute,

		ChurnWindow:          10 * time.Minute,
		ChurnMinUpdates:      200,
		ChurnFactor:          10,
		ChurnZ:               8,
		ChurnBaselineWindows: 36,
		ChurnBaselineMin:     6,
	}
}

// OptionsFromEnv builds Options from the defaults and the NETPULSE_*
// variables that getenv returns (pass os.Getenv). brand and siteURL are the
// configured brand name and public URL of the installation.
func OptionsFromEnv(getenv func(string) string, brand, siteURL string) (Options, error) {
	o := DefaultOptions()
	o.BrandName = brand
	o.SiteURL = siteURL
	get := func(tag string) (string, bool) {
		v := getenv("NETPULSE_" + strings.ToUpper(tag))
		return v, v != ""
	}
	if err := applyConfig(&o, get); err != nil {
		return o, err
	}
	if err := applyConfig(&o.Detect, get); err != nil {
		return o, err
	}
	return o, o.Validate()
}

// isOff reports whether a configuration value switches a feature off.
func isOff(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "off", "none", "disabled", "false", "0":
		return true
	}
	return false
}

// normalize fills derived values and clamps nonsense. It never fails.
func (o *Options) normalize() {
	d := DefaultOptions()
	if strings.TrimSpace(o.RISClient) == "" {
		o.RISClient = DeriveClientID(o.BrandName, o.SiteURL)
	} else {
		o.RISClient = sanitizeClientID(o.RISClient)
	}
	cols := o.RISCollectors[:0:0]
	seen := map[string]bool{}
	for _, c := range o.RISCollectors {
		c = collectorName(c)
		if isOff(c) || seen[c] {
			continue
		}
		seen[c] = true
		cols = append(cols, c)
	}
	sort.Strings(cols)
	o.RISCollectors = cols

	rvCols := o.RouteViewsCollectors[:0:0]
	rvSeen := map[string]bool{}
	for _, c := range o.RouteViewsCollectors {
		c = strings.ToLower(strings.TrimSpace(c))
		if isOff(c) || rvSeen[c] || !validRouteViewsCollector(c) {
			continue
		}
		rvSeen[c] = true
		rvCols = append(rvCols, c)
	}
	sort.Strings(rvCols)
	o.RouteViewsCollectors = rvCols
	if o.RouteViewsScope != RouteViewsScopeAll {
		o.RouteViewsScope = RouteViewsScopeWatched
	}

	pos := func(v *int, def int) {
		if *v <= 0 {
			*v = def
		}
	}
	posD := func(v *time.Duration, def time.Duration) {
		if *v <= 0 {
			*v = def
		}
	}
	if o.RISRawRowsPerSec < 0 {
		o.RISRawRowsPerSec = 0
	}
	pos(&o.RISMaxWatchSubscriptions, d.RISMaxWatchSubscriptions)
	if o.RISMaxMessageBytes <= 0 {
		o.RISMaxMessageBytes = d.RISMaxMessageBytes
	}
	posD(&o.RISSilenceTimeout, d.RISSilenceTimeout)
	posD(&o.RISPingInterval, d.RISPingInterval)
	if o.RISPingInterval >= o.RISSilenceTimeout {
		o.RISPingInterval = o.RISSilenceTimeout / 3
	}
	posD(&o.RISDialTimeout, d.RISDialTimeout)
	posD(&o.RISBackoffMin, d.RISBackoffMin)
	posD(&o.RISBackoffMax, d.RISBackoffMax)
	if o.RISBackoffMax < o.RISBackoffMin {
		o.RISBackoffMax = o.RISBackoffMin
	}
	posD(&o.RISBackoffReset, d.RISBackoffReset)
	pos(&o.QueueWatched, d.QueueWatched)
	pos(&o.QueueGlobal, d.QueueGlobal)
	pos(&o.WriterWatchedRows, d.WriterWatchedRows)
	pos(&o.WriterGlobalRows, d.WriterGlobalRows)
	pos(&o.WriteBatchRows, d.WriteBatchRows)
	posD(&o.WriteInterval, d.WriteInterval)
	posD(&o.AggFlushInterval, d.AggFlushInterval)
	pos(&o.AggMaxTuples, d.AggMaxTuples)
	pos(&o.StateMaxPrefixes, d.StateMaxPrefixes)
	pos(&o.StateMaxRoutes, d.StateMaxRoutes)
	if o.Warmup < 0 {
		o.Warmup = 0
	}
	if o.ReconnectWarmup < 0 {
		o.ReconnectWarmup = 0
	}
	posD(&o.WatchlistRefresh, d.WatchlistRefresh)
	pos(&o.WatchlistTargetIPs, d.WatchlistTargetIPs)
	pos(&o.WatchlistMaxLookups, d.WatchlistMaxLookups)
	posD(&o.RPKIRefresh, d.RPKIRefresh)
	posD(&o.RPKIMaxAge, d.RPKIMaxAge)
	posD(&o.RPKITimeout, d.RPKITimeout)
	if o.RPKIMaxBytes <= 0 {
		o.RPKIMaxBytes = d.RPKIMaxBytes
	}
	if o.RPKIMinVRPs < 0 {
		o.RPKIMinVRPs = 0
	}
	if o.RPKIMaxShrink <= 0 || o.RPKIMaxShrink > 1 {
		o.RPKIMaxShrink = d.RPKIMaxShrink
	}
	posD(&o.HealthInterval, d.HealthInterval)
	posD(&o.RouteViewsInterval, d.RouteViewsInterval)
	if o.RouteViewsInterval < time.Minute {
		o.RouteViewsInterval = time.Minute
	}
	if o.RouteViewsSettle < 0 {
		o.RouteViewsSettle = 0
	}
	if o.RouteViewsMaxFileBytes <= 0 {
		o.RouteViewsMaxFileBytes = d.RouteViewsMaxFileBytes
	}
	if o.RouteViewsMaxMRTBytes <= 0 {
		o.RouteViewsMaxMRTBytes = d.RouteViewsMaxMRTBytes
	}
	pos(&o.RouteViewsMaxFilesPerPoll, d.RouteViewsMaxFilesPerPoll)
	pos(&o.RouteViewsCatchUpFiles, d.RouteViewsCatchUpFiles)
	o.RouteViewsCatchUpFiles = max(o.RouteViewsCatchUpFiles, o.RouteViewsMaxFilesPerPoll)
	posD(&o.RouteViewsTimeout, d.RouteViewsTimeout)
	o.Detect.normalize()
}

func (d *DetectorOptions) normalize() {
	def := DefaultDetectorOptions()
	dv := reflect.ValueOf(d).Elem()
	fv := reflect.ValueOf(&def).Elem()
	for i := 0; i < dv.NumField(); i++ {
		f := dv.Field(i)
		switch f.Kind() {
		case reflect.Int, reflect.Int64:
			if f.Int() <= 0 {
				f.SetInt(fv.Field(i).Int())
			}
		case reflect.Float64:
			if f.Float() <= 0 {
				f.SetFloat(fv.Field(i).Float())
			}
		}
	}
	if d.VisibilityRecoverShare < d.VisibilityLossShare {
		d.VisibilityRecoverShare = d.VisibilityLossShare
	}
}

// Validate reports configuration that cannot work.
func (o Options) Validate() error {
	if !isOff(o.RISURL) {
		u, err := url.Parse(o.RISURL)
		if err != nil || (u.Scheme != "wss" && u.Scheme != "ws") || u.Host == "" {
			return fmt.Errorf("routing: NETPULSE_RIS_URL must be a ws:// or wss:// URL, got %q", o.RISURL)
		}
	}
	if !isOff(o.RPKIURL) {
		u, err := url.Parse(o.RPKIURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "file") {
			return fmt.Errorf("routing: NETPULSE_RPKI_URL must be an http(s):// or file:// URL, got %q", o.RPKIURL)
		}
	}
	if !isOff(o.RIPEstatURL) {
		u, err := url.Parse(o.RIPEstatURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("routing: NETPULSE_RIPESTAT_URL must be an http(s):// URL, got %q", o.RIPEstatURL)
		}
	}
	if !isOff(o.RouteViewsURL) {
		u, err := url.Parse(o.RouteViewsURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" {
			return fmt.Errorf("routing: NETPULSE_ROUTEVIEWS_URL must be an http(s):// URL without query, got %q", o.RouteViewsURL)
		}
	}
	for _, c := range o.RouteViewsCollectors {
		c = strings.ToLower(strings.TrimSpace(c))
		if isOff(c) {
			continue
		}
		if !validRouteViewsCollector(c) {
			return fmt.Errorf("routing: NETPULSE_ROUTEVIEWS_COLLECTORS: %q is not a collector directory name like route-views2 or route-views.linx (rrc names belong to RIS)", c)
		}
	}
	switch o.RouteViewsScope {
	case "", RouteViewsScopeWatched, RouteViewsScopeAll:
	default:
		return fmt.Errorf("routing: NETPULSE_ROUTEVIEWS_SCOPE must be %q or %q, got %q", RouteViewsScopeWatched, RouteViewsScopeAll, o.RouteViewsScope)
	}
	if _, err := parseSiblings(o.Detect.Siblings); err != nil {
		return err
	}
	return nil
}

var clientIDUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func sanitizeClientID(s string) string {
	s = clientIDUnsafe.ReplaceAllString(strings.TrimSpace(s), "-")
	s = strings.Trim(s, "-.")
	if len(s) > 96 {
		s = s[:96]
	}
	return s
}

// DeriveClientID builds the identification sent to RIS Live (client=...) and
// to RIPEstat (sourceapp=...) from the brand name and the public URL, for
// example "netpulse-observatory.example.org". RIPE NCC asks for a meaningful
// identifier so that they can reach the operator of a misbehaving client.
func DeriveClientID(brand, siteURL string) string {
	name := strings.ToLower(sanitizeClientID(brand))
	if name == "" {
		name = "netpulse"
	}
	host := ""
	if u, err := url.Parse(strings.TrimSpace(siteURL)); err == nil {
		host = u.Hostname()
	}
	host = strings.ToLower(sanitizeClientID(host))
	if host == "" || host == "localhost" {
		return name + "-routing"
	}
	return sanitizeClientID(name + "-" + host)
}

// applyConfig sets the fields of the struct dst points to from strings. The
// field is named by its cfg tag.
func applyConfig(dst any, get func(tag string) (string, bool)) error {
	v := reflect.ValueOf(dst).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("cfg")
		if tag == "" {
			continue
		}
		raw, ok := get(tag)
		if !ok {
			continue
		}
		if err := setField(v.Field(i), strings.TrimSpace(raw)); err != nil {
			return fmt.Errorf("routing: option %s: %w", tag, err)
		}
	}
	return nil
}

var durationType = reflect.TypeOf(time.Duration(0))

func setField(f reflect.Value, raw string) error {
	switch {
	case f.Type() == durationType:
		d, err := time.ParseDuration(raw)
		if err != nil {
			// A bare number is read as seconds.
			secs, ferr := strconv.ParseFloat(raw, 64)
			if ferr != nil {
				return err
			}
			d = time.Duration(secs * float64(time.Second))
		}
		f.SetInt(int64(d))
	case f.Kind() == reflect.String:
		f.SetString(raw)
	case f.Kind() == reflect.Bool:
		switch strings.ToLower(raw) {
		case "1", "true", "yes", "on":
			f.SetBool(true)
		case "0", "false", "no", "off":
			f.SetBool(false)
		default:
			return fmt.Errorf("not a boolean: %q", raw)
		}
	case f.Kind() == reflect.Int || f.Kind() == reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return err
		}
		f.SetInt(n)
	case f.Kind() == reflect.Float64:
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return err
		}
		f.SetFloat(n)
	case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.String:
		var out []string
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part != "" && !isOff(part) {
				out = append(out, part)
			}
		}
		f.Set(reflect.ValueOf(out))
	default:
		return fmt.Errorf("unsupported option type %s", f.Type())
	}
	return nil
}

// applyDetectorJSON overlays a JSON object keyed by cfg tags onto d. Values
// may be JSON numbers, booleans or strings.
func applyDetectorJSON(d *DetectorOptions, raw []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("routing: detector settings: %w", err)
	}
	get := func(tag string) (string, bool) {
		v, ok := m[tag]
		if !ok {
			return "", false
		}
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			return s, true
		}
		return string(v), true
	}
	next := *d
	if err := applyConfig(&next, get); err != nil {
		return err
	}
	if _, err := parseSiblings(next.Siblings); err != nil {
		return err
	}
	next.normalize()
	*d = next
	return nil
}

// OptionInfo describes one configuration option for documentation.
type OptionInfo struct {
	Env     string
	Default string
}

// DescribeOptions lists every environment variable with its default.
func DescribeOptions() []OptionInfo {
	o := DefaultOptions()
	var out []OptionInfo
	add := func(v reflect.Value) {
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			tag := t.Field(i).Tag.Get("cfg")
			if tag == "" {
				continue
			}
			f := v.Field(i)
			var def string
			switch {
			case f.Type() == durationType:
				def = time.Duration(f.Int()).String()
			case f.Kind() == reflect.Slice:
				def = strings.Join(f.Interface().([]string), ",")
			default:
				def = fmt.Sprint(f.Interface())
			}
			out = append(out, OptionInfo{Env: "NETPULSE_" + strings.ToUpper(tag), Default: def})
		}
	}
	add(reflect.ValueOf(o))
	add(reflect.ValueOf(o.Detect))
	return out
}

// parseSiblings reads "701+702+703,3356+3549" into a lookup from ASN to group
// number.
func parseSiblings(s string) (map[uint32]int, error) {
	out := map[uint32]int{}
	if strings.TrimSpace(s) == "" {
		return out, nil
	}
	for i, group := range strings.Split(s, ",") {
		for _, part := range strings.Split(group, "+") {
			part = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(part)), "AS")
			if part == "" {
				continue
			}
			n, err := strconv.ParseUint(part, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("routing: sibling list: %q is not an ASN", part)
			}
			out[uint32(n)] = i + 1
		}
	}
	return out, nil
}
