package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
)

// leaderLockKey is the advisory lock of the worker (LLD §3): one active
// worker renders, checks and samples.
const leaderLockKey = "commercial-usage-metering:worker"

// Leader elects the single active worker on a Postgres advisory lock (LLD
// §3, §9.5). The lock is transaction-scoped and held by an open transaction,
// because the pool runs behind PgBouncer in transaction mode, where a
// session lock would outlive its holder on a shared server connection.
// Postgres releases it when the transaction or its backend ends, so a
// standby takes over within about one LeaseTTL of the leader dying.
type Leader struct {
	pool     *pgcommon.Pool
	leaseTTL time.Duration
	onChange func(leading bool)
}

// NewLeader returns a leader elector. onChange, if set, is told when the
// process gains or loses leadership.
func NewLeader(pool *pgcommon.Pool, leaseTTL time.Duration, onChange func(bool)) *Leader {
	if leaseTTL <= 0 {
		leaseTTL = 15 * time.Second
	}
	if onChange == nil {
		onChange = func(bool) {}
	}
	return &Leader{pool: pool, leaseTTL: leaseTTL, onChange: onChange}
}

// Run campaigns until ctx ends. While this process holds the lock, lead runs
// with a context that is cancelled when the lock may have been lost (the
// holding transaction failed a health check). Run returns when ctx ends.
func (l *Leader) Run(ctx context.Context, lead func(ctx context.Context) error) error {
	tick := l.leaseTTL / 3
	for ctx.Err() == nil {
		err := l.pool.WithTx(ctx, pgcommon.TxOptions{}, func(ctx context.Context, tx pgcommon.Tx) error {
			var got bool
			if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtext($1))`, leaderLockKey).Scan(&got); err != nil {
				return err
			}
			if !got {
				return errNotLeader
			}
			return l.hold(ctx, tx, tick, lead)
		})
		// Not the leader, a failed campaign or a lost lease: try again a tick later.
		_ = err
		select {
		case <-ctx.Done():
		case <-time.After(tick):
		}
	}
	return nil
}

var errNotLeader = errors.New("another worker holds the lease")

// hold runs lead while checking every tick that the holding transaction is
// alive; a failed check cancels lead.
func (l *Leader) hold(ctx context.Context, tx pgcommon.Tx, tick time.Duration, lead func(context.Context) error) error {
	leadCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.onChange(true)
	defer l.onChange(false)
	done := make(chan error, 1)
	go func() { done <- lead(leadCtx) }()
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-t.C:
			if _, err := tx.Exec(ctx, `SELECT 1`); err != nil {
				cancel()
				// The lease may be lost: wait for lead to stop, then report both.
				return errors.Join(err, <-done)
			}
		}
	}
}
