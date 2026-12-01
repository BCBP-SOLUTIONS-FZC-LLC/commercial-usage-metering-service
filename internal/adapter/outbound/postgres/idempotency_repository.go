package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/jackc/pgx/v5"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// IdempotencyRepository implements port.Inbox over platform-events'
// processed_events ledger, one per consumer (queue) name. It is the only
// place that uses pkg/inbox beyond its schema (check-events-platform.sh).
// The pool is the sysPool: usage_system owns processed_events (LLD §4.2.12).
type IdempotencyRepository struct {
	store *inbox.Store
}

var _ port.Inbox = (*IdempotencyRepository)(nil)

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
	err := r.store.Process(ctx, env, func(ctx context.Context, tx pgx.Tx) error {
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
