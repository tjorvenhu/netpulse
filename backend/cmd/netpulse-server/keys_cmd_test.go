package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// TestControllerKeyCommand runs the rotation commands against a server's
// database: create, list, retire with the default period, deactivate, and
// refuse to deactivate the last valid key.
func TestControllerKeyCommand(t *testing.T) {
	s := startServer(t, nil)
	ctx := context.Background()
	getenv := func(k string) string { return s.env[k] }
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := controllerKey(ctx, args, getenv, &out)
		return out.String(), err
	}

	out, err := run("list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("list before the rotation:\n%s", out)
	}
	oldID := strings.Fields(lines[1])[0]

	out, err = run("create")
	if err != nil || !strings.HasPrefix(out, "created ck-") {
		t.Fatalf("create: %q, %v", out, err)
	}
	newID := strings.Fields(out)[1]

	if out, err = run("retire", oldID); err != nil || !strings.HasPrefix(out, oldID+": valid until ") {
		t.Fatalf("retire: %q, %v", out, err)
	}
	if _, err = run("deactivate", oldID); err != nil {
		t.Fatalf("deactivating the old key: %v", err)
	}
	if _, err = run("deactivate", newID); err == nil {
		t.Fatal("deactivating the last valid key succeeded")
	}
	if _, err = run("retire", oldID, "x"); err == nil {
		t.Fatal("a non-numeric period was accepted")
	}
	if _, err = run("unknown"); err == nil {
		t.Fatal("an unknown subcommand was accepted")
	}

	pool, err := platform.OpenPostgres(ctx, s.env["NETPULSE_DATABASE_URL"], 2)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE entity_type = 'controller_key'`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 3 {
		t.Fatalf("audit entries = %d, want 3 (create, retire, deactivate)", audits)
	}
}
