// Package migrations embeds the SQL migration files of both databases.
package migrations

import "embed"

// FS holds postgres/*.sql and clickhouse/*.sql.
//
//go:embed postgres/*.sql clickhouse/*.sql
var FS embed.FS
