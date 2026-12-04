package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/config"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

const controllerKeyUsage = `usage:
  netpulse-server controller-key list
  netpulse-server controller-key create
  netpulse-server controller-key retire <key_id> [days]   end of validity in days (default 30, 0 = now)
  netpulse-server controller-key deactivate <key_id>      stop announcing and signing at once`

// controllerKey runs the key rotation commands of the security runbook
// against the database in NETPULSE_DATABASE_URL. Servers pick changes up
// within a minute.
func controllerKey(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(controllerKeyUsage)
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
	clock := platform.SystemClock()
	audit := func(action, keyID string, details map[string]any) error {
		return auth.WriteAudit(ctx, pool, auth.AuditEntry{ActorType: auth.ActorSystem, ActorLabel: "netpulse-server controller-key",
			Action: action, EntityType: "controller_key", EntityID: keyID, Details: details})
	}

	switch args[0] {
	case "list":
		keys, err := agentapi.ListKeys(ctx, pool)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%-22s %-17s %-7s %-25s %s\n", "KEY_ID", "FINGERPRINT", "ACTIVE", "CREATED", "NOT_AFTER")
		for _, k := range keys {
			notAfter := "-"
			if k.NotAfter != nil {
				notAfter = k.NotAfter.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(out, "%-22s %-17s %-7t %-25s %s\n", k.KeyID, k.Fingerprint, k.Active, k.CreatedAt.UTC().Format(time.RFC3339), notAfter)
		}
		return nil
	case "create":
		sealer, err := platform.NewSealer(cfg.SecretKey, cfg.SecretKeyPrevious...)
		if err != nil {
			return err
		}
		k, err := agentapi.CreateKey(ctx, pool, sealer, clock)
		if err != nil {
			return err
		}
		if err := audit("controller_key.create", k.KeyID, map[string]any{"fingerprint": k.Fingerprint}); err != nil {
			return err
		}
		fmt.Fprintf(out, "created %s (fingerprint %s). It signs plans from the next key reload of each server.\n", k.KeyID, k.Fingerprint)
		return nil
	case "retire", "deactivate":
		if len(args) < 2 {
			return errors.New(controllerKeyUsage)
		}
		days := 30
		if args[0] == "deactivate" {
			days = 0
		} else if len(args) > 2 {
			if _, err := fmt.Sscanf(args[2], "%d", &days); err != nil || days < 0 {
				return fmt.Errorf("days must be a whole number >= 0: %q", args[2])
			}
		}
		notAfter := clock.Now().Add(time.Duration(days) * 24 * time.Hour)
		if err := agentapi.RetireKey(ctx, pool, args[1], notAfter, args[0] == "deactivate"); err != nil {
			return err
		}
		if err := audit("controller_key."+args[0], args[1], map[string]any{"not_after": notAfter.UTC().Format(time.RFC3339)}); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: valid until %s\n", args[1], notAfter.UTC().Format(time.RFC3339))
		return nil
	default:
		return errors.New(controllerKeyUsage)
	}
}

func runControllerKey(args []string) int {
	if err := controllerKey(context.Background(), args, os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
