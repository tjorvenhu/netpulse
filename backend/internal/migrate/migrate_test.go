package migrate_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tjorvenhu/netpulse/backend/internal/migrate"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestChecksum(t *testing.T) {
	lf := migrate.Checksum([]byte("CREATE TABLE a (id int);\nSELECT 1;\n"))
	if len(lf) != 64 {
		t.Fatalf("checksum %q", lf)
	}
	if crlf := migrate.Checksum([]byte("CREATE TABLE a (id int);\r\nSELECT 1;\r\n")); crlf != lf {
		t.Fatal("line endings change the checksum")
	}
	if migrate.Checksum([]byte("CREATE TABLE a (id bigint);\nSELECT 1;\n")) == lf {
		t.Fatal("different content, same checksum")
	}
}

func TestParseAccepted(t *testing.T) {
	got := migrate.ParseAccepted(" postgres/0001_init.sql, ,clickhouse/0002_core.sql ")
	if !reflect.DeepEqual(got, []string{"postgres/0001_init.sql", "clickhouse/0002_core.sql"}) {
		t.Fatalf("%q", got)
	}
	if migrate.ParseAccepted("") != nil {
		t.Fatal("empty value")
	}
}

// The test files use numbers far above the real ones. The throwaway
// databases already hold the real migrations, which these runs leave alone.
func pgFiles(a string) fstest.MapFS {
	return fstest.MapFS{
		"postgres/9001_a.sql": {Data: []byte(a)},
		"postgres/9002_b.sql": {Data: []byte("CREATE TABLE mtest_b (id int);\n")},
	}
}

func TestPostgresChecksums(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	const original = "CREATE TABLE mtest_a (id int);\n"
	checksum := func(version string) string {
		var sum *string
		if err := pool.QueryRow(ctx, "SELECT checksum FROM schema_migrations WHERE version = $1", version).Scan(&sum); err != nil {
			t.Fatal(err)
		}
		if sum == nil {
			return ""
		}
		return *sum
	}

	applied, err := migrate.Postgres(ctx, pool, pgFiles(original), "postgres")
	if err != nil || len(applied) != 2 {
		t.Fatalf("first run: %v %v", applied, err)
	}
	if checksum("9001_a.sql") != migrate.Checksum([]byte(original)) {
		t.Fatal("checksum not stored on apply")
	}
	// The real migrations of the throwaway database have checksums too.
	if checksum("0001_init.sql") == "" {
		t.Fatal("no checksum for the embedded migrations")
	}

	// An installation from before checksums: the column is missing.
	if _, err := pool.Exec(ctx, "ALTER TABLE schema_migrations DROP COLUMN checksum"); err != nil {
		t.Fatal(err)
	}
	if applied, err := migrate.Postgres(ctx, pool, pgFiles(original), "postgres"); err != nil || len(applied) != 0 {
		t.Fatalf("run on an old installation: %v %v", applied, err)
	}
	if checksum("9001_a.sql") != migrate.Checksum([]byte(original)) {
		t.Fatal("checksum not recorded for an applied file")
	}
	// The same file with CRLF line endings is not a change.
	if _, err := migrate.Postgres(ctx, pool, pgFiles(strings.ReplaceAll(original, "\n", "\r\n")), "postgres"); err != nil {
		t.Fatalf("CRLF checkout: %v", err)
	}

	// An edited file stops the start, and nothing pending is applied.
	edited := pgFiles("CREATE TABLE mtest_a (id bigint);\n")
	edited["postgres/9003_c.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE mtest_c (id int);\n")}
	_, err = migrate.Postgres(ctx, pool, edited, "postgres")
	var changed *migrate.ChangedError
	if !errors.As(err, &changed) || !reflect.DeepEqual(changed.Files, []string{"postgres/9001_a.sql"}) ||
		!strings.Contains(err.Error(), "postgres/9001_a.sql") || !strings.Contains(err.Error(), migrate.EnvAcceptChanged) {
		t.Fatalf("edited file: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations WHERE version = '9003_c.sql'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("pending file applied despite the change: %d %v", n, err)
	}

	// The emergency override accepts the file once and stores its checksum.
	accept := migrate.Options{AcceptChanged: []string{"postgres/9001_a.sql"}}
	applied, err = migrate.Postgres(ctx, pool, edited, "postgres", accept)
	if err != nil || !reflect.DeepEqual(applied, []string{"9003_c.sql"}) {
		t.Fatalf("with the override: %v %v", applied, err)
	}
	if checksum("9001_a.sql") != migrate.Checksum([]byte("CREATE TABLE mtest_a (id bigint);\n")) {
		t.Fatal("accepted checksum not stored")
	}
	if _, err := migrate.Postgres(ctx, pool, edited, "postgres"); err != nil {
		t.Fatalf("start after the override: %v", err)
	}
	// The override names files with their directory.
	if _, err := migrate.Postgres(ctx, pool, pgFiles(original), "postgres", migrate.Options{AcceptChanged: []string{"9001_a.sql"}}); err == nil {
		t.Fatal("an override without the directory accepted the change")
	}
}

