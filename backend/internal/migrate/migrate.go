// Package migrate applies the embedded, forward-only SQL migrations.
//
// Files are named NNNN_description.sql and applied in lexical order. A file
// that was applied is never applied again and must never be edited: the
// migrator stores the SHA-256 of every file it applies and refuses to start
// when an applied file has changed since (ADR 0012).
package migrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// advisoryLockKey serializes concurrent migrators (several server processes
// starting at once).
const advisoryLockKey = 0x4e505f4d4947 // "NP_MIG"

// EnvAcceptChanged names the variable that lists changed files to accept,
// for example "postgres/0005_intelligence.sql,clickhouse/0002_core.sql".
const EnvAcceptChanged = "NETPULSE_MIGRATIONS_ACCEPT_CHANGED"

// Options configure a run. The zero value is the normal start.
type Options struct {
	// AcceptChanged lists applied files, as "<dir>/<file>", whose changed
	// content is accepted: the stored checksum is replaced by the current
	// one, and the next start checks against that. For emergencies only:
	// the change is not applied to the database.
	AcceptChanged []string
	Logger        *slog.Logger
}

func (o Options) accepts(dir, name string) bool {
	return slices.Contains(o.AcceptChanged, dir+"/"+name)
}

func (o Options) logger() *slog.Logger {
	if o.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return o.Logger
}

