package geoip

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// edition is one database the manager can download.
type edition struct {
	id      string // file name prefix in the data directory
	vendor  string
	schema  Schema
	minSize int64 // smallest plausible size of the unpacked file
}

// Sizes on 2026-12-03: DB-IP City Lite 125 MB, DB-IP ASN Lite 9.7 MB. The
// lower bounds only catch truncated files and error pages.
var (
	editionDBIPCity     = edition{"dbip-city-lite", SourceDBIP, SchemaDBIPCity, 20 << 20}
	editionDBIPASN      = edition{"dbip-asn-lite", SourceDBIP, SchemaDBIPASN, 1 << 20}
	editionGeoLite2City = edition{"geolite2-city", SourceMaxMind, SchemaGeoLite2City, 20 << 20}
	editionGeoLite2ASN  = edition{"geolite2-asn", SourceMaxMind, SchemaGeoLite2ASN, 1 << 20}
	editionIPinfoLite   = edition{"ipinfo-lite", SourceIPinfo, SchemaIPinfoLite, 5 << 20}
)

// ManagerConfig configures the database manager.
type ManagerConfig struct {
	// Dir is where downloaded databases live (NETPULSE_GEOIP_DIR).
	Dir string
	// AutoDownload allows the manager to fetch databases
	// (NETPULSE_GEOIP_AUTO_DOWNLOAD). When false it makes no request at all.
	AutoDownload bool
	// Files are databases the operator provides (NETPULSE_GEOIP_DATABASES).
	// They are hot-reloaded and never written or deleted. When Files is
	// empty and AutoDownload is false, every *.mmdb in Dir is used.
	Files []string

	MaxMindAccountID  string // NETPULSE_MAXMIND_ACCOUNT_ID
	MaxMindLicenseKey string // NETPULSE_MAXMIND_LICENSE_KEY
	IPinfoToken       string // NETPULSE_IPINFO_TOKEN

	// Order is the vendor order of Providers. Default maxmind, dbip, ipinfo:
	// GeoLite2 first when the operator opted into it, because it carries an
	// accuracy radius, subdivision codes and time zones.
	Order []string

	// CheckInterval is how often Run looks for work. Default 6 h.
	CheckInterval time.Duration
	// DownloadTimeout bounds one download. Default 20 min.
	DownloadTimeout time.Duration

	HTTPClient *http.Client
	UserAgent  string
	Now        func() time.Time
	Logger     *slog.Logger

	// Endpoints, overridden in tests.
	DBIPDownloadURL string // default https://download.db-ip.com/free
	DBIPPageURL     string // default https://db-ip.com/db/download
	MaxMindURL      string // default https://download.maxmind.com/geoip/databases
	IPinfoURL       string // default https://ipinfo.io/data

	minSize func(edition) int64
	sleep   sleepFunc
}

// Manager owns the database files: it loads what is on disk, downloads what
// is missing, refreshes on schedule and hands out providers that always
// serve the newest validated file.
type Manager struct {
	cfg   ManagerConfig
	slots []*slot
	files []*MMDB
	// onInstall is called after a new edition went live, so that caches
	// built on the old one can be dropped.
	onInstall func()

	refresh sync.Mutex
}

// slot is the Provider for one managed edition. It exists before the first
// download finishes and answers ErrUnavailable until then.
type slot struct {
	ed edition
	db atomic.Pointer[MMDB]

	mu          sync.Mutex
	version     string
	checksum    string
	lastError   string
	nextAttempt time.Time
}

func (s *slot) Name() string { return s.ed.vendor }

func (s *slot) Lookup(ctx context.Context, ip netip.Addr) (Record, error) {
	db := s.db.Load()
	if db == nil {
		return Record{}, ErrUnavailable
	}
	return db.Lookup(ctx, ip)
}