func TestClickHouseChecksums(t *testing.T) {
	conn := testdb.ClickHouse(t)
	ctx := context.Background()
	const original = "CREATE TABLE IF NOT EXISTS mtest_a (id UInt32) ENGINE = MergeTree ORDER BY id;\n"
	files := func(a string) fstest.MapFS {
		return fstest.MapFS{
			"clickhouse/9001_a.sql": {Data: []byte(a)},
			"clickhouse/9002_b.sql": {Data: []byte("CREATE TABLE IF NOT EXISTS mtest_b (id UInt32) ENGINE = MergeTree ORDER BY id;\n")},
		}
	}
	applied, err := migrate.ClickHouse(ctx, conn, files(original), "clickhouse")
	if err != nil || len(applied) != 2 {
		t.Fatalf("first run: %v %v", applied, err)
	}

	// An installation from before checksums.
	if err := conn.Exec(ctx, "ALTER TABLE schema_migrations DROP COLUMN checksum"); err != nil {
		t.Fatal(err)
	}
	if applied, err := migrate.ClickHouse(ctx, conn, files(original), "clickhouse"); err != nil || len(applied) != 0 {
		t.Fatalf("run on an old installation: %v %v", applied, err)
	}
	var sum string
	if err := conn.QueryRow(ctx, "SELECT checksum FROM schema_migrations WHERE version = '9001_a.sql' AND checksum != '' LIMIT 1").Scan(&sum); err != nil ||
		sum != migrate.Checksum([]byte(original)) {
		t.Fatalf("recorded checksum %q %v", sum, err)
	}

	edited := files("CREATE TABLE IF NOT EXISTS mtest_a (id UInt64) ENGINE = MergeTree ORDER BY id;\n")
	_, err = migrate.ClickHouse(ctx, conn, edited, "clickhouse")
	var changed *migrate.ChangedError
	if !errors.As(err, &changed) || !reflect.DeepEqual(changed.Files, []string{"clickhouse/9001_a.sql"}) {
		t.Fatalf("edited file: %v", err)
	}
	if _, err := migrate.ClickHouse(ctx, conn, edited, "clickhouse", migrate.Options{AcceptChanged: []string{"clickhouse/9001_a.sql"}}); err != nil {
		t.Fatalf("with the override: %v", err)
	}
	// The accepted checksum is the newest row and counts from now on.
	if _, err := migrate.ClickHouse(ctx, conn, edited, "clickhouse"); err != nil {
		t.Fatalf("start after the override: %v", err)
	}
	if _, err := migrate.ClickHouse(ctx, conn, files(original), "clickhouse"); err == nil {
		t.Fatal("the original content passed after another one was accepted")
	}
}
