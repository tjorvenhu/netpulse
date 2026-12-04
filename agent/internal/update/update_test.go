package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

type release struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

func newRelease(t *testing.T) release {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return release{priv: priv, pub: pub}
}

// artifact signs a manifest for data and returns the artifact entry.
func (r release) artifact(t *testing.T, version, os, arch, url string, data []byte) protocol.ReleaseArtifact {
	t.Helper()
	sum := sha256.Sum256(data)
	m := protocol.ReleaseManifest{Version: version, OS: os, Arch: arch, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return protocol.ReleaseArtifact{
		OS: os, Arch: arch, URL: url, SHA256: m.SHA256, Size: m.Size, Manifest: raw,
		Signature: protocol.Sign(r.priv, protocol.ReleaseSigningMessage(raw)), KeyID: protocol.KeyFingerprint(r.pub),
	}
}

func (r release) info(t *testing.T, version, url string, data []byte) protocol.ReleaseInfo {
	return protocol.ReleaseInfo{
		Version: version, Channel: "stable", MinProtocol: 1,
		Artifacts: []protocol.ReleaseArtifact{
			r.artifact(t, version, "linux", "arm64", strings.Replace(url, "amd64", "arm64", 1), data),
			r.artifact(t, version, "linux", "amd64", url, data),
		},
	}
}

func testUpdater(t *testing.T, r release, o Options) *Updater {
	t.Helper()
	if o.StateDir == "" {
		o.StateDir = t.TempDir()
	}
	if o.Version == "" {
		o.Version = "1.4.0"
	}
	if o.Keys == nil {
		o.Keys = []ed25519.PublicKey{r.pub}
	}
	if o.Hosts == nil {
		o.Hosts = []string{"example.com"}
	}
	o.GOOS, o.GOARCH = "linux", "amd64"
	return New(o)
}

func TestCheck(t *testing.T) {
	r := newRelease(t)
	stranger := newRelease(t)
	data := []byte("the new agent")
	url := "https://example.com/v1.5.0/netpulse-agent-linux-amd64"

	tests := []struct {
		name  string
		info  func() protocol.ReleaseInfo
		opts  Options
		class string // "" for success, "not newer" for ErrNotNewer
	}{
		{"valid", func() protocol.ReleaseInfo { return r.info(t, "1.5.0", url, data) }, Options{}, ""},
		{"same version", func() protocol.ReleaseInfo { return r.info(t, "1.4.0", url, data) }, Options{}, "not newer"},
		{"downgrade", func() protocol.ReleaseInfo { return r.info(t, "1.3.9", url, data) }, Options{}, ClassDowngrade},
		{"downgrade allowed by the operator", func() protocol.ReleaseInfo { return r.info(t, "1.3.9", url, data) }, Options{AllowDowngrade: true}, ""},
		{"pre-release of the running version is older", func() protocol.ReleaseInfo { return r.info(t, "1.4.0-rc.1", url, data) }, Options{}, ClassDowngrade},
		{"development build never updates", func() protocol.ReleaseInfo { return r.info(t, "1.5.0", url, data) }, Options{Version: "dev"}, ClassVersion},
		{"version is no semantic version", func() protocol.ReleaseInfo {
			i := r.info(t, "1.5.0", url, data)
			i.Version = "latest"
			return i
		}, Options{}, ClassVersion},
		{"needs a newer protocol", func() protocol.ReleaseInfo {
			i := r.info(t, "1.5.0", url, data)
			i.MinProtocol = protocol.Version + 1
			return i
		}, Options{}, ClassProtocol},
		{"no build for this platform", func() protocol.ReleaseInfo {
			i := r.info(t, "1.5.0", url, data)
			i.Artifacts = i.Artifacts[:1]
			return i
		}, Options{}, ClassPlatform},
		{"http URL", func() protocol.ReleaseInfo {
			return r.info(t, "1.5.0", "http://example.com/v1.5.0/netpulse-agent-linux-amd64", data)
		}, Options{}, ClassURL},
		{"host not on the list", func() protocol.ReleaseInfo {
			return r.info(t, "1.5.0", "https://downloads.attacker.example/netpulse-agent-linux-amd64", data)
		}, Options{}, ClassURL},
		{"credentials in the URL", func() protocol.ReleaseInfo {
			return r.info(t, "1.5.0", "https://user:pw@example.com/netpulse-agent-linux-amd64", data)
		}, Options{}, ClassURL},
		{"too large", func() protocol.ReleaseInfo { return r.info(t, "1.5.0", url, data) }, Options{MaxBytes: 4}, ClassSize},
		{"signed by another key", func() protocol.ReleaseInfo { return stranger.info(t, "1.5.0", url, data) }, Options{}, ClassSignature},
		{"no release key known", func() protocol.ReleaseInfo { return r.info(t, "1.5.0", url, data) }, Options{Keys: []ed25519.PublicKey{}}, ClassSignature},
		{"unsigned", func() protocol.ReleaseInfo {
			i := r.info(t, "1.5.0", url, data)
			i.Artifacts[1].Signature = ""
			return i
		}, Options{}, ClassSignature},
		{"checksum in the entry differs from the signed one", func() protocol.ReleaseInfo {
			i := r.info(t, "1.5.0", url, data)
			i.Artifacts[1].SHA256 = strings.Repeat("0", 64)
			return i
		}, Options{}, ClassManifest},
		{"signed manifest of another version", func() protocol.ReleaseInfo {
			i := r.info(t, "1.5.0", url, data)
			i.Artifacts[1] = r.artifact(t, "1.4.5", "linux", "amd64", url, data)
			return i
		}, Options{}, ClassManifest},
		{"signed manifest of another platform", func() protocol.ReleaseInfo {
			i := r.info(t, "1.5.0", url, data)
			arm := i.Artifacts[0]
			i.Artifacts[1].Manifest, i.Artifacts[1].Signature = arm.Manifest, arm.Signature
			return i
		}, Options{}, ClassManifest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := testUpdater(t, r, tt.opts)
			c, err := u.Check(tt.info())
			switch tt.class {
			case "":
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				if c.Artifact.Arch != "amd64" || c.Manifest.Size != int64(len(data)) {
					t.Fatalf("candidate = %+v", c)
				}
			case "not newer":
				if !errors.Is(err, ErrNotNewer) {
					t.Fatalf("err = %v, want ErrNotNewer", err)
				}
			default:
				if got := ClassOf(err); err == nil || got != tt.class {
					t.Fatalf("err = %v (class %s), want class %s", err, got, tt.class)
				}
			}
		})
	}
}

