package platform_test

import (
	"context"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestSettings(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	for key, value := range map[string]string{
		"a.bool":   `true`,
		"a.int":    `45`,
		"a.float":  `0.25`,
		"a.string": `"hello"`,
		"a.object": `{"x": 3}`,
		"a.wrong":  `"not a number"`,
	} {
		if _, err := pool.Exec(ctx, "INSERT INTO system_settings (key, value) VALUES ($1, $2::jsonb)", key, value); err != nil {
			t.Fatal(err)
		}
	}
	s := platform.NewSettings(pool, nil)
	if s.Int("a.int", 7) != 7 {
		t.Fatal("before the first refresh the default applies")
	}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if !s.Bool("a.bool", false) || s.Int("a.int", 0) != 45 || s.Float("a.float", 0) != 0.25 || s.String("a.string", "") != "hello" {
		t.Fatal("typed getters returned wrong values")
	}
	if s.Seconds("a.int", time.Hour) != 45*time.Second {
		t.Fatal("Seconds")
	}
	if s.Int("missing", 9) != 9 || s.Int("a.wrong", 9) != 9 || s.Seconds("missing", time.Minute) != time.Minute {
		t.Fatal("missing keys and wrong types must yield the default")
	}
	var obj struct{ X int }
	if ok, err := s.Decode("a.object", &obj); !ok || err != nil || obj.X != 3 {
		t.Fatalf("Decode: %v %v %+v", ok, err, obj)
	}

	// The cache does not see a change until the next refresh. FreshBool does.
	if _, err := pool.Exec(ctx, "UPDATE system_settings SET value = 'false' WHERE key = 'a.bool'"); err != nil {
		t.Fatal(err)
	}
	if !s.Bool("a.bool", false) {
		t.Fatal("cache changed without refresh")
	}
	fresh, err := platform.FreshBool(ctx, pool, "a.bool", true)
	if err != nil || fresh {
		t.Fatalf("FreshBool: %v %v", fresh, err)
	}
	if def, err := platform.FreshBool(ctx, pool, "missing", true); err != nil || !def {
		t.Fatalf("FreshBool default: %v %v", def, err)
	}
	if err := s.Refresh(ctx); err != nil || s.Bool("a.bool", true) {
		t.Fatal("refresh did not pick up the change")
	}
}
