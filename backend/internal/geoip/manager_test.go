package geoip

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// downloadServer stands in for download.db-ip.com, db-ip.com,
// download.maxmind.com and ipinfo.io.
type downloadServer struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	requests []string
	// dbip maps a file name such as "dbip-city-lite-2026-12.mmdb.gz" to the
	// unpacked database.
	dbip map[string][]byte
	// pageSHA1 overrides the checksum shown on the download page.
	pageSHA1 map[string]string
	pageDown bool
	// maxmind maps an edition ID such as "GeoLite2-City" to the database.
	maxmind       map[string][]byte
	maxmindSHA256 map[string]string
	ipinfo        []byte
	ipinfoSHA256  string
}

const (
	testAccountID  = "123456"
	testLicenseKey = "license-key-secret"
	testToken      = "ipinfo-token-secret"
)

func newDownloadServer(t *testing.T) *downloadServer {
	s := &downloadServer{
		t: t, dbip: map[string][]byte{}, pageSHA1: map[string]string{},
		maxmind: map[string][]byte{}, maxmindSHA256: map[string]string{},
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	return s
}

func gz(data []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(data)
	_ = w.Close()
	return buf.Bytes()
}

// maxmindArchive packs a database the way MaxMind does: a dated directory
// with license files next to the .mmdb.
func maxmindArchive(edition string, db []byte) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	dir := edition + "_20261201/"
	for _, f := range []struct {
		name string
		data []byte
	}{
		{dir + "COPYRIGHT.txt", []byte("Database and Contents Copyright (c) MaxMind, Inc.")},
		{dir + "LICENSE.txt", []byte("Use of this MaxMind product is governed by the GeoLite End User License Agreement.")},
		{dir + edition + ".mmdb", db},
	} {
		_ = tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.data)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(f.data)
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

func sha1Hex(data []byte) string   { s := sha1.Sum(data); return hex.EncodeToString(s[:]) }
func sha256Hex(data []byte) string { s := sha256.Sum256(data); return hex.EncodeToString(s[:]) }

func (s *downloadServer) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/free/"):
		db, ok := s.dbip[strings.TrimPrefix(path, "/free/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(gz(db))

	case strings.HasPrefix(path, "/db/download/"):
		if s.pageDown {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		// The page shows the current edition only, like the real one.
		kind := strings.TrimSuffix(strings.TrimPrefix(path, "/db/download/ip-to-"), "-lite")
		var names []string
		for name := range s.dbip {
			if strings.HasPrefix(name, "dbip-"+kind+"-lite-") {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			http.NotFound(w, r)
			return
		}
		sort.Strings(names)
		name := names[len(names)-1]
		sum := sha1Hex(s.dbip[name])
		if override, ok := s.pageSHA1[name]; ok {
			sum = override
		}
		// Same structure as testdata/dbip/ip-to-asn-lite_excerpt.html.
		fmt.Fprintf(w, `<div class="card"><dl class="card-body"><dt>Format</dt><dd>CSV</dd>
			<dt>MD5SUM</dt><dd class="small">8e68b423fc18a515836d5b2d985e5e24</dd>
			<dt>SHA1SUM</dt>
			<dd class="small">a3c2ba998d20b803bdf49303ee37f67fd4220e84</dd></dl>
			<a href='https://download.db-ip.com/free/%s' class='btn'>CSV</a></div>
			<div class="card"><dl class="card-body"><dt>Format</dt><dd>MMDB</dd>
			<dt>MD5SUM</dt><dd class="small">983d8fd3a2f05b0fb691fd7a08c5426a</dd>
			<dt>SHA1SUM</dt>
			<dd class="small">%s</dd></dl>
			<a href='https://download.db-ip.com/free/%s' class='btn'>MMDB</a></div>`,
			strings.Replace(name, ".mmdb.gz", ".csv.gz", 1), sum, name)

	case strings.HasPrefix(path, "/geoip/databases/"):
		user, pass, ok := r.BasicAuth()
		if !ok || user != testAccountID || pass != testLicenseKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		edition := strings.TrimSuffix(strings.TrimPrefix(path, "/geoip/databases/"), "/download")
		db, ok := s.maxmind[edition]
		if !ok {
			http.NotFound(w, r)
			return
		}
		archive := maxmindArchive(edition, db)
		switch r.URL.Query().Get("suffix") {
		case "tar.gz":
			_, _ = w.Write(archive)
		case "tar.gz.sha256":
			sum := sha256Hex(archive)
			if override, ok := s.maxmindSHA256[edition]; ok {
				sum = override
			}
			fmt.Fprintf(w, "%s  %s_20261201.tar.gz\n", sum, edition)
		default:
			http.NotFound(w, r)
		}

	case path == "/data/ipinfo_lite.mmdb":
		if r.URL.Query().Get("token") != testToken {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		// "Requests to https://ipinfo.io/data/... return an HTTP 302
		// redirect to a short-lived signed URL."
		http.Redirect(w, r, "/cdn/signed/ipinfo_lite.mmdb", http.StatusFound)
	case path == "/cdn/signed/ipinfo_lite.mmdb":
		if s.ipinfo == nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(s.ipinfo)
	case path == "/data/ipinfo_lite.mmdb/checksums":
		if r.URL.Query().Get("token") != testToken {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		sum := sha256Hex(s.ipinfo)
		if s.ipinfoSHA256 != "" {
			sum = s.ipinfoSHA256
		}
		fmt.Fprintf(w, `{"checksums": {"md5": "x", "sha1": "y", "sha256": %q}}`, sum)

	default:
		http.NotFound(w, r)
	}
}

func (s *downloadServer) set(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

func (s *downloadServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *downloadServer) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func cityDB(city string, build time.Time) []byte {
	return newMMDB("DBIP-City-Lite", build.Unix()).
		add("193.0.0.0/21", dbipCityRecord("EU", "NL", "North Holland", city, 52.37, 4.89)).bytes()
}

func asnDB(name string, build time.Time) []byte {
	return newMMDB("DBIP-ASN-Lite (compat=GeoLite2-ASN)", build.Unix()).
		add("193.0.0.0/21", asnRecord(3333, name)).bytes()
}

type managerTest struct {
	t       *testing.T
	server  *downloadServer
	clock   *fakeClock
	dir     string
	manager *Manager
}

func newManagerTest(t *testing.T, mutate func(*ManagerConfig)) *managerTest {
	t.Helper()
	mt := &managerTest{t: t, server: newDownloadServer(t), clock: newFakeClock(), dir: t.TempDir()}
	mt.open(mutate)
	return mt
}

// open builds a manager on the test's directory, as a restarted process
// would.
func (mt *managerTest) open(mutate func(*ManagerConfig)) {
	mt.t.Helper()
	if mt.manager != nil {
		_ = mt.manager.Close()
	}
	cfg := ManagerConfig{
		Dir:             mt.dir,
		AutoDownload:    true,
		Now:             mt.clock.Now,
		DBIPDownloadURL: mt.server.srv.URL + "/free",
		DBIPPageURL:     mt.server.srv.URL + "/db/download",
		MaxMindURL:      mt.server.srv.URL + "/geoip/databases",
		IPinfoURL:       mt.server.srv.URL + "/data",
		minSize:         func(edition) int64 { return 0 },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	m, err := NewManager(cfg)
	if err != nil {
		mt.t.Fatal(err)
	}
	mt.manager = m
	mt.t.Cleanup(func() { _ = m.Close() })
}

func (mt *managerTest) files() []string {
	mt.t.Helper()
	entries, err := os.ReadDir(mt.dir)
	if err != nil {
		mt.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// lookup asks every provider and returns the city and the AS name found.
func (mt *managerTest) lookup() (city, asName string) {
	mt.t.Helper()
	for _, p := range mt.manager.Providers() {
		rec, err := p.Lookup(context.Background(), publicIP)
		if err != nil {
			continue
		}
		if rec.City != "" {
			city = rec.City
		}
		if rec.ASName != "" {
			asName = rec.ASName
		}
	}
	return city, asName
}

func (mt *managerTest) status(edition string) DatabaseStatus {
	mt.t.Helper()
	for _, st := range mt.manager.Status() {
		if st.Edition == edition {
			return st
		}
	}
	mt.t.Fatalf("no status for %s", edition)
	return DatabaseStatus{}
}

func TestDBIPChecksumFromRealPage(t *testing.T) {
	// The excerpt is from https://db-ip.com/db/download/ip-to-asn-lite as
	// served on 2026-12-03. The SHA-1 was compared with the unpacked file
	// of that day: it matched.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(fixture(t, "dbip/ip-to-asn-lite_excerpt.html"))
	}))
	defer srv.Close()
	m, err := NewManager(ManagerConfig{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	got, err := m.dbipPublishedSHA1(ctx, srv.URL, "dbip-asn-lite-2026-12.mmdb.gz")
	if err != nil || got != "3676b2c5b9f79112809a7338ad95c38186782224" {
		t.Errorf("MMDB checksum = %q, %v", got, err)
	}
	got, err = m.dbipPublishedSHA1(ctx, srv.URL, "dbip-asn-lite-2026-12.csv.gz")
	if err != nil || got != "a3c2ba998d20b803bdf49303ee37f67fd4220e84" {
		t.Errorf("CSV checksum = %q, %v", got, err)
	}
	// The page shows only the current edition.
	if _, err := m.dbipPublishedSHA1(ctx, srv.URL, "dbip-asn-lite-2026-11.mmdb.gz"); err == nil {
		t.Error("checksum returned for an edition the page does not list")
	}
}

func TestManagerDownloadsDBIPWhenNothingIsConfigured(t *testing.T) {
	mt := newManagerTest(t, nil)
	build := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2026-12.mmdb.gz"] = cityDB("Amsterdam", build)
		mt.server.dbip["dbip-asn-lite-2026-12.mmdb.gz"] = asnDB("RIPE NCC", build)
	})
	ctx := context.Background()

	// Before the first download: providers exist, answer "unavailable", and
	// nothing was requested.
	providers := mt.manager.Providers()
	if len(providers) != 2 {
		t.Fatalf("%d providers, want 2", len(providers))
	}
	for _, p := range providers {
		if _, err := p.Lookup(ctx, publicIP); !errors.Is(err, ErrUnavailable) {
			t.Errorf("lookup before download: %v, want ErrUnavailable", err)
		}
		if h := p.Health(); h.Status != HealthUnknown {
			t.Errorf("health before download = %+v", h)
		}
	}
	if len(mt.manager.Attributions()) != 0 {
		t.Error("attribution for a database that is not loaded")
	}
	if mt.server.count() != 0 {
		t.Fatalf("NewManager made requests: %v", mt.server.log())
	}

	installs := 0
	mt.manager.onInstall = func() { installs++ }
	if err := mt.manager.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if got := mt.files(); !slices.Equal(got, []string{"dbip-asn-lite-2026-12.mmdb", "dbip-city-lite-2026-12.mmdb"}) {
		t.Errorf("files = %v", got)
	}
	if city, as := mt.lookup(); city != "Amsterdam" || as != "RIPE NCC" {
		t.Errorf("lookup after download = %q, %q", city, as)
	}
	if installs != 2 {
		t.Errorf("onInstall called %d times, want 2", installs)
	}
	for _, ed := range []string{"dbip-city-lite", "dbip-asn-lite"} {
		st := mt.status(ed)
		if st.Version != "2026-12" || st.Checksum != "sha1 verified" || st.LastError != "" || !st.Build.Equal(build) ||
			st.Health != HealthOK || !st.Managed || st.Vendor != SourceDBIP {
			t.Errorf("status of %s = %+v", ed, st)
		}
	}
	attrs := mt.manager.Attributions()
	if len(attrs) != 1 || attrs[0].Source != SourceDBIP || attrs[0].Text != "IP Geolocation by DB-IP" {
		t.Errorf("attributions = %+v", attrs)
	}

	// Nothing is due: no request.
	before := mt.server.count()
	mt.clock.Advance(20 * 24 * time.Hour)
	if err := mt.manager.Refresh(ctx); err != nil || mt.server.count() != before {
		t.Errorf("refresh in the same month: %v, %d requests", err, mt.server.count()-before)
	}

	// A restarted process finds the files and needs no download.
	mt.open(nil)
	if city, as := mt.lookup(); city != "Amsterdam" || as != "RIPE NCC" {
		t.Errorf("lookup after restart = %q, %q", city, as)
	}
	if err := mt.manager.Refresh(ctx); err != nil || mt.server.count() != before {
		t.Errorf("refresh after restart: %v, %d requests", err, mt.server.count()-before)
	}
}

func TestManagerMonthlyRefresh(t *testing.T) {
	mt := newManagerTest(t, nil)
	dec := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	jan := time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC)
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2026-12.mmdb.gz"] = cityDB("Amsterdam", dec)
		mt.server.dbip["dbip-asn-lite-2026-12.mmdb.gz"] = asnDB("old name", dec)
	})
	ctx := context.Background()
	if err := mt.manager.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	// New month, but DB-IP has not published yet: keep serving, no error,
	// and do not ask again for half a day.
	mt.clock.Advance(29 * 24 * time.Hour) // 2027-01-01 12:00
	if err := mt.manager.Refresh(ctx); err != nil {
		t.Fatalf("refresh before publication: %v", err)
	}
	if city, _ := mt.lookup(); city != "Amsterdam" {
		t.Errorf("city = %q", city)
	}
	if st := mt.status("dbip-city-lite"); st.Version != "2026-12" || st.LastError != "" || st.Health != HealthOK {
		t.Errorf("status before publication = %+v", st)
	}
	before := mt.server.count()
	mt.clock.Advance(6 * time.Hour)
	_ = mt.manager.Refresh(ctx)
	if mt.server.count() != before {
		t.Errorf("asked again %d times within 12 h", mt.server.count()-before)
	}

	// Published: download, verify, switch, delete the old edition.
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2027-01.mmdb.gz"] = cityDB("Haarlem", jan)
		mt.server.dbip["dbip-asn-lite-2027-01.mmdb.gz"] = asnDB("new name", jan)
	})
	mt.clock.Advance(7 * time.Hour)
	if err := mt.manager.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if city, as := mt.lookup(); city != "Haarlem" || as != "new name" {
		t.Errorf("lookup after the monthly refresh = %q, %q", city, as)
	}
	if got := mt.files(); !slices.Equal(got, []string{"dbip-asn-lite-2027-01.mmdb", "dbip-city-lite-2027-01.mmdb"}) {
		t.Errorf("files = %v", got)
	}
	if st := mt.status("dbip-city-lite"); st.Version != "2027-01" || !st.Build.Equal(jan) || st.Checksum != "sha1 verified" {
		t.Errorf("status = %+v", st)
	}
}

func TestManagerFreshInstallBeforePublication(t *testing.T) {
	mt := newManagerTest(t, nil)
	nov := time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC)
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2026-11.mmdb.gz"] = cityDB("Amsterdam", nov)
		mt.server.dbip["dbip-asn-lite-2026-11.mmdb.gz"] = asnDB("RIPE NCC", nov)
	})
	if err := mt.manager.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := mt.files(); !slices.Equal(got, []string{"dbip-asn-lite-2026-11.mmdb", "dbip-city-lite-2026-11.mmdb"}) {
		t.Errorf("files = %v", got)
	}
	// The page lists November, the request was for November: verified.
	if st := mt.status("dbip-city-lite"); st.Version != "2026-11" || st.Checksum != "sha1 verified" {
		t.Errorf("status = %+v", st)
	}
}