func (s *slot) Health() Health {
	if db := s.db.Load(); db != nil {
		h := db.Health()
		s.mu.Lock()
		if s.lastError != "" && h.Status == HealthOK {
			// The loaded file works, but the last refresh did not.
			h.Status, h.LastError = HealthDegraded, s.lastError
		}
		s.mu.Unlock()
		return h
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := Health{Provider: s.ed.vendor, Detail: s.ed.id + " (not downloaded yet)", Status: HealthUnknown, LastError: s.lastError}
	if s.lastError != "" {
		h.Status = HealthFailing
	}
	return h
}

func (s *slot) Attribution() (Attribution, bool) {
	if s.db.Load() == nil {
		return Attribution{}, false
	}
	return AttributionFor(s.ed.vendor)
}

// NewManager loads the databases that are already on disk. It makes no
// request; call Refresh or Run for that.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.Dir == "" {
		cfg.Dir = filepath.Join("data", "geoip")
	}
	if len(cfg.Order) == 0 {
		cfg.Order = []string{SourceMaxMind, SourceDBIP, SourceIPinfo}
	}
	if cfg.CheckInterval <= 0 {
		cfg.CheckInterval = 6 * time.Hour
	}
	if cfg.DownloadTimeout <= 0 {
		cfg.DownloadTimeout = 20 * time.Minute
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = DefaultUserAgent
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.DBIPDownloadURL == "" {
		cfg.DBIPDownloadURL = "https://download.db-ip.com/free"
	}
	if cfg.DBIPPageURL == "" {
		cfg.DBIPPageURL = "https://db-ip.com/db/download"
	}
	if cfg.MaxMindURL == "" {
		cfg.MaxMindURL = "https://download.maxmind.com/geoip/databases"
	}
	if cfg.IPinfoURL == "" {
		cfg.IPinfoURL = "https://ipinfo.io/data"
	}
	if cfg.minSize == nil {
		cfg.minSize = func(e edition) int64 { return e.minSize }
	}
	if cfg.sleep == nil {
		cfg.sleep = realSleep
	}
	if (cfg.MaxMindAccountID == "") != (cfg.MaxMindLicenseKey == "") {
		return nil, errors.New("geoip: MaxMind needs both account ID and license key")
	}

	m := &Manager{cfg: cfg}
	files := cfg.Files
	if len(files) == 0 && !cfg.AutoDownload {
		found, err := filepath.Glob(filepath.Join(cfg.Dir, "*.mmdb"))
		if err != nil {
			return nil, fmt.Errorf("geoip: list %s: %w", cfg.Dir, err)
		}
		sort.Strings(found)
		files = found
	}
	for _, path := range files {
		db, err := OpenMMDB(MMDBConfig{Path: path, Now: cfg.Now, Logger: cfg.Logger})
		if err != nil {
			_ = m.Close()
			return nil, err
		}
		m.files = append(m.files, db)
	}

	if cfg.AutoDownload {
		if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
			_ = m.Close()
			return nil, fmt.Errorf("geoip: data directory: %w", err)
		}
		if len(cfg.Files) == 0 {
			m.slots = append(m.slots, &slot{ed: editionDBIPCity}, &slot{ed: editionDBIPASN})
		}
		if cfg.MaxMindAccountID != "" {
			m.slots = append(m.slots, &slot{ed: editionGeoLite2City}, &slot{ed: editionGeoLite2ASN})
		}
		if cfg.IPinfoToken != "" {
			m.slots = append(m.slots, &slot{ed: editionIPinfoLite})
		}
		m.removeTemp()
		for _, s := range m.slots {
			m.loadExisting(s)
		}
	}
	return m, nil
}

// removeTemp deletes downloads a previous process did not finish.
func (m *Manager) removeTemp() {
	stale, _ := filepath.Glob(filepath.Join(m.cfg.Dir, "*.mmdb.tmp"))
	for _, path := range stale {
		_ = os.Remove(path)
	}
}

// versions lists the files of an edition, newest first.
func (m *Manager) versions(ed edition) []string {
	found, _ := filepath.Glob(filepath.Join(m.cfg.Dir, ed.id+"-*.mmdb"))
	sort.Sort(sort.Reverse(sort.StringSlice(found)))
	return found
}

