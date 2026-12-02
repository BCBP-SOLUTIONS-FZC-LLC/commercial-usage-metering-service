package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// IdempotencyRepository implements port.Inbox over platform-events'
// processed_events ledger, one per consumer (queue) name. It is the only
// place that uses pkg/inbox beyond its schema (check-events-platform.sh).
// The pool is the sysPool: usage_system owns processed_events (LLD §4.2.12).
type IdempotencyRepository struct {
	store *inbox.Store
}

var (
	_ port.Inbox      = (*IdempotencyRepository)(nil)
	_ port.BatchInbox = (*IdempotencyRepository)(nil)
)

// NewIdempotencyRepository returns the inbox of one consumer.
func NewIdempotencyRepository(pool *pgcommon.Pool, consumer string) (*IdempotencyRepository, error) {
	s, err := inbox.NewStore(pool, consumer)
	if err != nil {
		return nil, err
	}
	return &IdempotencyRepository{store: s}, nil
}

// Prune deletes this consumer's processed_events older than retention
// (processed-events-prune, LLD §15.3: 14 days).
func (r *IdempotencyRepository) Prune(ctx context.Context, retention time.Duration) (int64, error) {
	return r.store.Prune(ctx, retention, 0)
}

// ProcessOnce claims the event id and runs fn in the claiming transaction;
// repositories and the event publisher join it through the context.
func (r *IdempotencyRepository) ProcessOnce(ctx context.Context, eventID, eventType string, fn func(ctx context.Context) error) (bool, error) {
	ran := false
	env := events.Envelope[json.RawMessage]{ID: eventID, Type: eventType}
	err := r.store.Process(ctx, env, func(ctx context.Context, tx pgcommon.Tx) error {
		ran = true
		return fn(WithTx(ctx, tx))
	})
	if err != nil {
		return false, err
	}
	return !ran, nil
}

// Consumer is the ledger's consumer name.
func (r *IdempotencyRepository) Consumer() string { return r.store.Consumer() }

// batchAttempts bounds the retries of a batch that lost a deadlock or a
// serialization conflict on a hot counter row; the whole batch (claims and
// writes) rolled back, so running it again is safe.
const batchAttempts = 3

// ProcessBatchOnce claims every event id of evs in one statement and runs fn
// once, in the claiming transaction, with the positions of the events not seen
// before (platform-events inbox.Store.ProcessBatch). Repositories and the
// event publisher join the transaction through the context.
func (r *IdempotencyRepository) ProcessBatchOnce(ctx context.Context, evs []port.InboxEvent, fn func(ctx context.Context, fresh []int) error) error {
	envs := make([]events.Envelope[json.RawMessage], len(evs))
	for i, e := range evs {
		envs[i] = events.Envelope[json.RawMessage]{ID: e.ID, Type: e.Type}
	}
	var err error
	for attempt := 1; attempt <= batchAttempts; attempt++ {
		err = r.store.ProcessBatch(ctx, envs, func(ctx context.Context, tx pgcommon.Tx, fresh []events.Envelope[json.RawMessage]) error {
			return fn(WithTx(ctx, tx), freshPositions(envs, fresh))
		})
		if err == nil || !retryableBatchError(err) {
			break
		}
		// A short jittered pause, so two replicas that deadlocked on the same
		// tenant's rows do not collide again in lockstep.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(10+rand.IntN(40)*attempt) * time.Millisecond):
		}
	}
	var invalid *inbox.InvalidEventIDsError
	if errors.As(err, &invalid) {
		return &port.InvalidEventIDsError{Indexes: invalid.Indexes}
	}
	return err
}

// retryableBatchError is a failure the whole batch can simply be re-run after:
// a deadlock or serialization conflict, or a row lock not obtained within
// lock_timeout (ingest waits at most 5 s behind a close in flight).
func retryableBatchError(err error) bool {
	return pgcommon.IsDeadlock(err) || pgcommon.IsSerializationFailure(err) || pgcommon.IsLockNotAvailable(err)
}

// freshPositions maps the fresh envelopes (a subsequence of envs, in order)
// back to their positions.
func freshPositions(envs, fresh []events.Envelope[json.RawMessage]) []int {
	out := make([]int, 0, len(fresh))
	next := 0
	for i := range envs {
		if next < len(fresh) && envs[i].ID == fresh[next].ID {
			out = append(out, i)
			next++
		}
	}
	return out
}
