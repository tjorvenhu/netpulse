package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/agent/internal/config"
	"github.com/tjorvenhu/netpulse/agent/internal/sysinfo"
	"github.com/tjorvenhu/netpulse/agent/internal/update"
	"github.com/tjorvenhu/netpulse/protocol"
)

func loadConfig(t *testing.T, env ...string) *config.Config {
	t.Helper()
	cfg, err := config.Load(config.Input{File: emptyConfig(t), Environ: env})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestReleaseKeysetAndHosts(t *testing.T) {
	builtIn, _, _ := ed25519.GenerateKey(rand.Reader)
	extra, _, _ := ed25519.GenerateKey(rand.Reader)
	oldKeys, oldHosts := releaseKeys, updateHosts
	t.Cleanup(func() { releaseKeys, updateHosts = oldKeys, oldHosts })
	releaseKeys = protocol.EncodePublicKey(builtIn)
	updateHosts = "github.com, Release-Assets.githubusercontent.com"

	cfg := loadConfig(t, "NETPULSE_CONTROLLER=https://Agents.Example.org:8443", "NETPULSE_RELEASE_KEY="+protocol.EncodePublicKey(extra)+","+protocol.EncodePublicKey(builtIn))
	keys, err := releaseKeyset(cfg)
	if err != nil || len(keys) != 2 || !keys[0].Equal(builtIn) || !keys[1].Equal(extra) {
		t.Fatalf("keys = %v, %v", keys, err)
	}
	if got := strings.Join(downloadHosts(cfg), ","); got != "agents.example.org,github.com,release-assets.githubusercontent.com" {
		t.Fatalf("default hosts = %s", got)
	}
	cfg = loadConfig(t, "NETPULSE_CONTROLLER=https://agents.example.org", "NETPULSE_UPDATE_HOSTS=mirror.example.net")
	if got := strings.Join(downloadHosts(cfg), ","); got != "mirror.example.net" {
		t.Fatalf("configured hosts replace the defaults: %s", got)
	}
}

func TestUpdateReason(t *testing.T) {
	a := &app{environ: []string{"INVOCATION_ID=abc"}}
	key, _, _ := ed25519.GenerateKey(rand.Reader)
	keys := []ed25519.PublicKey{key}
	if r := a.updateReason(loadConfig(t), keys); !strings.Contains(r, "NETPULSE_AUTO_UPDATE") {
		t.Fatalf("off by default: %q", r)
	}
	on := loadConfig(t, "NETPULSE_AUTO_UPDATE=1")
	r := a.updateReason(on, keys)
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		if !strings.Contains(r, "only available on Linux and Windows") {
			t.Fatalf("on %s: %q", runtime.GOOS, r)
		}
		return
	}
	if r == "" {
		// A test binary has the version "dev": it never installs anything.
		t.Fatal("a development build must not update itself")
	}
	r = (&app{}).updateReason(on, keys)
	if r == "" || (sysinfo.Runtime() == "native" && r != notSupervised) {
		t.Fatalf("without a service manager there is nobody to start the new version: %q", r)
	}
}

// stagedSlot writes a signed slot of version into dir as the updater would.
func stagedSlot(t *testing.T, dir, version string) ed25519.PublicKey {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	data := []byte("#!/bin/false\n" + version)
	if err := os.MkdirAll(filepath.Join(dir, "update"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "update", update.SlotFile(version)), data, 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	m := protocol.ReleaseManifest{Version: version, OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	raw, _ := json.Marshal(m)
	st := &update.Status{Current: &update.Slot{
		Version: version, File: update.SlotFile(version), OS: m.OS, Arch: m.Arch, SHA256: m.SHA256, Size: m.Size,
		Manifest: raw, Signature: protocol.Sign(priv, protocol.ReleaseSigningMessage(raw)),
	}}
	if err := update.SaveStatus(dir, st); err != nil {
		t.Fatal(err)
	}
	return pub
}

func TestHandOver(t *testing.T) {
	oldVersion := version
	t.Cleanup(func() { version = oldVersion })
	version = "1.4.0"
	dir := t.TempDir()
	pub := stagedSlot(t, dir, "1.5.0")
	cfg := loadConfig(t, "NETPULSE_STATE_DIR="+dir)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	var ran []string
	a := &app{environ: []string{"A=1"}, exec: func(_ context.Context, path string, args, env []string) (int, error) {
		ran = append(ran, path+" "+strings.Join(args, " "))
		return 0, errors.New("exec format error")
	}}
	if _, started := a.handOver(context.Background(), cfg, []ed25519.PublicKey{pub}, []string{"run", "--config", "/etc/netpulse/agent.conf"}, log); started {
		t.Fatal("a release that could not be started counts as run")
	}
	want := filepath.Join(dir, "update", update.SlotFile("1.5.0")) + " run --config /etc/netpulse/agent.conf"
	if len(ran) != 1 || ran[0] != want {
		t.Fatalf("exec calls = %q, want %q", ran, want)
	}
	st, err := update.LoadStatus(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Current != nil || !st.IsFailed("1.5.0") || st.Report.State != protocol.UpdateRolledBack || st.Report.Error != update.ClassExec {
		t.Fatalf("after a failed exec: %+v %+v", st.Current, st.Report)
	}

	// Signed by a key the installed binary does not know: never executed.
	dir = t.TempDir()
	stagedSlot(t, dir, "1.5.0")
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	ran = nil
	a.handOver(context.Background(), loadConfig(t, "NETPULSE_STATE_DIR="+dir), []ed25519.PublicKey{other}, []string{"run"}, log)
	if len(ran) != 0 {
		t.Fatalf("a slot with a foreign signature was executed: %q", ran)
	}
}