func (m *Manager) versionOf(ed edition, path string) string {
	return strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), ed.id+"-"), ".mmdb")
}

func (m *Manager) loadExisting(s *slot) {
	for _, path := range m.versions(s.ed) {
		if err := m.activate(s, path); err != nil {
			m.cfg.Logger.Warn("geoip database on disk is not usable", "path", path, "error", err)
			continue
		}
		return
	}
}

// activate serves path from the slot.
func (m *Manager) activate(s *slot, path string) error {
	if db := s.db.Load(); db != nil {
		if err := db.Swap(path); err != nil {
			return err
		}
	} else {
		// The manager decides when the file changes, so the provider does
		// not need to watch it.
		db, err := OpenMMDB(MMDBConfig{Path: path, ReloadCheck: -1, Now: m.cfg.Now, Logger: m.cfg.Logger})
		if err != nil {
			return err
		}
		if db.Schema() != s.ed.schema {
			_ = db.Close()
			return fmt.Errorf("geoip: %s holds a %s database, expected %s", path, db.Schema(), s.ed.schema)
		}
		s.db.Store(db)
	}
	s.mu.Lock()
	s.version = m.versionOf(s.ed, path)
	s.mu.Unlock()
	return nil
}

// Providers returns the providers in vendor order, location databases before
// ASN databases within a vendor. The slice is fixed for the life of the
// manager; a provider whose database is still downloading answers
// ErrUnavailable.
func (m *Manager) Providers() []Provider {
	type ranked struct {
		p      Provider
		vendor int
		kind   int
		seq    int
	}
	rank := func(vendor string) int {
		if i := slices.Index(m.cfg.Order, vendor); i >= 0 {
			return i
		}
		return len(m.cfg.Order)
	}
	kind := func(s Schema) int {
		if s == SchemaDBIPASN || s == SchemaGeoLite2ASN {
			return 1
		}
		return 0
	}
	var all []ranked
	for _, f := range m.files {
		all = append(all, ranked{f, rank(f.Name()), kind(f.Schema()), len(all)})
	}
	for _, s := range m.slots {
		all = append(all, ranked{s, rank(s.ed.vendor), kind(s.ed.schema), len(all)})
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].vendor != all[j].vendor {
			return all[i].vendor < all[j].vendor
		}
		if all[i].kind != all[j].kind {
			return all[i].kind < all[j].kind
		}
		return all[i].seq < all[j].seq
	})
	out := make([]Provider, len(all))
	for i, r := range all {
		out[i] = r.p
	}
	return out
}

// Attributions returns the credits required by the databases that are loaded
// right now, one per vendor.
func (m *Manager) Attributions() []Attribution {
	return collectAttributions(m.Providers())
}

func collectAttributions(providers []Provider) []Attribution {
	var out []Attribution
	seen := map[string]bool{}
	for _, p := range providers {
		a, ok := p.(Attributor)
		if !ok {
			continue
		}
		attr, ok := a.Attribution()
		if !ok || seen[attr.Source] {
			continue
		}
		seen[attr.Source] = true
		out = append(out, attr)
	}
	return out
}

// DatabaseStatus describes one database for the operations center.
type DatabaseStatus struct {
	Edition      string // "dbip-city-lite", or "file" for an operator file
	Vendor       string
	Managed      bool
	Path         string
	Version      string
	DatabaseType string
	Build        time.Time
	// Checksum says how the file was verified: "sha1 verified",
	// "sha256 verified", or why it could not be.
	Checksum    string
	LastError   string
	NextAttempt time.Time
	Health      HealthStatus
}

