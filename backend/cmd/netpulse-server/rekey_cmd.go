package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/config"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/sourcecreds"
)

const rekeyUsage = `usage:
  netpulse-server rekey [-dry-run] [-batch N]

Re-seals every value stored with a key of NETPULSE_SECRET_KEY_PREVIOUS with
NETPULSE_SECRET_KEY. Run it after every server runs with the new key. It can
be run again at any time: values already sealed with the current key stay as
they are. -dry-run only counts.`

// sealedColumns lists every column sealed with the server secret. A new
// *_enc column belongs here, or the rekey command leaves it on the old key.
func sealedColumns(sealer *platform.Sealer, totp, sources *auth.Box) []platform.SealedColumn {
	byPlatform := func(_ string, v []byte) ([]byte, bool, error) { return sealer.Reseal(v) }
	return []platform.SealedColumn{
		{Table: "controller_keys", Column: "private_key_enc", Key: "key_id", KeyType: "text", Reseal: byPlatform},
		{Table: "notification_channels", Column: "config_enc", Key: "id", KeyType: "uuid", Reseal: byPlatform},
		{Table: "users", Column: "totp_secret_enc", Key: "id", KeyType: "uuid", Reseal: func(key string, v []byte) ([]byte, bool, error) {
			id, err := uuid.Parse(key)
			if err != nil {
				return nil, false, err
			}
			return totp.Reseal(v, id[:])
		}},
		// Bound to the slot id ("peeringdb/api_key"), see sourcecreds.
		{Table: "source_credentials", Column: "value_enc", Key: "id", KeyType: "text", Reseal: func(key string, v []byte) ([]byte, bool, error) {
			return sources.Reseal(v, []byte(key))
		}},
	}
}

// rekey runs the re-sealing of the secret key rotation runbook
// (docs/operations/secret-key-rotation.md) against NETPULSE_DATABASE_URL.
func rekey(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	fs := flag.NewFlagSet("rekey", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun := fs.Bool("dry-run", false, "")
	batch := fs.Int("batch", 500, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *batch < 1 {
		return errors.New(rekeyUsage)
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	pool, err := platform.OpenPostgres(ctx, cfg.DatabaseURL, 2)
	if err != nil {
		return err
	}
	defer pool.Close()
	return rekeyPool(ctx, pool, cfg.SecretKey, cfg.SecretKeyPrevious, *batch, *dryRun, out)
}

func rekeyPool(ctx context.Context, pool *pgxpool.Pool, current []byte, previous [][]byte, batch int, dryRun bool, out io.Writer) error {
	sealer, err := platform.NewSealer(current, previous...)
	if err != nil {
		return err
	}
	totp, err := auth.NewBox(current, "totp", previous...)
	if err != nil {
		return err
	}
	sources, err := sourcecreds.NewBox(current, previous...)
	if err != nil {
		return err
	}

	verb := "resealed"
	if dryRun {
		verb = "to reseal"
	}
	fmt.Fprintf(out, "%-34s %7s %9s %8s %10s\n", "COLUMN", "TOTAL", strings.ToUpper(verb), "CURRENT", "UNREADABLE")
	// Detail keys avoid words the audit log redacts (secret, totp, recovery).
	var columns []any
	unreadable := 0
	for _, col := range sealedColumns(sealer, totp, sources) {
		res, err := platform.Rekey(ctx, pool, col, batch, dryRun)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%-34s %7d %9d %8d %10d\n", res.Column, res.Total, res.Resealed, res.Current, res.Unreadable)
		if len(res.UnreadableKeys) > 0 {
			fmt.Fprintf(out, "  unreadable rows (%s): %s\n", col.Key, strings.Join(res.UnreadableKeys, ", "))
		}
		unreadable += res.Unreadable
		columns = append(columns, map[string]any{"column": res.Column, "total": res.Total, "resealed": res.Resealed, "current": res.Current, "unreadable": res.Unreadable})
	}

	stale, err := auth.CountStaleRecoveryCodes(ctx, pool, current)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\nusers.recovery_codes_hash: %d accounts have recovery codes not bound to the current key.\n", stale)
	if stale > 0 {
		fmt.Fprintln(out, "  They are hashed, not sealed, and cannot be moved to the new key. They keep working while")
		fmt.Fprintln(out, "  their key is in NETPULSE_SECRET_KEY_PREVIOUS. Removing it invalidates them; the accounts")
		fmt.Fprintln(out, "  keep their authenticator app and can create new codes (see the runbook).")
	}

	if !dryRun {
		if err := auth.WriteAudit(ctx, pool, auth.AuditEntry{ActorType: auth.ActorSystem, ActorLabel: "netpulse-server rekey",
			Action: "secret_key.rekey", EntityType: "secret_key",
			Details: map[string]any{"older_keys": len(previous), "columns": columns, "accounts_with_codes_on_older_key": stale}}); err != nil {
			return err
		}
	}
	if unreadable > 0 {
		return fmt.Errorf("%d %w. They were left unchanged. Add the key that sealed them to NETPULSE_SECRET_KEY_PREVIOUS and run rekey again", unreadable, platform.ErrUnreadable)
	}
	return nil
}

func runRekey(args []string) int {
	if err := rekey(context.Background(), args, os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
