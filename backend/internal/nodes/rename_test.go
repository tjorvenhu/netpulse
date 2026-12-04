package nodes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestRename covers the path operators use to correct a location: the node
// keeps its ID, gets the next free name of the new key and the old name stays
// in the history.
func TestRename(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	id := platform.NewID()

	mustTx := func(fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, pool, fn); err != nil {
			t.Fatal(err)
		}
	}
	var first string
	mustTx(func(tx pgx.Tx) error {
		key := NewNameKey("DE", "FRA", protocol.NetDatacenter)
		name, err := WithAllocatedName(ctx, tx, key, func(ctx context.Context, sp pgx.Tx, name string) error {
			_, err := sp.Exec(ctx, `INSERT INTO nodes (id, name, public_id, location_code, network_type) VALUES ($1, $2, $3, 'FRA', 'DC')`, id, name, NewPublicID())
			return err
		})
		first = name
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO node_name_history (id, node_id, name, valid_from, reason) VALUES ($1, $2, $3, $4, $5)`,
			platform.NewID(), id, name, now.Add(-time.Hour), ReasonRegistered)
		return err
	})
	if first != "DE-FRA-DC-001" {
		t.Fatalf("first name = %s", first)
	}
	// A name of the target key is taken by hand: the allocation skips it.
	if _, err := pool.Exec(ctx, `INSERT INTO nodes (id, name, public_id) VALUES ($1, 'DE-MUC-RES-001', $2)`, platform.NewID(), NewPublicID()); err != nil {
		t.Fatal(err)
	}

	var out Outbox
	var oldName, newName string
	mustTx(func(tx pgx.Tx) error {
		out = Outbox{}
		var err error
		oldName, newName, err = Rename(ctx, tx, &out, id, NewNameKey("de", "muc", protocol.NetResidential), ReasonManual, now)
		return err
	})
	if oldName != "DE-FRA-DC-001" || newName != "DE-MUC-RES-002" {
		t.Fatalf("rename: %s -> %s, want DE-FRA-DC-001 -> DE-MUC-RES-002", oldName, newName)
	}
	if out.Len() != 1 {
		t.Fatalf("queued bus messages = %d, want 1", out.Len())
	}
	var name, loc string
	if err := pool.QueryRow(ctx, `SELECT name, location_code FROM nodes WHERE id = $1`, id).Scan(&name, &loc); err != nil {
		t.Fatal(err)
	}
	if name != newName || loc != "MUC" {
		t.Fatalf("node row: %s %s", name, loc)
	}
	var open, closed int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE valid_to IS NULL AND name = $2 AND reason = 'manual'),
	                                     count(*) FILTER (WHERE valid_to = $3 AND name = 'DE-FRA-DC-001')
	                              FROM node_name_history WHERE node_id = $1`, id, newName, now).Scan(&open, &closed); err != nil {
		t.Fatal(err)
	}
	if open != 1 || closed != 1 {
		t.Fatalf("name history: open=%d closed=%d, want 1 and 1", open, closed)
	}

	// The same key again changes nothing.
	mustTx(func(tx pgx.Tx) error {
		o, n, err := Rename(ctx, tx, nil, id, NewNameKey("DE", "MUC", protocol.NetResidential), ReasonManual, now)
		if err == nil && (o != newName || n != newName) {
			t.Errorf("rename to the current key: %s -> %s", o, n)
		}
		return err
	})
	var history int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM node_name_history WHERE node_id = $1`, id).Scan(&history); err != nil || history != 2 {
		t.Fatalf("history rows = %d (%v), want 2", history, err)
	}

	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, _, err := Rename(ctx, tx, nil, platform.NewID(), NewNameKey("DE", "MUC", protocol.NetResidential), ReasonManual, now)
		return err
	})
	if !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("unknown node: %v, want ErrNodeNotFound", err)
	}
}