func TestManagerKeepsPreviousFileWhenTheNewOneIsBad(t *testing.T) {
	dec := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	jan := time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC)
	const janCity = "dbip-city-lite-2027-01.mmdb.gz"

	tests := []struct {
		name    string
		break_  func(s *downloadServer)
		minSize int64
		wantErr string
	}{
		{
			name: "checksum mismatch",
			break_: func(s *downloadServer) {
				s.dbip[janCity] = cityDB("Haarlem", jan)
				s.pageSHA1[janCity] = strings.Repeat("0", 40)
			},
			wantErr: "sha1 mismatch",
		},
		{
			name:    "not a database",
			break_:  func(s *downloadServer) { s.dbip[janCity] = []byte("<html>Service temporarily unavailable</html>") },
			wantErr: "does not open",
		},
		{
			name:    "truncated database",
			break_:  func(s *downloadServer) { db := cityDB("Haarlem", jan); s.dbip[janCity] = db[:len(db)/3] },
			wantErr: "does not open",
		},
		{
			name:    "wrong kind of database",
			break_:  func(s *downloadServer) { s.dbip[janCity] = asnDB("RIPE NCC", jan) },
			wantErr: "expected a dbip-city database",
		},
		{
			name:    "older than the loaded one",
			break_:  func(s *downloadServer) { s.dbip[janCity] = cityDB("Haarlem", dec.Add(-24*time.Hour)) },
			wantErr: "older than the loaded one",
		},
		{
			name:    "built in the future",
			break_:  func(s *downloadServer) { s.dbip[janCity] = cityDB("Haarlem", jan.AddDate(1, 0, 0)) },
			wantErr: "built in the future",
		},
		{
			name:    "implausibly small",
			break_:  func(s *downloadServer) { s.dbip[janCity] = cityDB("Haarlem", jan) },
			minSize: 1 << 20,
			wantErr: "expected at least",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			minSize := int64(0)
			mt := newManagerTest(t, func(c *ManagerConfig) {
				c.minSize = func(edition) int64 { return minSize }
			})
			mt.server.set(func() {
				mt.server.dbip["dbip-city-lite-2026-12.mmdb.gz"] = cityDB("Amsterdam", dec)
				mt.server.dbip["dbip-asn-lite-2026-12.mmdb.gz"] = asnDB("RIPE NCC", dec)
			})
			ctx := context.Background()
			if err := mt.manager.Refresh(ctx); err != nil {
				t.Fatal(err)
			}

			mt.clock.Advance(30 * 24 * time.Hour)
			minSize = tt.minSize
			mt.server.set(func() {
				mt.server.dbip["dbip-asn-lite-2027-01.mmdb.gz"] = asnDB("new name", jan)
				tt.break_(mt.server)
			})
			err := mt.manager.Refresh(ctx)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) || !strings.Contains(err.Error(), "dbip-city-lite") {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			// The city database is the old one, and still on disk. The ASN
			// database next to it was fine and is updated.
			if city, as := mt.lookup(); city != "Amsterdam" || (tt.minSize == 0 && as != "new name") {
				t.Errorf("lookup = %q, %q", city, as)
			}
			files := mt.files()
			if !slices.Contains(files, "dbip-city-lite-2026-12.mmdb") || slices.Contains(files, "dbip-city-lite-2027-01.mmdb") {
				t.Errorf("files = %v", files)
			}
			for _, f := range files {
				if strings.HasSuffix(f, ".tmp") {
					t.Errorf("temporary file left behind: %s", f)
				}
			}
			st := mt.status("dbip-city-lite")
			if st.Version != "2026-12" || !strings.Contains(st.LastError, tt.wantErr) || st.Health != HealthDegraded {
				t.Errorf("status = %+v", st)
			}

			// No hammering: the next attempt waits an hour.
			before := mt.server.count()
			mt.clock.Advance(30 * time.Minute)
			_ = mt.manager.Refresh(ctx)
			if mt.server.count() != before {
				t.Errorf("%d requests within the hour after a failure", mt.server.count()-before)
			}

			// Once the vendor serves a good file, it is taken.
			minSize = 0
			mt.server.set(func() {
				mt.server.dbip[janCity] = cityDB("Haarlem", jan)
				delete(mt.server.pageSHA1, janCity)
			})
			mt.clock.Advance(31 * time.Minute)
			if err := mt.manager.Refresh(ctx); err != nil {
				t.Fatalf("refresh after the vendor fixed the file: %v", err)
			}
			if city, _ := mt.lookup(); city != "Haarlem" {
				t.Errorf("city after recovery = %q", city)
			}
			if st := mt.status("dbip-city-lite"); st.LastError != "" || st.Health != HealthOK || st.Version != "2027-01" {
				t.Errorf("status after recovery = %+v", st)
			}
		})
	}
}

