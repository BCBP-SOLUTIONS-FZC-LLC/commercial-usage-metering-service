//go:build integration

package postgres_test

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
)

type poolFor struct {
	pool *pgcommon.Pool
	ctx  context.Context
}

// queryRow runs sql with args on pool and scans one row into dest.
func queryRow(ctx context.Context, pool *pgcommon.Pool, sql string, args []any, dest ...any) error {
	return pgcommon.RunInTx(ctx, pool, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, sql, args...).Scan(dest...)
	})
}

// withRows runs sql as the superuser and calls each for every row.
func withRows(ctx context.Context, d *db, sql string, each func(scan func(...any) error) error) error {
	return pgcommon.RunInTx(ctx, d.super, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sql)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := each(rows.Scan); err != nil {
				return err
			}
		}
		return rows.Err()
	})
}
