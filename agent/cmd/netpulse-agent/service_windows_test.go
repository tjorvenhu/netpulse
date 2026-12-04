//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/agent/internal/privs"
)

func TestServiceCommandWithoutAdministrator(t *testing.T) {
	if privs.Elevated() {
		t.Skip("runs with administrator rights: the commands would change the services of this machine")
	}
	for _, action := range []string{"install", "uninstall", "start", "stop"} {
		out := invoke(t, t.Context(), nil, "service", action)
		if out.code != exitFailure || !strings.Contains(out.stderr, "needs administrator rights") {
			t.Errorf("service %s: code %d, stderr %q", action, out.code, out.stderr)
		}
	}
}

func TestServiceRunFromConsole(t *testing.T) {
	out := invoke(t, t.Context(), nil, "service", "run")
	if out.code != exitUsage || !strings.Contains(out.stderr, "netpulse-agent run") {
		t.Errorf("service run: code %d, stderr %q", out.code, out.stderr)
	}
}

func TestCommandLine(t *testing.T) {
	got := commandLine(`C:\Program Files\NetPulse\netpulse-agent.exe`, "service", "run", "--config", `C:\ProgramData\Net Pulse\agent.conf`)
	want := `"C:\Program Files\NetPulse\netpulse-agent.exe" service run --config "C:\ProgramData\Net Pulse\agent.conf"`
	if got != want {
		t.Errorf("commandLine = %s, want %s", got, want)
	}
}

func TestLayoutFor(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	conf := write("good.conf", "NETPULSE_STATE_DIR="+filepath.Join(dir, "state")+"\n")
	l, err := layoutFor(serviceInvocation{action: "install", config: conf})
	if err != nil {
		t.Fatal(err)
	}
	if l.stateDir != filepath.Join(dir, "state") || l.config != conf || !strings.HasSuffix(l.bin, `\NetPulse\netpulse-agent.exe`) ||
		!strings.HasSuffix(l.logFile, `\NetPulse\logs\agent.log`) {
		t.Errorf("layout = %+v", l)
	}

	// The service may write its state directory: the configuration must not
	// be in it.
	conf = write("shared.conf", "NETPULSE_STATE_DIR="+strings.ToUpper(dir)+"\n")
	if _, err := layoutFor(serviceInvocation{action: "install", config: conf}); err == nil || !strings.Contains(err.Error(), "holds the configuration") {
		t.Errorf("state directory next to the configuration: %v", err)
	}
	if _, err := layoutFor(serviceInvocation{action: "install", config: filepath.Join(dir, "good.conf"), logFile: filepath.Join(dir, "agent.log")}); err == nil {
		t.Error("log file next to the configuration accepted")
	}
	conf = write("bad.conf", "NETPULSE_PAUSED=maybe\n")
	if _, err := layoutFor(serviceInvocation{action: "install", config: conf}); err == nil || !strings.Contains(err.Error(), "configuration") {
		t.Errorf("invalid configuration: %v", err)
	}
}

func TestServiceHelp(t *testing.T) {
	out := invoke(t, t.Context(), nil, "service", "help")
	if out.code != exitOK || !strings.Contains(out.stdout, "NT SERVICE\\netpulse-agent") {
		t.Errorf("service help: code %d, stdout %q, stderr %q", out.code, out.stdout, out.stderr)
	}
	out = invoke(t, t.Context(), nil, "service", "restart")
	if out.code != exitUsage || !strings.Contains(out.stderr, "unknown service action") {
		t.Errorf("service restart: code %d, stderr %q", out.code, out.stderr)
	}
}
