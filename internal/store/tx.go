// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// TxBeginner is satisfied by *pgxpool.Pool and pgx.Conn.
type TxBeginner interface {
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}

// MaxTxAttempts bounds retries on serialization failures and deadlocks.
const MaxTxAttempts = 5

// WithTx runs fn in a transaction (Pattern A: a mutation and its audit row
// commit or roll back together). fn receives the pgx.Tx; use Queries(tx) for
// generated queries. fn may run more than once: a serialization failure
// (40001) or deadlock (40P01) rolls back and retries with jittered backoff, so
// fn must be free of non-database side effects. A nil error from fn commits.
func WithTx(ctx context.Context, pool TxBeginner, fn func(tx pgx.Tx) error) error {
	return WithTxOptions(ctx, pool, pgx.TxOptions{}, fn)
}

// WithTxOptions is WithTx with explicit options (e.g. IsoLevel: pgx.Serializable).
func WithTxOptions(ctx context.Context, pool TxBeginner, opts pgx.TxOptions, fn func(tx pgx.Tx) error) error {
	var err error
	for attempt := 0; attempt < MaxTxAttempts; attempt++ {
		if attempt > 0 {
			d := time.Duration(1<<attempt) * 5 * time.Millisecond
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
			}
		}
		err = runTx(ctx, pool, opts, fn)
		if err == nil || !isRetryable(err) {
			return MapError(err)
		}
	}
	return MapError(err)
}

func runTx(ctx context.Context, pool TxBeginner, opts pgx.TxOptions, fn func(tx pgx.Tx) error) (err error) {
	tx, err := pool.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			panic(p)
		}
	}()
	if err = fn(tx); err != nil {
		if rbErr := tx.Rollback(context.WithoutCancel(ctx)); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
			return errors.Join(err, rbErr)
		}
		return err
	}
	return tx.Commit(ctx)
}
