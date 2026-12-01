package service

import (
	"bytes"
	"context"
	"errors"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// ErrIdempotencyKeyReused: the key was used within 24 h for a different
// request (409 IDEMPOTENCY_KEY_REUSED, LLD §5.5).
var ErrIdempotencyKeyReused = errors.New("idempotency key reused with a different request")

// Idempotency replays the stored response of a mutating internal or operator
// route for 24 h (LLD §5.1).
type Idempotency struct {
	tx    port.TxRunner
	store port.IdempotencyStore
}

// NewIdempotency wires it.
func NewIdempotency(tx port.TxRunner, store port.IdempotencyStore) *Idempotency {
	return &Idempotency{tx: tx, store: store}
}

// Replay returns the stored response for key, if one exists for the same
// request hash.
func (i *Idempotency) Replay(ctx context.Context, key string, hash []byte) (int, []byte, bool, error) {
	var stored []byte
	var status int
	var body []byte
	var found bool
	err := i.tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		stored, status, body, found, err = i.store.Lookup(ctx, key)
		return err
	})
	if err != nil || !found {
		return 0, nil, false, err
	}
	if !bytes.Equal(stored, hash) {
		return 0, nil, false, ErrIdempotencyKeyReused
	}
	return status, body, true, nil
}

// Save stores a response under key.
func (i *Idempotency) Save(ctx context.Context, key string, hash []byte, status int, body []byte) error {
	return i.tx.RunInTx(ctx, func(ctx context.Context) error {
		return i.store.Save(ctx, key, hash, status, body)
	})
}
