// Command netpulse-server is the NetPulse controller: one binary whose parts
// are switched on with NETPULSE_ROLES.
//
//	netpulse-server              run the server
//	netpulse-server healthcheck  ask the local server's /healthz (container health check)
//	netpulse-server version      print the build version
//	netpulse-server controller-key list|create|retire|deactivate  rotate the plan signing key
//	netpulse-server rekey [-dry-run]  re-seal stored secrets with the current NETPULSE_SECRET_KEY
//	netpulse-server update-latest|update-check  release checks of the host updater (update_cmd.go)
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/config"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			os.Exit(healthcheck())
		case "version":
			fmt.Println(version)
			return
		case "controller-key":
			os.Exit(runControllerKey(os.Args[2:]))
		case "rekey":
			os.Exit(runRekey(os.Args[2:]))
		case "update-latest", "update-check":
			os.Exit(runUpdate(context.Background(), os.Args[1], os.Args[2:], os.Stdout, os.Stderr))
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q (known: healthcheck, version, controller-key, rekey, update-latest, update-check)\n", os.Args[1])
			os.Exit(2)
		}
	}

	cfg, err := config.Load(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	logger := platform.NewLogger(os.Stdout, cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, cfg, logger, nil); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("server stopped with an error", "error", err)
		os.Exit(1)
	}
	logger.Info("server stopped")
}

// healthcheck asks the server in this container for /healthz. The image has
// no shell and no curl, so the binary checks itself.
func healthcheck() int {
	listen := os.Getenv("NETPULSE_LISTEN")
	if listen == "" {
		listen = ":8080"
	}
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck: NETPULSE_LISTEN is not host:port")
		return 1
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", port) + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "healthcheck: status", resp.StatusCode)
		return 1
	}
	return 0
}