func TestManagerDefaultSizeCheck(t *testing.T) {
	// With the real lower bounds a fixture of a few hundred bytes is
	// refused.
	mt := newManagerTest(t, func(c *ManagerConfig) { c.minSize = nil })
	now := mt.clock.Now()
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2026-12.mmdb.gz"] = cityDB("Amsterdam", now)
		mt.server.dbip["dbip-asn-lite-2026-12.mmdb.gz"] = asnDB("RIPE NCC", now)
	})
	err := mt.manager.Refresh(context.Background())
	if err == nil || !strings.Contains(err.Error(), "expected at least 20971520") || !strings.Contains(err.Error(), "expected at least 1048576") {
		t.Errorf("error = %v", err)
	}
	if got := mt.files(); len(got) != 0 {
		t.Errorf("files = %v", got)
	}
}

func TestManagerWithoutPublishedChecksum(t *testing.T) {
	mt := newManagerTest(t, nil)
	now := mt.clock.Now()
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2026-12.mmdb.gz"] = cityDB("Amsterdam", now)
		mt.server.dbip["dbip-asn-lite-2026-12.mmdb.gz"] = asnDB("RIPE NCC", now)
		mt.server.pageDown = true
	})
	if err := mt.manager.Refresh(context.Background()); err != nil {
		t.Fatalf("a missing checksum must not stop the installation: %v", err)
	}
	if city, _ := mt.lookup(); city != "Amsterdam" {
		t.Errorf("city = %q", city)
	}
	st := mt.status("dbip-city-lite")
	if !strings.HasPrefix(st.Checksum, "published checksum not available") || st.Health != HealthOK {
		t.Errorf("status = %+v", st)
	}
}

