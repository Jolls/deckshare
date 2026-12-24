package db

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Beginner is a DBTX that can also open a transaction: *pgxpool.Pool in production, pgx.Tx in
// tests (where Begin opens a savepoint), which is what lets handler tests run inside a
// rollback-only transaction the way internal/http's existing tests already do.
type Beginner interface {
	DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// ReadSnapshot runs fn with every query in it seeing the same moment of the database, so a write
// that commits halfway through cannot leave the results disagreeing with each other. A store that
// is already a transaction (handler tests) is used as it is.
func ReadSnapshot(ctx context.Context, store Beginner, fn func(DBTX) error) error {
	pool, ok := store.(interface {
		BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
	})
	if !ok {
		return fn(store)
	}
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly},
		func(tx pgx.Tx) error { return fn(tx) })
}