// server serves release files over TLS. Every connection of the updater is
// routed to it, whatever host the URL names.
type server struct {
	srv   *httptest.Server
	files map[string][]byte
	hits  map[string]int
}

func newServer(t *testing.T) *server {
	s := &server{files: map[string][]byte{}, hits: map[string]int{}}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits[r.URL.Path]++
		switch {
		case strings.HasPrefix(r.URL.Path, "/redirect/"):
			http.Redirect(w, r, strings.TrimPrefix(r.URL.Path, "/redirect/")+"?"+r.URL.RawQuery, http.StatusFound)
			return
		case strings.HasPrefix(r.URL.Path, "/chunked/"):
			// No Content-Length: the updater must stop at the signed size.
			w.(http.Flusher).Flush()
			_, _ = w.Write(s.files[strings.TrimPrefix(r.URL.Path, "/chunked")])
			return
		}
		data, ok := s.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *server) options(o Options) Options {
	addr := s.srv.Listener.Addr().String()
	o.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	roots := s.srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	o.TLSRoots = func() *x509.CertPool { return roots }
	return o
}

func TestDownload(t *testing.T) {
	r := newRelease(t)
	data := bytes.Repeat([]byte("agent binary "), 1000)
	s := newServer(t)
	s.files["/good"] = data
	s.files["/tampered"] = append([]byte("X"), data[1:]...)
	s.files["/long"] = append(append([]byte{}, data...), "trailing bytes"...)

	tests := []struct {
		name  string
		url   string
		hosts []string
		class string
	}{
		{"downloaded", "https://example.com/good", nil, ""},
		{"same length, other content", "https://example.com/tampered", nil, ClassSHA256},
		{"announced size differs", "https://example.com/long", nil, ClassSize},
		{"more bytes than signed without a length", "https://example.com/chunked/long", nil, ClassSize},
		{"not found", "https://example.com/missing", nil, ClassDownload},
		{"redirect to an allowed host", "https://example.com/redirect/https://127.0.0.1/good", []string{"example.com", "127.0.0.1"}, ""},
		{"redirect to a host not on the list", "https://example.com/redirect/https://127.0.0.1/good", nil, ClassURL},
		{"redirect to http", "https://example.com/redirect/http://example.com/good", nil, ClassURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := testUpdater(t, r, s.options(Options{Hosts: tt.hosts}))
			c, err := u.Check(protocol.ReleaseInfo{Version: "1.5.0", Artifacts: []protocol.ReleaseArtifact{r.artifact(t, "1.5.0", "linux", "amd64", tt.url, data)}})
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			path, err := u.Download(context.Background(), c)
			if tt.class != "" {
				if ClassOf(err) != tt.class {
					t.Fatalf("err = %v, want class %s", err, tt.class)
				}
				entries, _ := os.ReadDir(u.Dir())
				if len(entries) != 0 {
					t.Fatalf("a refused download left files behind: %v", entries)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, data) || filepath.Base(path) != slotFile("1.5.0") {
				t.Fatalf("file %s: %d bytes, %v", path, len(got), err)
			}
			if st, _ := os.Stat(path); os.PathSeparator == '/' && st.Mode().Perm() != 0o700 {
				t.Fatalf("mode %v", st.Mode().Perm())
			}
		})
	}
}