func TestManagerAutoDownloadOff(t *testing.T) {
	now := newFakeClock().Now()
	t.Run("no requests, databases from the directory", func(t *testing.T) {
		mt := newManagerTest(t, func(c *ManagerConfig) {
			c.AutoDownload = false
			c.MaxMindAccountID, c.MaxMindLicenseKey, c.IPinfoToken = testAccountID, testLicenseKey, testToken
		})
		if len(mt.manager.Providers()) != 0 {
			t.Errorf("providers without databases: %d", len(mt.manager.Providers()))
		}
		// An operator copies files into the directory by hand.
		if err := os.WriteFile(filepath.Join(mt.dir, "city.mmdb"), cityDB("Amsterdam", now), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mt.dir, "asn.mmdb"), asnDB("RIPE NCC", now), 0o644); err != nil {
			t.Fatal(err)
		}
		mt.open(func(c *ManagerConfig) { c.AutoDownload = false })
		if city, as := mt.lookup(); city != "Amsterdam" || as != "RIPE NCC" {
			t.Errorf("lookup = %q, %q", city, as)
		}
		if err := mt.manager.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		mt.manager.Run(cancelled())
		if mt.server.count() != 0 {
			t.Errorf("requests with auto-download off: %v", mt.server.log())
		}
		if got := mt.files(); !slices.Equal(got, []string{"asn.mmdb", "city.mmdb"}) {
			t.Errorf("files = %v", got)
		}
		if a := mt.manager.Attributions(); len(a) != 1 || a[0].Source != SourceDBIP {
			t.Errorf("attributions = %+v", a)
		}
	})

	t.Run("configured files replace the DB-IP download", func(t *testing.T) {
		own := filepath.Join(t.TempDir(), "own-city.mmdb")
		geolite := newMMDB("GeoLite2-City", now.Unix()).
			add("193.0.0.0/21", geoliteCityRecord("EU", "NL", "NH", "North Holland", "Amsterdam", 52.37, 4.89, 20, "Europe/Amsterdam"))
		geolite.write(t, own)
		mt := newManagerTest(t, func(c *ManagerConfig) { c.Files = []string{own} })
		if err := mt.manager.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if mt.server.count() != 0 {
			t.Errorf("requests although a database is configured: %v", mt.server.log())
		}
		providers := mt.manager.Providers()
		if len(providers) != 1 || providers[0].Name() != SourceMaxMind {
			t.Fatalf("providers = %v", providers)
		}
		st := mt.manager.Status()
		if len(st) != 1 || st[0].Edition != "file" || st[0].Managed || st[0].DatabaseType != "GeoLite2-City" || st[0].Path != own {
			t.Errorf("status = %+v", st)
		}
		if a := mt.manager.Attributions(); len(a) != 1 || a[0].Source != SourceMaxMind {
			t.Errorf("attributions = %+v", a)
		}
		if _, err := os.Stat(own); err != nil {
			t.Errorf("operator file was touched: %v", err)
		}
	})

	t.Run("a configured file that does not open is an error", func(t *testing.T) {
		_, err := NewManager(ManagerConfig{Dir: t.TempDir(), Files: []string{filepath.Join(t.TempDir(), "missing.mmdb")}})
		if err == nil {
			t.Error("no error for a missing configured file")
		}
	})
}

