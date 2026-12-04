//go:build linux

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/agent/internal/update"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	envHandoverDir = "NETPULSE_TEST_HANDOVER_DIR"
	envHandoverKey = "NETPULSE_TEST_HANDOVER_KEY"
)

// TestHandOverHelper is not a test of its own. TestHandOverExec starts the
// test binary with it as the installed agent 1.4.0, which hands over to the
// staged copy of itself; the copy reports that it runs from the slot.
func TestHandOverHelper(t *testing.T) {
	dir := os.Getenv(envHandoverDir)
	if dir == "" {
		t.Skip("helper process of TestHandOverExec")
	}
	if slot := update.RunningSlot(dir); slot != "" {
		fmt.Println("RUNNING-SLOT", slot)
		os.Exit(0)
	}
	pub, err := protocol.DecodePublicKey(os.Getenv(envHandoverKey))
	if err != nil {
		t.Fatal(err)
	}
	version = "1.4.0"
	a := &app{environ: os.Environ(), stdout: os.Stdout, stderr: os.Stderr}
	a.exec = a.execRelease
	a.handOver(context.Background(), loadConfig(t, "NETPULSE_STATE_DIR="+dir), []ed25519.PublicKey{pub}, []string{"-test.run=^TestHandOverHelper$"},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	fmt.Println("INSTALLED-BINARY-RUNS")
}

// TestHandOverExec replaces a process with a staged, signed release for
// real: syscall.Exec, as the installed binary does under systemd.
func TestHandOverExec(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "update"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "update", "netpulse-agent-1.5.0"), data, 0o700); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sum := sha256.Sum256(data)
	m := protocol.ReleaseManifest{Version: "1.5.0", OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	raw, _ := json.Marshal(m)
	slot := &update.Slot{Version: "1.5.0", File: "netpulse-agent-1.5.0", OS: m.OS, Arch: m.Arch, SHA256: m.SHA256, Size: m.Size,
		Manifest: raw, Signature: protocol.Sign(priv, protocol.ReleaseSigningMessage(raw))}
	if err := update.SaveStatus(dir, &update.Status{Current: slot}); err != nil {
		t.Fatal(err)
	}

	run := func(key ed25519.PublicKey) string {
		cmd := exec.Command(self, "-test.run=^TestHandOverHelper$")
		cmd.Env = append(os.Environ(), envHandoverDir+"="+dir, envHandoverKey+"="+protocol.EncodePublicKey(key))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("helper: %v\n%s", err, out)
		}
		return string(out)
	}
	if out := run(pub); !strings.Contains(out, "RUNNING-SLOT 1.5.0") || strings.Contains(out, "INSTALLED-BINARY-RUNS") {
		t.Fatalf("the staged release did not take over:\n%s", out)
	}
	st, err := update.LoadStatus(dir)
	if err != nil || st.Current == nil || st.Current.Starts != 1 {
		t.Fatalf("status after the hand-over: %+v %v", st, err)
	}

	// A slot that changed on disk is not started.
	if err := os.Remove(filepath.Join(dir, "update", "netpulse-agent-1.5.0")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "update", "netpulse-agent-1.5.0"), append(data, 0), 0o700); err != nil {
		t.Fatal(err)
	}
	if out := run(pub); strings.Contains(out, "RUNNING-SLOT") || !strings.Contains(out, "INSTALLED-BINARY-RUNS") {
		t.Fatalf("a modified slot was started:\n%s", out)
	}
}
