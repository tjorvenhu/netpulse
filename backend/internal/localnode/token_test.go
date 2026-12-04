package localnode_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/localnode"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestEnsureToken(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	first := strings.Repeat("a", 64)

	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if _, _, err := localnode.EnsureToken(ctx, pool, "short", now); err == nil {
		t.Fatal("a short token was accepted")
	}

	// Created once, stored as hash only, with the fixed properties.
	state, id, err := localnode.EnsureToken(ctx, pool, first, now)
	if err != nil || state != localnode.TokenCreated {
		t.Fatalf("first call: %s %v", state, err)
	}
	var (
		label, ownership, purpose string
		autoApprove, anchor       bool
		tags                      []string
		maxUses                   *int
	)
	if err := pool.QueryRow(ctx, `SELECT label, ownership, auto_approve, is_anchor, default_tags, max_uses, purpose
		FROM enrollment_tokens WHERE id = $1 AND token_hash = $2`, id, platform.HashToken(first)).Scan(
		&label, &ownership, &autoApprove, &anchor, &tags, &maxUses, &purpose); err != nil {
		t.Fatal(err)
	}
	if label != localnode.TokenLabel || ownership != "platform" || !autoApprove || anchor || maxUses != nil ||
		purpose != localnode.Purpose || len(tags) != 1 || tags[0] != localnode.TokenTag {
		t.Errorf("token row: %q %q %v %v %v %v %q", label, ownership, autoApprove, anchor, tags, maxUses, purpose)
	}
	if n := count(`SELECT count(*) FROM audit_logs WHERE action = 'enrollment_token.create' AND entity_id = $1 AND actor_type = 'system'`, id.String()); n != 1 {
		t.Errorf("%d audit rows for the creation", n)
	}

	// Every restart, also several processes at once: nothing changes.
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			state, again, err := localnode.EnsureToken(ctx, pool, first, now.Add(time.Hour))
			if err != nil || state != localnode.TokenActive || again != id {
				t.Errorf("restart: %s %s %v", state, again, err)
			}
		})
	}
	wg.Wait()
	if n := count(`SELECT count(*) FROM enrollment_tokens`); n != 1 {
		t.Fatalf("%d tokens after restarts", n)
	}

	// Revoked by an operator: stays revoked across restarts.
	if _, err := pool.Exec(ctx, `UPDATE enrollment_tokens SET revoked_at = $2 WHERE id = $1`, id, now); err != nil {
		t.Fatal(err)
	}
	if state, _, err := localnode.EnsureToken(ctx, pool, first, now.Add(2*time.Hour)); err != nil || state != localnode.TokenRevoked {
		t.Fatalf("after revocation: %s %v", state, err)
	}
	if n := count(`SELECT count(*) FROM enrollment_tokens WHERE revoked_at IS NULL`); n != 0 {
		t.Fatalf("the revoked token became usable again")
	}

	// A new secret makes a new token; an earlier active one is revoked.
	second := strings.Repeat("b", 64)
	state, id2, err := localnode.EnsureToken(ctx, pool, second, now.Add(3*time.Hour))
	if err != nil || state != localnode.TokenCreated || id2 == id {
		t.Fatalf("new secret: %s %v", state, err)
	}
	third := strings.Repeat("c", 64)
	if _, _, err := localnode.EnsureToken(ctx, pool, third, now.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var active []uuid.UUID
	rows, err := pool.Query(ctx, `SELECT id FROM enrollment_tokens WHERE purpose = $1 AND revoked_at IS NULL`, localnode.Purpose)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var x uuid.UUID
		if err := rows.Scan(&x); err != nil {
			t.Fatal(err)
		}
		active = append(active, x)
	}
	if rows.Err() != nil || len(active) != 1 || active[0] == id2 {
		t.Errorf("active tokens of the built-in node: %v (want only the newest)", active)
	}
	if n := count(`SELECT count(*) FROM audit_logs WHERE action = 'enrollment_token.revoke' AND entity_id = $1`, id2.String()); n != 1 {
		t.Errorf("%d audit rows for the replaced token", n)
	}

	// The secret of an ordinary token is not taken over.
	ordinary := strings.Repeat("d", 64)
	if _, err := pool.Exec(ctx, `INSERT INTO enrollment_tokens (id, token_hash, label) VALUES ($1, $2, 'ordinary')`,
		platform.NewID(), platform.HashToken(ordinary)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := localnode.EnsureToken(ctx, pool, ordinary, now); !errors.Is(err, localnode.ErrTokenTaken) {
		t.Errorf("ordinary token: %v, want ErrTokenTaken", err)
	}
}
