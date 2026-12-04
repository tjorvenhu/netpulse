package platform

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SealedColumn is one database column whose values are sealed with the server
// secret. Rekey walks it in primary key order.
type SealedColumn struct {
	// Table and Column name the sealed values, Key the primary key column and
	// KeyType its SQL type (uuid, text, bigint). Rows with NULL are skipped.
	Table, Column, Key, KeyType string
	// Reseal returns the value sealed with the current key and whether it had
	// to change. key is the primary key as text (for values bound to their
	// row). A value no key of the ring opens returns an error.
	Reseal func(key string, sealed []byte) (out []byte, resealed bool, err error)
}

// Name is table.column.
func (c SealedColumn) Name() string { return c.Table + "." + c.Column }

// RekeyResult counts what Rekey found in one column.
type RekeyResult struct {
	Column string
	// Total values seen, Resealed with the current key in this run, Current
	// already sealed with it, Unreadable opened by no key of the ring.
	Total, Resealed, Current, Unreadable int
	// UnreadableKeys are the primary keys of the unreadable rows (at most
	// 20), so an operator can find them. Never the values.
	UnreadableKeys []string
}

var sqlIdent = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// Rekey re-seals every value of col that only a previous key opens, in
// batches of batchSize rows. Each batch is one transaction that locks its rows
// (FOR UPDATE), so a server writing the same row at the same time waits and
// then writes its own value, sealed with its own current key. Running it
// again changes nothing: values the current key opens are left alone. With
// dryRun nothing is written and Resealed counts what would be re-sealed.
func Rekey(ctx context.Context, pool *pgxpool.Pool, col SealedColumn, batchSize int, dryRun bool) (RekeyResult, error) {
	res := RekeyResult{Column: col.Name()}
	for _, id := range []string{col.Table, col.Column, col.Key, col.KeyType} {
		if !sqlIdent.MatchString(id) {
			return res, fmt.Errorf("platform: rekey %s: %q is not a plain SQL name", col.Name(), id)
		}
	}
	if col.Reseal == nil {
		return res, fmt.Errorf("platform: rekey %s: Reseal is required", col.Name())
	}
	if batchSize <= 0 {
		batchSize = 500
	}
	sel := fmt.Sprintf(`SELECT %[3]s::text, %[2]s FROM %[1]s
		WHERE %[2]s IS NOT NULL AND ($1 = '' OR %[3]s > $1::%[4]s)
		ORDER BY %[3]s LIMIT $2 FOR UPDATE`, col.Table, col.Column, col.Key, col.KeyType)
	upd := fmt.Sprintf(`UPDATE %[1]s SET %[2]s = $2 WHERE %[3]s = $1::%[4]s`, col.Table, col.Column, col.Key, col.KeyType)

	last := ""
	for {
		n := 0
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, sel, last, batchSize)
			if err != nil {
				return err
			}
			type row struct {
				key   string
				value []byte
			}
			var batch []row
			for rows.Next() {
				var r row
				if err := rows.Scan(&r.key, &r.value); err != nil {
					rows.Close()
					return err
				}
				batch = append(batch, r)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, r := range batch {
				n++
				last = r.key
				res.Total++
				out, changed, err := col.Reseal(r.key, r.value)
				switch {
				case err != nil:
					res.Unreadable++
					if len(res.UnreadableKeys) < 20 {
						res.UnreadableKeys = append(res.UnreadableKeys, r.key)
					}
				case !changed:
					res.Current++
				default:
					res.Resealed++
					if !dryRun {
						if _, err := tx.Exec(ctx, upd, r.key, out); err != nil {
							return err
						}
					}
				}
			}
			return nil
		})
		if err != nil {
			return res, fmt.Errorf("platform: rekey %s: %w", col.Name(), err)
		}
		if n < batchSize {
			return res, nil
		}
	}
}

// ErrUnreadable is returned by callers of Rekey that refuse to continue while
// values exist that no key opens.
var ErrUnreadable = errors.New("sealed values that no configured key opens")