func cancelled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestManagerMaxMind(t *testing.T) {
	now := newFakeClock().Now() // 2026-12-03 12:00 UTC
	cityV1 := newMMDB("GeoLite2-City", now.Add(-48*time.Hour).Unix()).
		add("193.0.0.0/21", geoliteCityRecord("EU", "NL", "NH", "North Holland", "Amsterdam", 52.37, 4.89, 20, "Europe/Amsterdam")).bytes()
	asnV1 := newMMDB("GeoLite2-ASN", now.Add(-48*time.Hour).Unix()).add("193.0.0.0/21", asnRecord(3333, "RIPE-NCC")).bytes()

	mt := newManagerTest(t, func(c *ManagerConfig) {
		c.MaxMindAccountID, c.MaxMindLicenseKey = testAccountID, testLicenseKey
	})
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2026-12.mmdb.gz"] = cityDB("Amsterdam (Centrum)", now)
		mt.server.dbip["dbip-asn-lite-2026-12.mmdb.gz"] = asnDB("RIPE NCC", now)
		mt.server.maxmind["GeoLite2-City"] = cityV1
		mt.server.maxmind["GeoLite2-ASN"] = asnV1
	})
	ctx := context.Background()
	if err := mt.manager.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"dbip-asn-lite-2026-12.mmdb", "dbip-city-lite-2026-12.mmdb", "geolite2-asn-20261203.mmdb", "geolite2-city-20261203.mmdb"}
	if got := mt.files(); !slices.Equal(got, want) {
		t.Errorf("files = %v", got)
	}
	// Default order: MaxMind before DB-IP, location before ASN.
	var order []string
	for _, st := range mt.manager.Status() {
		order = append(order, st.Edition)
	}
	providers := mt.manager.Providers()
	if len(providers) != 4 || providers[0].Name() != SourceMaxMind || providers[1].Name() != SourceMaxMind ||
		providers[2].Name() != SourceDBIP || providers[3].Name() != SourceDBIP {
		t.Errorf("provider order wrong (status order %v)", order)
	}
	rec, err := providers[0].Lookup(ctx, publicIP)
	if err != nil || rec.City != "Amsterdam" || rec.AccuracyKm != 20 || rec.RegionCode != "NH" {
		t.Errorf("GeoLite2 City lookup = %+v, %v", rec, err)
	}
	for _, ed := range []string{"geolite2-city", "geolite2-asn"} {
		if st := mt.status(ed); st.Checksum != "sha256 verified" || st.Version != "20261203" || st.Vendor != SourceMaxMind {
			t.Errorf("status of %s = %+v", ed, st)
		}
	}
	var sources []string
	for _, a := range mt.manager.Attributions() {
		sources = append(sources, a.Source)
	}
	if !slices.Equal(sources, []string{SourceMaxMind, SourceDBIP}) {
		t.Errorf("attributions = %v", sources)
	}

	// Within a week nothing is fetched again.
	before := mt.server.count()
	mt.clock.Advance(6 * 24 * time.Hour)
	if err := mt.manager.Refresh(ctx); err != nil || mt.server.count() != before {
		t.Errorf("refresh after six days: %v, %d requests", err, mt.server.count()-before)
	}

	// After a week: new download. A wrong checksum keeps the old file.
	mt.clock.Advance(2 * 24 * time.Hour) // 2026-12-11
	cityV2 := newMMDB("GeoLite2-City", mt.clock.Now().Add(-24*time.Hour).Unix()).
		add("193.0.0.0/21", geoliteCityRecord("EU", "NL", "NH", "North Holland", "Haarlem", 52.38, 4.64, 20, "Europe/Amsterdam")).bytes()
	mt.server.set(func() {
		mt.server.maxmind["GeoLite2-City"] = cityV2
		mt.server.maxmindSHA256["GeoLite2-City"] = strings.Repeat("a", 64)
	})
	err = mt.manager.Refresh(ctx)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("error = %v, want sha256 mismatch", err)
	}
	if rec, _ := providers[0].Lookup(ctx, publicIP); rec.City != "Amsterdam" {
		t.Errorf("city after a rejected download = %q", rec.City)
	}
	if files := mt.files(); !slices.Contains(files, "geolite2-city-20261203.mmdb") || !slices.Contains(files, "geolite2-asn-20261211.mmdb") {
		t.Errorf("files = %v", files)
	}
	mt.server.set(func() { delete(mt.server.maxmindSHA256, "GeoLite2-City") })
	mt.clock.Advance(61 * time.Minute)
	if err := mt.manager.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if rec, _ := providers[0].Lookup(ctx, publicIP); rec.City != "Haarlem" {
		t.Errorf("city after the weekly refresh = %q", rec.City)
	}
	if files := mt.files(); slices.Contains(files, "geolite2-city-20261203.mmdb") {
		t.Errorf("old edition not removed: %v", files)
	}
}

