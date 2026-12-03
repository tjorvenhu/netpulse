// Package testdb gives integration tests their own throwaway databases inside
// the shared development servers (see CLAUDE.md). Every helper skips the test
// when the server is not reachable, so `go test ./...` passes on a machine
// without Docker.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/migrate"
	"github.com/tjorvenhu/netpulse/backend/migrations"
)

const (
	defaultPostgresURL    = "postgres://netpulse:netpulse-dev@127.0.0.1:55432/postgres?sslmode=disable"
	defaultClickHouseAddr = "127.0.0.1:59000"
	defaultClickHouseUser = "netpulse"
	defaultClickHousePass = "netpulse-dev"
	defaultNATSURL        = "nats://127.0.0.1:54222"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func randomName() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "np_test_" + hex.EncodeToString(b)
}

// Postgres creates a fresh database with all migrations applied and returns a
// pool on it. The database is dropped when the test ends.
func Postgres(t testing.TB) *pgxpool.Pool {
	t.Helper()
	adminURL := env("NETPULSE_TEST_POSTGRES_URL", defaultPostgresURL)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Skipf("testdb: PostgreSQL not reachable (%v)", err)
	}
	name := randomName()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		admin.Close(ctx)
		t.Fatalf("testdb: create database: %v", err)
	}
	admin.Close(ctx)

	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("testdb: parse url: %v", err)
	}
	u.Path = "/" + name
	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		t.Fatalf("testdb: pool config: %v", err)
	}
	cfg.MaxConns = 8
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("testdb: pool: %v", err)
	}
	if _, err := migrate.Postgres(ctx, pool, migrations.FS, "postgres"); err != nil {
		pool.Close()
		t.Fatalf("testdb: migrate: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if admin, err := pgx.Connect(c, adminURL); err == nil {
			_, _ = admin.Exec(c, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
			admin.Close(c)
		}
	})
	return pool
}

func clickhouseOptions(database string) *clickhouse.Options {
	return &clickhouse.Options{
		Addr: []string{env("NETPULSE_TEST_CLICKHOUSE_ADDR", defaultClickHouseAddr)},
		Auth: clickhouse.Auth{
			Database: database,
			Username: env("NETPULSE_TEST_CLICKHOUSE_USER", defaultClickHouseUser),
			Password: env("NETPULSE_TEST_CLICKHOUSE_PASSWORD", defaultClickHousePass),
		},
		DialTimeout: 5 * time.Second,
		Settings:    clickhouse.Settings{"max_execution_time": 60},
	}
}

// ClickHouse creates a fresh database with all migrations applied and returns
// a connection on it. The database is dropped when the test ends.
func ClickHouse(t testing.TB) driver.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	admin, err := clickhouse.Open(clickhouseOptions("default"))
	if err == nil {
		err = admin.Ping(ctx)
	}
	if err != nil {
		t.Skipf("testdb: ClickHouse not reachable (%v)", err)
	}
	name := randomName()
	if err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("testdb: create database: %v", err)
	}
	conn, err := clickhouse.Open(clickhouseOptions(name))
	if err != nil {
		t.Fatalf("testdb: open: %v", err)
	}
	if _, err := migrate.ClickHouse(ctx, conn, migrations.FS, "clickhouse"); err != nil {
		t.Fatalf("testdb: migrate: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = admin.Exec(c, "DROP DATABASE IF EXISTS "+name)
		_ = admin.Close()
	})
	return conn
}

// NATS returns the URL of the development NATS server and a prefix that is
// unique to this test. Use the prefix for stream names and subjects so that
// parallel tests do not see each other's messages. The caller deletes its
// streams.
func NATS(t testing.TB) (natsURL, prefix string) {
	t.Helper()
	natsURL = env("NETPULSE_TEST_NATS_URL", defaultNATSURL)
	u, err := url.Parse(natsURL)
	if err != nil {
		t.Fatalf("testdb: parse nats url: %v", err)
	}
	c, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Skipf("testdb: NATS not reachable (%v)", err)
	}
	_ = c.Close()
	return natsURL, strings.ToUpper(strings.ReplaceAll(randomName(), "np_test_", "T")) + fmt.Sprintf("%d", time.Now().UnixNano()%1000)
}