// ParseAccepted reads the value of EnvAcceptChanged.
func ParseAccepted(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// Checksum is the SHA-256 of a migration file, hex. Line endings are
// normalized first, so that a checkout with CRLF gives the same sum.
func Checksum(content []byte) string {
	sum := sha256.Sum256(bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

// ChangedError reports applied migration files whose content differs from
// what was applied.
type ChangedError struct {
	Files []string // "<dir>/<file>"
}

func (e *ChangedError) Error() string {
	return fmt.Sprintf("migrate: applied migration files were changed: %s. An applied file must never be edited: restore it and put the change into a new migration. "+
		"To start anyway, set %s=%s once (the change is then accepted without being applied)",
		strings.Join(e.Files, ", "), EnvAcceptChanged, strings.Join(e.Files, ","))
}

type file struct {
	name, sum string
	sql       []byte
}

func list(fsys fs.FS, dir string) ([]file, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("migrate: read %s: %w", dir, err)
	}
	var files []file
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		sql, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, fmt.Errorf("migrate: read %s: %w", e.Name(), err)
		}
		files = append(files, file{name: e.Name(), sum: Checksum(sql), sql: sql})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	return files, nil
}

// verdict compares the applied files with their stored checksums. record
// lists the files whose checksum is missing (applied before checksums
// existed) or accepted as changed: their current checksum is to be stored.
func verdict(dir string, files []file, stored map[string]string, o Options) (record []file, err error) {
	var changed []string
	for _, f := range files {
		sum, applied := stored[f.name]
		switch {
		case !applied:
		case sum == "":
			record = append(record, f)
		case sum != f.sum && o.accepts(dir, f.name):
			o.logger().Warn("migration file changed after it was applied: accepted by "+EnvAcceptChanged+", the change itself is not applied",
				"file", dir+"/"+f.name, "stored_sha256", sum, "file_sha256", f.sum)
			record = append(record, f)
		case sum != f.sum:
			changed = append(changed, dir+"/"+f.name)
		}
	}
	if len(changed) > 0 {
		return nil, &ChangedError{Files: changed}
	}
	return record, nil
}

// Postgres checks the applied migrations from dir and applies the pending
// ones. Each file runs in its own transaction together with its bookkeeping
// row. Nothing is applied when an applied file has changed.
func Postgres(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS, dir string, opts ...Options) (applied []string, err error) {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	files, err := list(fsys, dir)
	if err != nil {
		return nil, err
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrate: acquire: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(advisoryLockKey)); err != nil {
		return nil, fmt.Errorf("migrate: lock: %w", err)
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", int64(advisoryLockKey)) //nolint:errcheck

	// The checksum column came after the table: installations from before
	// get it here, empty, and their checksums are recorded below.
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());
		ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS checksum text`); err != nil {
		return nil, fmt.Errorf("migrate: bookkeeping table: %w", err)
	}
	stored := map[string]string{}
	rows, err := conn.Query(ctx, "SELECT version, COALESCE(checksum, '') FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("migrate: read versions: %w", err)
	}
	var v, sum string
	if _, err := pgx.ForEachRow(rows, []any{&v, &sum}, func() error {
		stored[v] = sum
		return nil
	}); err != nil {
		return nil, fmt.Errorf("migrate: read versions: %w", err)
	}

	record, err := verdict(dir, files, stored, o)
	if err != nil {
		return nil, err
	}
	for _, f := range record {
		if _, err := conn.Exec(ctx, "UPDATE schema_migrations SET checksum = $2 WHERE version = $1", f.name, f.sum); err != nil {
			return nil, fmt.Errorf("migrate: record checksum of %s: %w", f.name, err)
		}
	}

	for _, f := range files {
		if _, done := stored[f.name]; done {
			continue
		}
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			// No arguments: pgx uses the simple protocol, which accepts a
			// whole file with many statements.
			if _, err := tx.Exec(ctx, string(f.sql)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)", f.name, f.sum)
			return err
		})
		if err != nil {
			return applied, fmt.Errorf("migrate: postgres %s: %w", f.name, err)
		}
		applied = append(applied, f.name)
	}
	return applied, nil
}

// SplitStatements splits a ClickHouse migration file into statements. A
// statement ends at a line that ends with a semicolon. Comment lines and blank
// lines between statements are dropped.
func SplitStatements(sql string) []string {
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(sql, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if cur.Len() == 0 && (trimmed == "" || strings.HasPrefix(trimmed, "--")) {
			continue
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
		if strings.HasSuffix(trimmed, ";") && !strings.HasPrefix(trimmed, "--") {
			stmt := strings.TrimSpace(cur.String())
			stmt = strings.TrimSuffix(stmt, ";")
			if strings.TrimSpace(stmt) != "" {
				out = append(out, stmt)
			}
			cur.Reset()
		}
	}
	if rest := strings.TrimSpace(cur.String()); rest != "" {
		out = append(out, rest)
	}
	return out
}

// ClickHouse checks the applied migrations from dir and applies the pending
// ones. ClickHouse DDL is not transactional, so every statement in the files
// is written to be idempotent (IF NOT EXISTS) and a failed file can simply be
// applied again. Nothing is applied when an applied file has changed.
//
// schema_migrations is append-only here: a recorded or accepted checksum is
// a new row, and the newest row with a checksum counts.
func ClickHouse(ctx context.Context, conn driver.Conn, fsys fs.FS, dir string, opts ...Options) (applied []string, err error) {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	files, err := list(fsys, dir)
	if err != nil {
		return nil, err
	}
	if err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version String, applied_at DateTime('UTC') DEFAULT now()) ENGINE = MergeTree ORDER BY version`); err != nil {
		return nil, fmt.Errorf("migrate: bookkeeping table: %w", err)
	}
	if err := conn.Exec(ctx, `ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS checksum String DEFAULT ''`); err != nil {
		return nil, fmt.Errorf("migrate: bookkeeping table: %w", err)
	}
	stored := map[string]string{}
	newest := map[string]time.Time{}
	rows, err := conn.Query(ctx, "SELECT version, checksum, applied_at FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("migrate: read versions: %w", err)
	}
	for rows.Next() {
		var v, sum string
		var at time.Time
		if err := rows.Scan(&v, &sum, &at); err != nil {
			rows.Close()
			return nil, err
		}
		if _, ok := stored[v]; !ok {
			stored[v] = ""
		}
		if sum != "" && !at.Before(newest[v]) {
			stored[v], newest[v] = sum, at
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	record, err := verdict(dir, files, stored, o)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Truncate(time.Second) // applied_at has seconds
	for _, f := range record {
		// Strictly newer than the newest row, so this one counts even when
		// it is written in the same second or the clock of this host is
		// behind.
		at := now
		if !at.After(newest[f.name]) {
			at = newest[f.name].Add(time.Second)
		}
		if err := conn.Exec(ctx, "INSERT INTO schema_migrations (version, checksum, applied_at) VALUES (?, ?, ?)", f.name, f.sum, at); err != nil {
			return nil, fmt.Errorf("migrate: record checksum of %s: %w", f.name, err)
		}
	}

	for _, f := range files {
		if _, done := stored[f.name]; done {
			continue
		}
		for i, stmt := range SplitStatements(string(f.sql)) {
			if err := conn.Exec(ctx, stmt); err != nil {
				return applied, fmt.Errorf("migrate: clickhouse %s statement %d: %w", f.name, i+1, err)
			}
		}
		if err := conn.Exec(ctx, "INSERT INTO schema_migrations (version, checksum) VALUES (?, ?)", f.name, f.sum); err != nil {
			return applied, fmt.Errorf("migrate: clickhouse record %s: %w", f.name, err)
		}
		applied = append(applied, f.name)
	}
	return applied, nil
}