// stage downloads and stages a release in u.
func stage(t *testing.T, r release, s *server, u *Updater, version string, data []byte) {
	t.Helper()
	s.files["/"+version] = data
	c, err := u.Check(protocol.ReleaseInfo{Version: version, Artifacts: []protocol.ReleaseArtifact{r.artifact(t, version, "linux", "amd64", "https://example.com/"+version, data)}})
	if err != nil {
		t.Fatal(err)
	}
	path, err := u.Download(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Stage(c, path); err != nil {
		t.Fatal(err)
	}
}

func TestStagePrepareRollback(t *testing.T) {
	r := newRelease(t)
	s := newServer(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	launch := func(dir, installed string) LaunchOptions {
		return LaunchOptions{StateDir: dir, Version: installed, Keys: []ed25519.PublicKey{r.pub}, GOOS: "linux", GOARCH: "amd64", Now: clock}
	}
	slotPath := func(dir, v string) string { return filepath.Join(dir, "update", slotFile(v)) }

	type step struct {
		installed string // version of the installed binary running Prepare
		confirm   bool   // the started slot confirms itself afterwards
		wantRun   string // version Prepare starts, "" for the installed binary
	}
	tests := []struct {
		name       string
		staged     []string // releases staged one after another, each confirmed before the next
		lastUnconf bool     // the last staged release is not confirmed by staging
		tamper     bool     // the binary of the last staged release is changed on disk
		steps      []step
		wantReport string
		wantFailed string
	}{
		{
			name: "new release starts and confirms", staged: []string{"1.5.0"}, lastUnconf: true,
			steps:      []step{{"1.4.0", true, "1.5.0"}, {"1.4.0", false, "1.5.0"}, {"1.4.0", false, "1.5.0"}},
			wantReport: protocol.UpdateUpdated,
		},
		{
			name: "release that never confirms is rolled back to the installed binary", staged: []string{"1.5.0"}, lastUnconf: true,
			steps:      []step{{"1.4.0", false, "1.5.0"}, {"1.4.0", false, "1.5.0"}, {"1.4.0", false, ""}, {"1.4.0", false, ""}},
			wantReport: protocol.UpdateRolledBack, wantFailed: "1.5.0",
		},
		{
			name: "rollback to the previous confirmed release", staged: []string{"1.5.0", "1.6.0"}, lastUnconf: true,
			steps:      []step{{"1.4.0", false, "1.6.0"}, {"1.4.0", false, "1.6.0"}, {"1.4.0", false, "1.5.0"}, {"1.4.0", false, "1.5.0"}},
			wantReport: protocol.UpdateRolledBack, wantFailed: "1.6.0",
		},
		{
			name: "binary changed on disk is refused", staged: []string{"1.5.0"}, lastUnconf: true, tamper: true,
			steps:      []step{{"1.4.0", false, ""}},
			wantReport: protocol.UpdateRolledBack, wantFailed: "1.5.0",
		},
		{
			name: "installed binary updated by hand wins", staged: []string{"1.5.0"},
			steps:      []step{{"1.5.0", false, ""}, {"1.4.0", false, ""}},
			wantReport: protocol.UpdateUpdated,
		},
		{
			name: "development build runs itself", staged: []string{"1.5.0"},
			steps:      []step{{"dev", false, ""}},
			wantReport: protocol.UpdateUpdated,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			u := testUpdater(t, r, s.options(Options{StateDir: dir}))
			for i, v := range tt.staged {
				stage(t, r, s, u, v, []byte("binary "+v))
				if i < len(tt.staged)-1 || !tt.lastUnconf {
					if ok, err := u.Confirm(v); !ok || err != nil {
						t.Fatalf("confirm %s: %v %v", v, ok, err)
					}
				}
			}
			if tt.tamper {
				last := tt.staged[len(tt.staged)-1]
				if err := os.WriteFile(slotPath(dir, last), []byte("binary X.X.X"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for i, st := range tt.steps {
				l, err := Prepare(launch(dir, st.installed))
				if err != nil {
					t.Fatalf("step %d: %v", i, err)
				}
				if l.Version != st.wantRun {
					t.Fatalf("step %d: runs %q, want %q (notes %v)", i, l.Version, st.wantRun, l.Notes)
				}
				if st.wantRun != "" {
					if l.Path != slotPath(dir, st.wantRun) {
						t.Fatalf("step %d: path %s", i, l.Path)
					}
					if _, err := os.Stat(l.Path); err != nil {
						t.Fatalf("step %d: %v", i, err)
					}
				}
				if st.confirm {
					if _, err := u.Confirm(st.wantRun); err != nil {
						t.Fatal(err)
					}
				}
			}
			status, err := LoadStatus(dir)
			if err != nil {
				t.Fatal(err)
			}
			if status.Report == nil || status.Report.State != tt.wantReport {
				t.Fatalf("report = %+v, want %s", status.Report, tt.wantReport)
			}
			if tt.wantFailed != "" && !status.IsFailed(tt.wantFailed) {
				t.Fatalf("failed = %v, want %s", status.Failed, tt.wantFailed)
			}
			if tt.wantFailed != "" {
				if _, err := os.Stat(slotPath(dir, tt.wantFailed)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("the abandoned binary is still there: %v", err)
				}
			}
			entries, _ := os.ReadDir(filepath.Join(dir, "update"))
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".") {
					t.Fatalf("temporary file left behind: %s", e.Name())
				}
			}
		})
	}
}

func TestStageKeepsOnlyCurrentAndPrevious(t *testing.T) {
	r := newRelease(t)
	s := newServer(t)
	dir := t.TempDir()
	u := testUpdater(t, r, s.options(Options{StateDir: dir}))
	for _, v := range []string{"1.5.0", "1.6.0", "1.7.0"} {
		stage(t, r, s, u, v, []byte("binary "+v))
		if _, err := u.Confirm(v); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(u.Dir())
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != slotFile("1.6.0")+","+slotFile("1.7.0")+",status.json" {
		t.Fatalf("files = %v", names)
	}
	st, _ := LoadStatus(dir)
	if st.Current.Version != "1.7.0" || st.Previous.Version != "1.6.0" || !st.Current.Confirmed {
		t.Fatalf("status = %+v / %+v", st.Current, st.Previous)
	}

	// A failed attempt is reported but does not touch the slots.
	rep := u.Fail("1.8.0", &Failure{Class: ClassSHA256, Err: errors.New("x")})
	st, _ = LoadStatus(dir)
	if rep.State != protocol.UpdateFailed || rep.Error != ClassSHA256 || st.Report.Version != "1.8.0" || st.Current.Version != "1.7.0" {
		t.Fatalf("after a failure: report %+v status %+v", rep, st.Current)
	}

	// The installed binary could not execute the slot.
	if err := Abandon(dir, "1.7.0", ClassExec, time.Now()); err != nil {
		t.Fatal(err)
	}
	st, _ = LoadStatus(dir)
	if st.Current == nil || st.Current.Version != "1.6.0" || st.Report.State != protocol.UpdateRolledBack || st.Report.Error != ClassExec {
		t.Fatalf("after exec failure: %+v %+v", st.Current, st.Report)
	}
}

func TestSlotOf(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "update"), 0o700); err != nil {
		t.Fatal(err)
	}
	tests := map[string]string{
		filepath.Join(dir, "update", slotFile("1.5.0")):        "1.5.0",
		filepath.Join(dir, "update", slotFile("1.5.0-rc.1")):   "1.5.0-rc.1",
		filepath.Join(dir, "update", slotFile("latest")):       "",
		filepath.Join(dir, slotFile("1.5.0")):                  "",
		filepath.Join(dir, "update", "sub", slotFile("1.5.0")): "",
		"/usr/local/bin/netpulse-agent":                        "",
	}
	if runtime.GOOS == "windows" {
		// The suffix is part of the name, the case of the directory is not.
		tests[filepath.Join(dir, "update", "netpulse-agent-1.5.0")] = ""
		tests[filepath.Join(strings.ToUpper(dir), "UPDATE", slotFile("1.5.0"))] = "1.5.0"
	}
	for exe, want := range tests {
		if got := slotOf(dir, exe); got != want {
			t.Errorf("slotOf(%s) = %q, want %q", exe, got, want)
		}
	}
}