func TestManagerMaxMindCredentials(t *testing.T) {
	if _, err := NewManager(ManagerConfig{Dir: t.TempDir(), MaxMindAccountID: "1"}); err == nil {
		t.Error("account ID without license key accepted")
	}
	mt := newManagerTest(t, func(c *ManagerConfig) {
		c.MaxMindAccountID, c.MaxMindLicenseKey = testAccountID, "wrong-key-value"
	})
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2026-12.mmdb.gz"] = cityDB("Amsterdam", mt.clock.Now())
		mt.server.dbip["dbip-asn-lite-2026-12.mmdb.gz"] = asnDB("RIPE NCC", mt.clock.Now())
	})
	err := mt.manager.Refresh(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("error = %v, want HTTP 401", err)
	}
	if strings.Contains(err.Error(), "wrong-key-value") {
		t.Errorf("license key in the error: %v", err)
	}
	for _, st := range mt.manager.Status() {
		if st.Vendor == SourceMaxMind && (st.Health != HealthFailing || strings.Contains(st.LastError, "wrong-key-value")) {
			t.Errorf("status = %+v", st)
		}
	}
}

func TestManagerIPinfo(t *testing.T) {
	now := newFakeClock().Now()
	lite := newMMDB("ipinfo bundle_location_lite.mmdb", now.Unix()).
		add("193.0.0.0/21", ipinfoLiteRecord("EU", "NL", "AS3333", "RIPE NCC", "ripe.net")).bytes()

	mt := newManagerTest(t, func(c *ManagerConfig) {
		c.IPinfoToken = testToken
		c.Order = []string{SourceIPinfo, SourceDBIP}
	})
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2026-12.mmdb.gz"] = cityDB("Amsterdam", now)
		mt.server.dbip["dbip-asn-lite-2026-12.mmdb.gz"] = asnDB("RIPE NCC", now)
		mt.server.ipinfo = lite
	})
	ctx := context.Background()
	if err := mt.manager.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	providers := mt.manager.Providers()
	if len(providers) != 3 || providers[0].Name() != SourceIPinfo {
		t.Fatalf("configured order not applied")
	}
	rec, err := providers[0].Lookup(ctx, publicIP)
	if err != nil || rec.Country != "NL" || rec.ASN != 3333 {
		t.Errorf("IPinfo Lite lookup = %+v, %v", rec, err)
	}
	if st := mt.status("ipinfo-lite"); st.Checksum != "sha256 verified" || st.Version != "20261203" {
		t.Errorf("status = %+v", st)
	}
	if !slices.Contains(mt.files(), "ipinfo-lite-20261203.mmdb") {
		t.Errorf("files = %v", mt.files())
	}

	// A wrong token: the error names the problem, not the token.
	bad := newManagerTest(t, func(c *ManagerConfig) {
		c.IPinfoToken = "other-token-secret"
	})
	err = bad.manager.Refresh(ctx)
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("error = %v, want HTTP 403", err)
	}

	// A connection error carries the URL with the token in it. It must not
	// reach logs or the status page.
	down := newManagerTest(t, func(c *ManagerConfig) {
		c.IPinfoToken = testToken
		c.IPinfoURL = "http://127.0.0.1:1/data"
	})
	err = down.manager.Refresh(ctx)
	if err == nil {
		t.Fatal("no error from an unreachable server")
	}
	if strings.Contains(err.Error(), testToken) || !strings.Contains(err.Error(), "REDACTED") {
		t.Errorf("token leaked or not redacted: %v", err)
	}
	if st := down.status("ipinfo-lite"); strings.Contains(st.LastError, testToken) {
		t.Errorf("token in the status: %+v", st)
	}
}

