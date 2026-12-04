//go:build windows

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/tjorvenhu/netpulse/agent/internal/privs"
	"github.com/tjorvenhu/netpulse/agent/internal/update"
)

// stopContext ends on Ctrl+C and Ctrl+Break. A release started by the
// service (update.Exec) also stops when its standard input ends: the
// service closes it on a stop.
func stopContext(environ []string) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	if envValue(environ, update.EnvSupervised) != "1" {
		return ctx, stop
	}
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		cancel()
	}()
	return ctx, func() { cancel(); stop() }
}

func envValue(environ []string, name string) string {
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// notSupervised says why an agent outside the service does not install
// releases.
const notSupervised = "the agent does not run as the Windows service (netpulse-agent service install), which would start the new version"

// supervised reports whether the service runs this process, directly or as
// a release it started: only then is somebody there to start it again with
// the staged release.
func (a *app) supervised() bool {
	return a.service || envValue(a.environ, update.EnvSupervised) == "1"
}

// hardenProcess removes the privileges of the process token, which the
// agent never uses, and warns when it runs with administrator rights.
func (a *app) hardenProcess(log *slog.Logger) {
	switch n, err := privs.DropPrivileges(); {
	case err != nil:
		log.Warn("the privileges of the process token could not be removed", "error", err.Error())
	case n > 0:
		log.Info("privileges removed from the process token, it keeps SeChangeNotifyPrivilege only", "removed", n)
	}
	if privs.Elevated() {
		log.Warn("the agent runs with administrator rights, which it does not need. " +
			`Run it as the service (netpulse-agent service install), which uses the account NT SERVICE\netpulse-agent without them.`)
	}
}
