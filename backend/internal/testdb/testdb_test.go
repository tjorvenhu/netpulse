package testdb

import (
	"context"
	"testing"
)

func TestThrowawayDatabases(t *testing.T) {
	ctx := context.Background()
	pool := Postgres(t)
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n < 40 {
		t.Fatalf("expected the control plane schema, got %d tables", n)
	}
	ch := ClickHouse(t)
	var c uint64
	if err := ch.QueryRow(ctx, "SELECT count() FROM system.tables WHERE database = currentDatabase()").Scan(&c); err != nil {
		t.Fatal(err)
	}
	if c < 15 {
		t.Fatalf("expected the measurement schema, got %d tables", c)
	}
	NATS(t)
}
