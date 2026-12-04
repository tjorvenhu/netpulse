//go:build windows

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
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/update"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	envHandoverDir  = "NETPULSE_TEST_HANDOVER_DIR"
	envHandoverKey  = "NETPULSE_TEST_HANDOVER_KEY"
	envHandoverMode = "NETPULSE_TEST_HANDOVER_MODE"
)

// TestHandOverHelper is not a test of its own. TestHandOverChild starts the
// test binary with it as the installed agent 1.4.0, which starts the staged
// copy of itself as a child; the copy reports that it runs from the slot.
// In mode "stop" the copy waits until the installed agent asks it to stop.
func TestHandOverHelper(t *testing.T) {
	dir := os.Getenv(envHandoverDir)
	if dir == "" {
		t.Skip("helper process of TestHandOverChild")
	}
	if slot := update.RunningSlot(dir); slot != "" {
		fmt.Println("RUNNING-SLOT", slot, "supervised="+os.Getenv(update.EnvSupervised))
		if os.Getenv(envHandoverMode) == "stop" {
			ctx, stop := stopContext(os.Environ())
			defer stop()
			<-ctx.Done()
			fmt.Println("STOPPED-BY-STDIN")
		}
		os.Exit(7)
	}
	pub, err := protocol.DecodePublicKey(os.Getenv(envHandoverKey))
	if err != nil {
		t.Fatal(err)
	}
	version = "1.4.0"
	a := &app{environ: os.Environ(), stdout: os.Stdout, stderr: os.Stderr}
	a.exec = a.execRelease
	ctx := context.Background()
	if os.Getenv(envHandoverMode) == "stop" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Second)
		defer cancel()
	}
	code, ran := a.handOver(ctx, loadConfig(t, "NETPULSE_STATE_DIR="+dir), []ed25519.PublicKey{pub}, []string{"-test.run=^TestHandOverHelper$"},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	fmt.Printf("HANDOVER ran=%v code=%d\n", ran, code)
	if !ran {
		fmt.Println("INSTALLED-BINARY-RUNS")
	}
}

// TestHandOverChild runs a staged, signed release for real: as a child of
// the installed binary, as the service does it.
func TestHandOverChild(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	slotPath := filepath.Join(dir, "update", update.SlotFile("1.5.0"))
	if err := os.MkdirAll(filepath.Dir(slotPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(slotPath, data, 0o700); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sum := sha256.Sum256(data)
	m := protocol.ReleaseManifest{Version: "1.5.0", OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	raw, _ := json.Marshal(m)
	slot := &update.Slot{Version: "1.5.0", File: update.SlotFile("1.5.0"), OS: m.OS, Arch: m.Arch, SHA256: m.SHA256, Size: m.Size,
		Manifest: raw, Signature: protocol.Sign(priv, protocol.ReleaseSigningMessage(raw))}
	if err := update.SaveStatus(dir, &update.Status{Current: slot}); err != nil {
		t.Fatal(err)
	}

	run := func(mode string) string {
		cmd := exec.Command(self, "-test.run=^TestHandOverHelper$")
		cmd.Env = append(os.Environ(), envHandoverDir+"="+dir, envHandoverKey+"="+protocol.EncodePublicKey(pub), envHandoverMode+"="+mode)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("helper: %v\n%s", err, out)
		}
		return string(out)
	}
	out := run("")
	if !strings.Contains(out, "RUNNING-SLOT 1.5.0 supervised=1") || !strings.Contains(out, "HANDOVER ran=true code=7") {
		t.Fatalf("the staged release did not run as a child:\n%s", out)
	}
	st, err := update.LoadStatus(dir)
	if err != nil || st.Current == nil || st.Current.Starts != 1 {
		t.Fatalf("status after the hand-over: %+v %v", st, err)
	}

	// A stop of the installed binary reaches the release through its input.
	out = run("stop")
	if !strings.Contains(out, "STOPPED-BY-STDIN") || !strings.Contains(out, "HANDOVER ran=true code=7") {
		t.Fatalf("the release did not stop when asked:\n%s", out)
	}

	// A slot that changed on disk is not started.
	if err := os.WriteFile(slotPath, append(data, 0), 0o700); err != nil {
		t.Fatal(err)
	}
	if out := run(""); strings.Contains(out, "RUNNING-SLOT") || !strings.Contains(out, "INSTALLED-BINARY-RUNS") {
		t.Fatalf("a modified slot was started:\n%s", out)
	}
}
