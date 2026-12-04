package platform_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func secret(b byte) []byte { return bytes.Repeat([]byte{b}, platform.SecretKeySize) }

// TestRekey walks a column in batches smaller than the table: values of the
// previous key move to the current key, values of the current key and NULLs
// stay, values no key opens are counted and left alone, a dry run writes
// nothing and a second run changes nothing.
func TestRekey(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE sealed_things (id text PRIMARY KEY, value_enc bytea)`); err != nil {
		t.Fatal(err)
	}
	old, _ := platform.NewSealer(secret(1))
	cur, _ := platform.NewSealer(secret(2))
	foreign, _ := platform.NewSealer(secret(3))
	insert := func(id string, v []byte) {
		if _, err := pool.Exec(ctx, `INSERT INTO sealed_things VALUES ($1, $2)`, id, v); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 7 {
		insert(fmt.Sprintf("old-%d", i), old.Seal(fmt.Appendf(nil, "plain-%d", i)))
	}
	insert("cur-0", cur.Seal([]byte("current")))
	insert("foreign-0", foreign.Seal([]byte("lost")))
	insert("null-0", nil)

	ring, _ := platform.NewSealer(secret(2), secret(1))
	col := platform.SealedColumn{Table: "sealed_things", Column: "value_enc", Key: "id", KeyType: "text",
		Reseal: func(_ string, v []byte) ([]byte, bool, error) { return ring.Reseal(v) }}

	want := platform.RekeyResult{Column: "sealed_things.value_enc", Total: 9, Resealed: 7, Current: 1, Unreadable: 1, UnreadableKeys: []string{"foreign-0"}}
	dry, err := platform.Rekey(ctx, pool, col, 3, true)
	if err != nil || fmt.Sprint(dry) != fmt.Sprint(want) {
		t.Fatalf("dry run = %+v, %v; want %+v", dry, err, want)
	}
	var v []byte
	if err := pool.QueryRow(ctx, `SELECT value_enc FROM sealed_things WHERE id = 'old-0'`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if _, err := cur.Open(v); err == nil {
		t.Fatal("the dry run wrote")
	}

	got, err := platform.Rekey(ctx, pool, col, 3, false)
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("rekey = %+v, %v; want %+v", got, err, want)
	}
	for i := range 7 {
		if err := pool.QueryRow(ctx, `SELECT value_enc FROM sealed_things WHERE id = $1`, fmt.Sprintf("old-%d", i)).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if p, err := cur.Open(v); err != nil || string(p) != fmt.Sprintf("plain-%d", i) {
			t.Fatalf("old-%d after rekey: %q %v", i, p, err)
		}
	}

	again, err := platform.Rekey(ctx, pool, col, 3, false)
	want.Resealed, want.Current = 0, 8
	if err != nil || fmt.Sprint(again) != fmt.Sprint(want) {
		t.Fatalf("second run = %+v, %v; want %+v", again, err, want)
	}

	bad := col
	bad.Table = "sealed_things; DROP TABLE x"
	if _, err := platform.Rekey(ctx, pool, bad, 3, false); err == nil {
		t.Fatal("a table name that is not a plain identifier was accepted")
	}
}