func TestManagerStartupPicksNewestUsableFile(t *testing.T) {
	dir := t.TempDir()
	now := newFakeClock().Now()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("dbip-city-lite-2026-10.mmdb", cityDB("October", now.AddDate(0, -2, 0)))
	write("dbip-city-lite-2026-11.mmdb", cityDB("November", now.AddDate(0, -1, 0)))
	write("dbip-city-lite-2026-12.mmdb", []byte("half a download"))    // newest, but broken
	write("dbip-asn-lite-2026-12.mmdb", cityDB("Wrong kind", now))     // a city database under the ASN name
	write("dbip-asn-lite-2026-11.mmdb.tmp", []byte("left by a crash")) // unfinished download

	mt := &managerTest{t: t, server: newDownloadServer(t), clock: newFakeClock(), dir: dir}
	mt.open(nil)
	if city, as := mt.lookup(); city != "November" || as != "" {
		t.Errorf("lookup = %q, %q; want the newest file that opens", city, as)
	}
	if st := mt.status("dbip-city-lite"); st.Version != "2026-11" {
		t.Errorf("status = %+v", st)
	}
	if st := mt.status("dbip-asn-lite"); st.Version != "" || st.Path != "" {
		t.Errorf("a city database was accepted as ASN database: %+v", st)
	}
	if slices.Contains(mt.files(), "dbip-asn-lite-2026-11.mmdb.tmp") {
		t.Error("stale temporary file not removed")
	}
	if mt.server.count() != 0 {
		t.Errorf("startup made requests: %v", mt.server.log())
	}
}

func TestManagerRun(t *testing.T) {
	mt := newManagerTest(t, nil)
	mt.server.set(func() {
		mt.server.dbip["dbip-city-lite-2026-12.mmdb.gz"] = cityDB("Amsterdam", mt.clock.Now())
		mt.server.dbip["dbip-asn-lite-2026-12.mmdb.gz"] = asnDB("RIPE NCC", mt.clock.Now())
	})
	ctx, cancel := context.WithCancel(context.Background())
	rounds := 0
	mt.manager.cfg.sleep = func(_ context.Context, d time.Duration) error {
		if d != 6*time.Hour {
			t.Errorf("Run waits %v between checks, want 6 h", d)
		}
		mt.clock.Advance(d)
		if rounds++; rounds == 3 {
			cancel()
			return ctx.Err()
		}
		return nil
	}
	done := make(chan struct{})
	go func() {
		mt.manager.Run(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop when the context ended")
	}
	if city, _ := mt.lookup(); city != "Amsterdam" {
		t.Errorf("Run did not download: city %q", city)
	}
	if rounds != 3 {
		t.Errorf("%d rounds", rounds)
	}
}