// Status lists every database, loaded or not.
func (m *Manager) Status() []DatabaseStatus {
	var out []DatabaseStatus
	for _, f := range m.files {
		h := f.Health()
		out = append(out, DatabaseStatus{
			Edition: "file", Vendor: f.Name(), Path: f.Path(), DatabaseType: f.DatabaseType(),
			Build: f.Build(), LastError: h.LastError, Health: h.Status,
		})
	}
	for _, s := range m.slots {
		st := DatabaseStatus{Edition: s.ed.id, Vendor: s.ed.vendor, Managed: true}
		h := s.Health()
		st.Health = h.Status
		if db := s.db.Load(); db != nil {
			st.Path, st.Build, st.DatabaseType = db.Path(), db.Build(), db.DatabaseType()
		}
		s.mu.Lock()
		st.Version, st.Checksum, st.LastError, st.NextAttempt = s.version, s.checksum, s.lastError, s.nextAttempt
		s.mu.Unlock()
		out = append(out, st)
	}
	return out
}

// Close releases every database.
func (m *Manager) Close() error {
	var errs []error
	for _, f := range m.files {
		errs = append(errs, f.Close())
	}
	for _, s := range m.slots {
		if db := s.db.Load(); db != nil {
			errs = append(errs, db.Close())
		}
	}
	return errors.Join(errs...)
}

// Run refreshes now and then every CheckInterval until ctx ends. Errors are
// logged; the loaded databases keep serving.
func (m *Manager) Run(ctx context.Context) {
	for {
		if err := m.Refresh(ctx); err != nil && ctx.Err() == nil {
			m.cfg.Logger.Warn("geoip database refresh failed", "error", err)
		}
		if err := m.cfg.sleep(ctx, m.cfg.CheckInterval); err != nil {
			return
		}
	}
}

