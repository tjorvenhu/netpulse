package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/sourcecreds"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// TestRekeyCommand seeds every sealed column with values of the old key,
// rotates, and checks that after rekey the new key alone opens everything,
// that a second run changes nothing and that a value no key opens stops the
// command without being touched.
func TestRekeyCommand(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	oldKey, newKey, foreignKey := bytes.Repeat([]byte{4}, 32), bytes.Repeat([]byte{5}, 32), bytes.Repeat([]byte{6}, 32)
	oldSealer, _ := platform.NewSealer(oldKey)
	oldBox, _ := auth.NewBox(oldKey, "totp")

	keys, err := agentapi.LoadOrCreateKeys(ctx, pool, oldSealer, platform.SystemClock())
	if err != nil {
		t.Fatal(err)
	}
	keyID := keys.Public()[0].KeyID
	userID := uuid.Must(uuid.NewV7())
	totpEnc, _ := oldBox.Seal([]byte("JBSWY3DPEHPK3PXP"), userID[:])
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, totp_secret_enc) VALUES ($1, 'rekey@example.org', $2)`, userID, totpEnc); err != nil {
		t.Fatal(err)
	}
	channelID := uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(ctx, `INSERT INTO notification_channels (id, owner_user_id, name, kind, config_enc) VALUES ($1, $2, 'hook', 'webhook', $3)`,
		channelID, userID, oldSealer.Seal([]byte(`{"url":"https://hooks.example.org/x"}`))); err != nil {
		t.Fatal(err)
	}

	oldSources, _ := sourcecreds.NewBox(oldKey)
	tokenEnc, _ := oldSources.Seal([]byte("radar-token-0123456789"), []byte("cloudflare_radar/api_token"))
	if _, err := pool.Exec(ctx, `INSERT INTO source_credentials (id, source_id, key, value_enc) VALUES ('cloudflare_radar/api_token', 'cloudflare_radar', 'api_token', $1)`, tokenEnc); err != nil {
		t.Fatal(err)
	}

	run := func(dryRun bool, previous ...[]byte) (string, error) {
		var out bytes.Buffer
		err := rekeyPool(ctx, pool, newKey, previous, 1, dryRun, &out)
		return out.String(), err
	}
	row := func(out, column string) string {
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, column+" ") {
				return strings.Join(strings.Fields(l)[1:], " ")
			}
		}
		t.Fatalf("no line for %s in:\n%s", column, out)
		return ""
	}

	out, err := run(true, oldKey)
	if err != nil || row(out, "controller_keys.private_key_enc") != "1 1 0 0" {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	out, err = run(false, oldKey)
	if err != nil {
		t.Fatalf("rekey: %v\n%s", err, out)
	}
	for _, col := range []string{"controller_keys.private_key_enc", "notification_channels.config_enc", "users.totp_secret_enc", "source_credentials.value_enc"} {
		if got := row(out, col); got != "1 1 0 0" {
			t.Errorf("%s: total resealed current unreadable = %s, want 1 1 0 0", col, got)
		}
	}

	// The new key alone opens everything now.
	newSealer, _ := platform.NewSealer(newKey)
	newBox, _ := auth.NewBox(newKey, "totp")
	reloaded, err := agentapi.LoadOrCreateKeys(ctx, pool, newSealer, platform.SystemClock())
	if err != nil || len(reloaded.Public()) != 1 || reloaded.Public()[0].KeyID != keyID {
		t.Fatalf("controller key after rekey: %v", err)
	}
	var cfg, enc []byte
	pool.QueryRow(ctx, `SELECT config_enc FROM notification_channels WHERE id = $1`, channelID).Scan(&cfg)
	if p, err := newSealer.Open(cfg); err != nil || !strings.Contains(string(p), "hooks.example.org") {
		t.Fatalf("channel after rekey: %v", err)
	}
	pool.QueryRow(ctx, `SELECT totp_secret_enc FROM users WHERE id = $1`, userID).Scan(&enc)
	if p, err := newBox.Open(enc, userID[:]); err != nil || string(p) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("TOTP secret after rekey: %v", err)
	}

	newSources, _ := sourcecreds.NewBox(newKey)
	pool.QueryRow(ctx, `SELECT value_enc FROM source_credentials WHERE id = 'cloudflare_radar/api_token'`).Scan(&enc)
	if p, err := newSources.Open(enc, []byte("cloudflare_radar/api_token")); err != nil || string(p) != "radar-token-0123456789" {
		t.Fatalf("source credential after rekey: %v", err)
	}

	// Idempotent, and it works without the previous key once all is moved.
	out, err = run(false)
	if err != nil || row(out, "users.totp_secret_enc") != "1 0 1 0" {
		t.Fatalf("second run: %v\n%s", err, out)
	}
	var audits int
	pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'secret_key.rekey'`).Scan(&audits)
	if audits != 2 {
		t.Fatalf("audit rows = %d, want 2 (dry runs write none)", audits)
	}

	// A value of an unknown key is reported by id and left alone.
	foreign, _ := platform.NewSealer(foreignKey)
	lost := foreign.Seal([]byte(`{}`))
	lostID := uuid.Must(uuid.NewV7())
	pool.Exec(ctx, `INSERT INTO notification_channels (id, name, kind, config_enc) VALUES ($1, 'lost', 'webhook', $2)`, lostID, lost)
	out, err = run(false, oldKey)
	if !errors.Is(err, platform.ErrUnreadable) || !strings.Contains(out, lostID.String()) {
		t.Fatalf("unknown key: %v\n%s", err, out)
	}
	pool.QueryRow(ctx, `SELECT config_enc FROM notification_channels WHERE id = $1`, lostID).Scan(&cfg)
	if !bytes.Equal(cfg, lost) {
		t.Fatal("an unreadable value was changed")
	}

	if err := rekey(ctx, []string{"-batch", "0"}, func(string) string { return "" }, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("a batch size of 0: %v", err)
	}
}

// TestSealedColumnsCoverSchema fails when a migration adds a column named
// *_enc that the rekey command does not know: it would stay on the old key
// and break when the old key is removed.
func TestSealedColumnsCoverSchema(t *testing.T) {
	pool := testdb.Postgres(t)
	known := map[string]bool{}
	for _, c := range sealedColumns(nil, nil, nil) {
		known[c.Name()] = true
	}
	rows, err := pool.Query(context.Background(), `SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND column_name LIKE '%\_enc'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		if !known[name] {
			t.Errorf("%s is not in sealedColumns (rekey_cmd.go)", name)
		}
		delete(known, name)
	}
	for name := range known {
		t.Errorf("sealedColumns names %s, which the schema does not have", name)
	}
}
