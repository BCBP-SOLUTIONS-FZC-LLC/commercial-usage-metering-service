package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

type txKey struct{}

// ErrNoTx is returned by a repository method called outside RunInTx.
var ErrNoTx = errors.New("postgres: no transaction in context")

// TxFrom returns the transaction RunInTx put in ctx. The event publisher and
// every repository write through it, so a business change and its outbox row
// commit together (LLD §7.4).
func TxFrom(ctx context.Context) (pgcommon.Tx, bool) {
	tx, ok := ctx.Value(txKey{}).(pgcommon.Tx)
	return tx, ok
}

// WithTx puts tx in ctx; tests and the inbox use it to join a transaction.
func WithTx(ctx context.Context, tx pgcommon.Tx) context.Context {
	return context.WithValue(ctx, txKey{}, tx)
}

// TxRunner implements port.TxRunner over one pool.
type TxRunner struct{ pool *pgcommon.Pool }

var _ port.TxRunner = (*TxRunner)(nil)

// NewTxRunner returns a runner for pool.
func NewTxRunner(pool *pgcommon.Pool) *TxRunner { return &TxRunner{pool: pool} }

// writeRetry retries a transaction on deadlock (40P01) or serialization
// failure (40001), 3 attempts (LLD §8.1 step 6).
var writeRetry = pgcommon.RetryOptions{
	MaxAttempts:    3,
	InitialWait:    10 * time.Millisecond,
	MaxWait:        500 * time.Millisecond,
	Multiplier:     2.0,
	JitterFraction: 0.25,
}

// RunInTx runs fn in a transaction, or joins the one already in ctx.
func (r *TxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := TxFrom(ctx); ok {
		return fn(ctx)
	}
	err := pgcommon.RunInTxWithRetryOpts(ctx, r.pool, pgcommon.TxOptions{}, writeRetry, func(ctx context.Context, tx pgcommon.Tx) error {
		return fn(WithTx(ctx, tx))
	})
	return markUnavailable(err)
}

// markUnavailable wraps a connection failure in domain.ErrDBUnavailable:
// pgcommon.IsUnavailable covers a failed connect (dial, TLS), Postgres
// reporting the connection broken (SQLSTATE 08), resource and operator
// shutdowns (53, 57), a closed pool and network errors (§5.5 DB_UNAVAILABLE).
func markUnavailable(err error) error {
	if err == nil || errors.Is(err, domain.ErrDBUnavailable) {
		return err
	}
	if pgcommon.IsUnavailable(err) {
		return fmt.Errorf("%w: %w", domain.ErrDBUnavailable, err)
	}
	return err
}

func txOf(ctx context.Context) (pgcommon.Tx, error) {
	tx, ok := TxFrom(ctx)
	if !ok {
		return nil, ErrNoTx
	}
	return tx, nil
}