// Refresh downloads every managed database that is missing or due. One
// failing edition does not stop the others. The returned error joins the
// failures.
func (m *Manager) Refresh(ctx context.Context) error {
	if !m.cfg.AutoDownload {
		return nil
	}
	m.refresh.Lock()
	defer m.refresh.Unlock()

	var errs []error
	for _, s := range m.slots {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now := m.cfg.Now()
		s.mu.Lock()
		blocked := now.Before(s.nextAttempt)
		s.mu.Unlock()
		if blocked {
			continue
		}
		err := m.refreshSlot(ctx, s)
		s.mu.Lock()
		switch {
		case err == nil:
			s.lastError = ""
		case errors.Is(err, errNotPublished):
			// The new edition is not out yet. Not an error; look again
			// later.
			s.nextAttempt = now.Add(12 * time.Hour)
			err = nil
		default:
			err = fmt.Errorf("geoip: %s: %s", s.ed.id, redact(err.Error(), m.cfg.IPinfoToken, m.cfg.MaxMindLicenseKey))
			s.lastError = err.Error()
			s.nextAttempt = now.Add(time.Hour)
		}
		s.mu.Unlock()
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

var errNotPublished = errors.New("edition not published yet")

// source says where an edition comes from and what is known about its
// checksums before the download.
type source struct {
	version string
	url     string
	auth    func(*http.Request)
	format  string // "gzip", "tar.gz" or "raw"
	// checksum fetches the published checksum. kind is "sha1" or "sha256";
	// of is "file" for the unpacked database or "download" for the bytes on
	// the wire.
	checksum func(ctx context.Context) (sum, kind, of string, err error)
}

func (m *Manager) refreshSlot(ctx context.Context, s *slot) error {
	now := m.cfg.Now().UTC()
	s.mu.Lock()
	current := s.version
	s.mu.Unlock()
	loaded := s.db.Load() != nil

	switch s.ed.vendor {
	case SourceDBIP:
		// DB-IP publishes one edition per month under a dated name.
		month := now.Format("2006-01")
		if loaded && current >= month {
			return nil
		}
		err := m.install(ctx, s, m.dbipSource(s.ed, month))
		if errors.Is(err, errNotPublished) && !loaded {
			// First days of a month on a fresh installation: take last
			// month's edition instead of having nothing.
			return m.install(ctx, s, m.dbipSource(s.ed, now.AddDate(0, -1, -now.Day()+1).Format("2006-01")))
		}
		return err
	case SourceMaxMind, SourceIPinfo:
		// The file name carries the day of the download. MaxMind releases
		// GeoLite2 City twice a week and its license requires old versions
		// to go within 30 days; IPinfo Lite is rebuilt daily. Weekly keeps
		// both well inside their limits (30 and 10 downloads a day).
		if loaded {
			if day, err := time.Parse("20060102", current); err == nil && now.Sub(day) < 7*24*time.Hour {
				return nil
			}
		}
		version := now.Format("20060102")
		if s.ed.vendor == SourceMaxMind {
			return m.install(ctx, s, m.maxmindSource(s.ed, version))
		}
		return m.install(ctx, s, m.ipinfoSource(version))
	}
	return fmt.Errorf("no download source for %s", s.ed.id)
}

func (m *Manager) dbipSource(ed edition, month string) source {
	name := ed.id + "-" + month + ".mmdb.gz" // dbip-city-lite-2026-12.mmdb.gz
	page := "ip-to-city-lite"
	if ed.schema == SchemaDBIPASN {
		page = "ip-to-asn-lite"
	}
	return source{
		version: month,
		url:     strings.TrimRight(m.cfg.DBIPDownloadURL, "/") + "/" + name,
		format:  "gzip",
		checksum: func(ctx context.Context) (string, string, string, error) {
			sum, err := m.dbipPublishedSHA1(ctx, strings.TrimRight(m.cfg.DBIPPageURL, "/")+"/"+page, name)
			return sum, "sha1", "file", err
		},
	}
}

func (m *Manager) maxmindSource(ed edition, version string) source {
	id := "GeoLite2-City"
	if ed.schema == SchemaGeoLite2ASN {
		id = "GeoLite2-ASN"
	}
	base := strings.TrimRight(m.cfg.MaxMindURL, "/") + "/" + id + "/download?suffix=tar.gz"
	auth := func(r *http.Request) { r.SetBasicAuth(m.cfg.MaxMindAccountID, m.cfg.MaxMindLicenseKey) }
	return source{
		version: version,
		url:     base,
		auth:    auth,
		format:  "tar.gz",
		checksum: func(ctx context.Context) (string, string, string, error) {
			body, err := m.getSmall(ctx, base+".sha256", auth)
			if err != nil {
				return "", "", "", err
			}
			fields := strings.Fields(string(body))
			if len(fields) == 0 || !isHex(fields[0], 64) {
				return "", "", "", errors.New("no SHA-256 in the checksum file")
			}
			return strings.ToLower(fields[0]), "sha256", "download", nil
		},
	}
}

func (m *Manager) ipinfoSource(version string) source {
	base := strings.TrimRight(m.cfg.IPinfoURL, "/") + "/ipinfo_lite.mmdb"
	token := "?token=" + url.QueryEscape(m.cfg.IPinfoToken)
	return source{
		version: version,
		url:     base + token,
		format:  "raw",
		checksum: func(ctx context.Context) (string, string, string, error) {
			body, err := m.getSmall(ctx, base+"/checksums"+token, nil)
			if err != nil {
				return "", "", "", err
			}
			var doc struct {
				Checksums struct {
					SHA256 string `json:"sha256"`
				} `json:"checksums"`
			}
			if err := json.Unmarshal(body, &doc); err != nil || !isHex(doc.Checksums.SHA256, 64) {
				return "", "", "", errors.New("no SHA-256 in the checksum document")
			}
			return strings.ToLower(doc.Checksums.SHA256), "sha256", "file", nil
		},
	}
}

func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

var sha1InPage = regexp.MustCompile(`(?i)SHA1SUM</dt>\s*<dd[^>]*>\s*([0-9a-f]{40})\s*</dd>`)

// dbipPublishedSHA1 reads the SHA-1 of the unpacked database from the DB-IP
// download page. DB-IP has no checksum file; the page lists the sums in a
// block right before the download link of each format. If the page links a
// different edition than the one asked for, or its layout changed, there is
// no checksum to compare with.
func (m *Manager) dbipPublishedSHA1(ctx context.Context, pageURL, fileName string) (string, error) {
	body, err := m.getSmall(ctx, pageURL, nil)
	if err != nil {
		return "", err
	}
	page := string(body)
	link := strings.Index(page, fileName)
	if link < 0 {
		return "", fmt.Errorf("download page does not list %s", fileName)
	}
	matches := sha1InPage.FindAllStringSubmatch(page[:link], -1)
	if len(matches) == 0 {
		return "", errors.New("download page has no SHA1SUM before the link")
	}
	return strings.ToLower(matches[len(matches)-1][1]), nil
}

func (m *Manager) getSmall(ctx context.Context, target string, auth func(*http.Request)) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", m.cfg.UserAgent)
	if auth != nil {
		auth(req)
	}
	resp, err := m.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusError{Status: resp.StatusCode}
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

// maxDatabaseBytes bounds an unpacked database. It stops a decompression
// bomb from filling the disk.
const maxDatabaseBytes = 4 << 30

// install downloads an edition next to the current one, verifies it and only
// then switches over. The previous file is deleted after the switch.
func (m *Manager) install(ctx context.Context, s *slot, src source) error {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.DownloadTimeout)
	defer cancel()

	final := filepath.Join(m.cfg.Dir, s.ed.id+"-"+src.version+".mmdb")
	tmp := final + ".tmp"
	defer os.Remove(tmp)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", m.cfg.UserAgent)
	if src.auth != nil {
		src.auth(req)
	}
	resp, err := m.cfg.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return errNotPublished
	case resp.StatusCode != http.StatusOK:
		return &httpStatusError{Status: resp.StatusCode, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), m.cfg.Now())}
	}

	downloadSum := sha256.New()
	fileSHA1, fileSHA256 := sha1.New(), sha256.New()
	size, err := unpack(io.TeeReader(resp.Body, downloadSum), src.format, tmp, fileSHA1, fileSHA256)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if lower := m.cfg.minSize(s.ed); size < lower {
		return fmt.Errorf("database is %d bytes, expected at least %d", size, lower)
	}

	checksum := "no checksum published"
	if src.checksum != nil {
		want, kind, of, err := src.checksum(ctx)
		switch {
		case err != nil:
			checksum = "published checksum not available: " + redact(err.Error(), m.cfg.IPinfoToken, m.cfg.MaxMindLicenseKey)
			m.cfg.Logger.Warn("geoip checksum could not be fetched, continuing with the other checks",
				"edition", s.ed.id, "error", checksum)
		default:
			var got string
			switch {
			case of == "download":
				got = hex.EncodeToString(downloadSum.Sum(nil))
			case kind == "sha1":
				got = hex.EncodeToString(fileSHA1.Sum(nil))
			default:
				got = hex.EncodeToString(fileSHA256.Sum(nil))
			}
			if got != want {
				return fmt.Errorf("%s mismatch: published %s, got %s", kind, want, got)
			}
			checksum = kind + " verified"
		}
	}

	var currentBuild time.Time
	if db := s.db.Load(); db != nil {
		currentBuild = db.Build()
	}
	if err := validateDatabase(tmp, s.ed, currentBuild, m.cfg.Now()); err != nil {
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		return err
	}
	if err := m.activate(s, final); err != nil {
		return err
	}
	s.mu.Lock()
	s.checksum = checksum
	s.mu.Unlock()
	for _, old := range m.versions(s.ed) {
		if old != final {
			if err := os.Remove(old); err != nil {
				m.cfg.Logger.Warn("old geoip database could not be removed", "path", old, "error", err)
			}
		}
	}
	m.cfg.Logger.Info("geoip database installed", "edition", s.ed.id, "version", src.version, "bytes", size, "checksum", checksum)
	if m.onInstall != nil {
		m.onInstall()
	}
	return nil
}

