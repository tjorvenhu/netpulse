//go:build !windows

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

// stopContext ends on SIGINT and SIGTERM.
func stopContext([]string) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// notSupervised says why an agent without a service manager does not
// install releases.
const notSupervised = "the agent does not run as a systemd service, which would start the new version"

// supervised reports whether systemd started the process: only then is
// somebody there to start it again with the staged release.
func (a *app) supervised() bool { return a.getenv("INVOCATION_ID") != "" }

// hardenProcess has nothing to do here. CAP_NET_RAW is handled at the start
// of main, the systemd unit or the container restricts the rest.
func (a *app) hardenProcess(*slog.Logger) {}

func (a *app) serviceCommand(context.Context, []string) int {
	fmt.Fprintln(a.stderr, `netpulse-agent: "service" manages the Windows service and exists on Windows only. `+
		`On Linux use the systemd unit (agent/packaging/netpulse-agent.service), which the install script sets up.`)
	return exitUsage
}
