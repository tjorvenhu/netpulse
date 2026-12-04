package engine_test

import (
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
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/engine"
	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
	"github.com/tjorvenhu/netpulse/agent/internal/update"
	"github.com/tjorvenhu/netpulse/protocol"
)

// releaseHost serves agent binaries over TLS and signs their manifests with
// a release key.
type releaseHost struct {
	srv  *httptest.Server
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
	data map[string][]byte
}

func newReleaseHost(t *testing.T) *releaseHost {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	h := &releaseHost{priv: priv, pub: pub, data: map[string][]byte{}}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := h.data[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

// release publishes a build of version and returns the release as the
// controller offers it. sign may replace the signing key.
func (h *releaseHost) release(t *testing.T, version string, sign ed25519.PrivateKey) *protocol.ReleaseInfo {
	t.Helper()
	data := []byte("netpulse-agent " + version + strings.Repeat(".", 4096))
	path := "/v" + version + "/netpulse-agent-linux-amd64"
	h.data[path] = data
	sum := sha256.Sum256(data)
	raw, err := json.Marshal(protocol.ReleaseManifest{Version: version, OS: "linux", Arch: "amd64", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	if sign == nil {
		sign = h.priv
	}
	return &protocol.ReleaseInfo{
		Version: version, Channel: "stable", MinProtocol: 1, ReleasedAt: time.Now().UTC(),
		Artifacts: []protocol.ReleaseArtifact{{
			OS: "linux", Arch: "amd64", URL: "https://example.com" + path, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data)),
			Manifest: raw, Signature: protocol.Sign(sign, protocol.ReleaseSigningMessage(raw)), KeyID: protocol.KeyFingerprint(h.pub),
		}},
	}
}

// updater returns an Updater for the state directory whose downloads all
// go to the release host.
func (h *releaseHost) updater(dir, version string) *update.Updater {
	addr := h.srv.Listener.Addr().String()
	roots := h.srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	return update.New(update.Options{
		StateDir: dir, Version: version, Keys: []ed25519.PublicKey{h.pub}, Hosts: []string{"example.com"},
		GOOS: "linux", GOARCH: "amd64",
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
		TLSRoots: func() *x509.CertPool { return roots },
	})
}

func updateKnobs(k *engine.TestKnobs) {
	k.UpdateRetry = time.Hour
	k.UpdateConfirmWithin = 400 * time.Millisecond
}

func waitRun(t *testing.T, ch chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return")
		return nil
	}
}

func TestReleaseAnnouncedOnlyWhenNotInstalling(t *testing.T) {
	ctl := testcontroller.New()
	defer ctl.Close()
	host := newReleaseHost(t)
	ctl.SetRelease(host.release(t, "1.5.0", nil))
	a := startAgent(t, ctl, t.TempDir(), setup{version: "1.4.0", update: engine.UpdateOptions{Reason: "NETPULSE_AUTO_UPDATE is off"}})
	id := node(t, ctl)
	waitHeartbeat(t, ctl, id, "a few heartbeats", func(protocol.HeartbeatRequest) bool { return len(ctl.Node(id).Heartbeats) >= 4 })
	logs := a.logs.String()
	if strings.Count(logs, "does not install it itself") != 1 || !strings.Contains(logs, "NETPULSE_AUTO_UPDATE is off") {
		t.Fatalf("the release must be announced once with the reason:\n%s", logs)
	}
	if n := ctl.Node(id).ReleaseFetches; n != 0 {
		t.Fatalf("an agent that does not install releases fetched one %d times", n)
	}
}

func TestReleaseInstalledAndConfirmed(t *testing.T) {
	ctl := testcontroller.New()
	defer ctl.Close()
	host := newReleaseHost(t)
	dir := t.TempDir()
	ctl.SetRelease(host.release(t, "1.5.0", nil))

	// The installed 1.4.0 stages the release and stops to be restarted.
	runErr := make(chan error, 1)
	a := startAgent(t, ctl, dir, setup{version: "1.4.0", knobs: updateKnobs, runErr: runErr,
		update: engine.UpdateOptions{Updater: host.updater(dir, "1.4.0")}})
	if err := waitRun(t, runErr); !errors.Is(err, engine.ErrRestart) {
		t.Fatalf("Run = %v, want ErrRestart\n%s", err, a.logs.String())
	}
	a.stop()
	id := node(t, ctl)
	if n := ctl.Node(id).ReleaseFetches; n != 1 {
		t.Fatalf("release fetched %d times", n)
	}
	st, err := update.LoadStatus(dir)
	if err != nil || st.Current == nil || st.Current.Version != "1.5.0" || st.Current.Confirmed || st.Report.State != protocol.UpdateStaged {
		t.Fatalf("status after staging: %+v %v", st, err)
	}

	// systemd starts the installed binary, which hands over to the slot.
	l, err := update.Prepare(update.LaunchOptions{StateDir: dir, Version: "1.4.0", Keys: []ed25519.PublicKey{host.pub}, GOOS: "linux", GOARCH: "amd64"})
	if err != nil || l.Version != "1.5.0" {
		t.Fatalf("prepare: %+v %v", l, err)
	}

	// The slot binary runs, reaches the controller and confirms itself.
	before := len(ctl.Node(id).Heartbeats)
	b := startAgent(t, ctl, dir, setup{version: "1.5.0", knobs: updateKnobs,
		update: engine.UpdateOptions{Updater: host.updater(dir, "1.5.0"), RunningSlot: "1.5.0"}})
	hb := waitHeartbeat(t, ctl, id, "the update report", func(hb protocol.HeartbeatRequest) bool {
		return hb.Update != nil && hb.Update.State == protocol.UpdateUpdated
	})
	if hb.Update.Version != "1.5.0" {
		t.Fatalf("report = %+v", hb.Update)
	}
	first := ctl.Node(id).Heartbeats[before]
	if first.Update == nil || first.Update.State != protocol.UpdateStaged {
		t.Fatalf("the first heartbeat of the new version reports %+v, want staged", first.Update)
	}
	// Past the confirmation deadline the slot keeps running.
	time.Sleep(600 * time.Millisecond)
	select {
	case <-b.done:
		t.Fatalf("the confirmed release stopped:\n%s", b.logs.String())
	default:
	}
	b.stop()
	st, _ = update.LoadStatus(dir)
	if !st.Current.Confirmed || st.Current.Starts != 0 {
		t.Fatalf("slot after confirmation: %+v", st.Current)
	}
	if n := ctl.Node(id).ReleaseFetches; n != 1 {
		t.Fatalf("the running release fetched itself again: %d", n)
	}
}

func TestReleaseRefusedIsReportedAndNotRetriedAtOnce(t *testing.T) {
	ctl := testcontroller.New()
	defer ctl.Close()
	host := newReleaseHost(t)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	dir := t.TempDir()
	ctl.SetRelease(host.release(t, "1.5.0", stranger))
	a := startAgent(t, ctl, dir, setup{version: "1.4.0", knobs: updateKnobs, update: engine.UpdateOptions{Updater: host.updater(dir, "1.4.0")}})
	id := node(t, ctl)
	hb := waitHeartbeat(t, ctl, id, "the failure report", func(hb protocol.HeartbeatRequest) bool { return hb.Update != nil })
	if hb.Update.State != protocol.UpdateFailed || hb.Update.Error != update.ClassSignature || hb.Update.Version != "1.5.0" {
		t.Fatalf("report = %+v", hb.Update)
	}
	n := len(ctl.Node(id).Heartbeats)
	waitHeartbeat(t, ctl, id, "more heartbeats", func(protocol.HeartbeatRequest) bool { return len(ctl.Node(id).Heartbeats) >= n+4 })
	if f := ctl.Node(id).ReleaseFetches; f != 1 {
		t.Fatalf("the refused release was fetched %d times", f)
	}
	if !strings.Contains(a.logs.String(), "release refused, the running version stays") {
		t.Fatalf("log:\n%s", a.logs.String())
	}
	st, _ := update.LoadStatus(dir)
	if st.Current != nil {
		t.Fatalf("a refused release was staged: %+v", st.Current)
	}
}

func TestUnconfirmedReleaseExits(t *testing.T) {
	ctl := testcontroller.New()
	defer ctl.Close()
	host := newReleaseHost(t)
	dir := t.TempDir()
	ctl.SetRelease(host.release(t, "1.5.0", nil))
	runErr := make(chan error, 1)
	a := startAgent(t, ctl, dir, setup{version: "1.4.0", knobs: updateKnobs, runErr: runErr, update: engine.UpdateOptions{Updater: host.updater(dir, "1.4.0")}})
	if err := waitRun(t, runErr); !errors.Is(err, engine.ErrRestart) {
		t.Fatalf("Run = %v", err)
	}
	a.stop()

	// The controller is unreachable: the new release cannot confirm itself.
	ctl.SetFail(testcontroller.FailUnavailable, 0)
	runErr = make(chan error, 1)
	b := startAgent(t, ctl, dir, setup{version: "1.5.0", knobs: updateKnobs, runErr: runErr,
		update: engine.UpdateOptions{Updater: host.updater(dir, "1.5.0"), RunningSlot: "1.5.0"}})
	if err := waitRun(t, runErr); !errors.Is(err, engine.ErrUnconfirmed) {
		t.Fatalf("Run = %v, want ErrUnconfirmed\n%s", err, b.logs.String())
	}
	b.stop()
	st, _ := update.LoadStatus(dir)
	if st.Current == nil || st.Current.Confirmed {
		t.Fatalf("slot = %+v", st.Current)
	}
}