// unpack writes the database contained in r to path and feeds the written
// bytes to the hashes.
func unpack(r io.Reader, format, path string, hashes ...hash.Hash) (int64, error) {
	var src io.Reader
	switch format {
	case "raw":
		src = r
	case "gzip":
		zr, err := gzip.NewReader(r)
		if err != nil {
			return 0, err
		}
		defer zr.Close()
		src = zr
	case "tar.gz":
		zr, err := gzip.NewReader(r)
		if err != nil {
			return 0, err
		}
		defer zr.Close()
		tr := tar.NewReader(zr)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				return 0, errors.New("archive contains no .mmdb file")
			}
			if err != nil {
				return 0, err
			}
			if hdr.Typeflag == tar.TypeReg && strings.HasSuffix(hdr.Name, ".mmdb") {
				break
			}
		}
		src = tr
	default:
		return 0, fmt.Errorf("unknown format %q", format)
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	writers := []io.Writer{f}
	for _, h := range hashes {
		writers = append(writers, h)
	}
	n, err := io.Copy(io.MultiWriter(writers...), io.LimitReader(src, maxDatabaseBytes+1))
	if err == nil && n > maxDatabaseBytes {
		err = errors.New("database is larger than 4 GiB")
	}
	if err == nil {
		// Read to the end so that the hash of the download covers the whole
		// body, including what follows the database in an archive.
		_, err = io.Copy(io.Discard, r)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// probeAddresses are looked up in a new database. The lookups only have to
// run without error; the addresses do not have to be found.
var probeAddresses = []netip.Addr{
	netip.MustParseAddr("8.8.8.8"),
	netip.MustParseAddr("1.1.1.1"),
	netip.MustParseAddr("193.0.6.139"),
	netip.MustParseAddr("2001:4860:4860::8888"),
}

// validateDatabase checks a downloaded file before it replaces the current
// one: it opens, has the expected type, is not older than what is loaded,
// and its records decode. Files up to 32 MiB get the full structural check
// of the MMDB library; for larger ones that takes too long, so the first
// records of the tree and a few lookups are decoded instead.
func validateDatabase(path string, ed edition, currentBuild, now time.Time) error {
	reader, err := openReader(path)
	if err != nil {
		return fmt.Errorf("new database does not open: %w", err)
	}
	defer reader.Close()
	meta := reader.Metadata
	if schema, ok := DetectSchema(meta.DatabaseType); !ok || schema != ed.schema {
		return fmt.Errorf("new database has type %q, expected a %s database", meta.DatabaseType, ed.schema)
	}
	if meta.NodeCount == 0 {
		return errors.New("new database is empty")
	}
	build := meta.BuildTime()
	if build.After(now.Add(48 * time.Hour)) {
		return fmt.Errorf("new database claims to be built in the future (%s)", build.UTC().Format(time.DateOnly))
	}
	if !currentBuild.IsZero() && build.Before(currentBuild) {
		return fmt.Errorf("new database (built %s) is older than the loaded one (built %s)",
			build.UTC().Format(time.DateOnly), currentBuild.UTC().Format(time.DateOnly))
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.Size() <= 32<<20 {
		if err := reader.Verify(); err != nil {
			return fmt.Errorf("new database is corrupt: %w", err)
		}
		return nil
	}
	checked := 0
	for res := range reader.Networks() {
		var rec any
		if err := res.Decode(&rec); err != nil {
			return fmt.Errorf("new database is corrupt: %w", err)
		}
		if checked++; checked >= 2000 {
			break
		}
	}
	for _, ip := range probeAddresses {
		res := reader.Lookup(ip)
		if err := res.Err(); err != nil {
			return fmt.Errorf("new database is corrupt: lookup %s: %w", ip, err)
		}
		var rec any
		if res.Found() {
			if err := res.Decode(&rec); err != nil {
				return fmt.Errorf("new database is corrupt: decode %s: %w", ip, err)
			}
		}
	}
	return nil
}
