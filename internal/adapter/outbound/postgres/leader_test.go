package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A health check that never answers (a blackholed connection) must not keep
// the leader leading: it times out after one tick and lead is cancelled.
func TestLeaderHold_HungCheckLosesTheLease(t *testing.T) {
	var changes []bool
	l := NewLeader(nil, time.Second, func(b bool) { changes = append(changes, b) })
	check := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	cancelled := make(chan struct{})
	lead := func(ctx context.Context) error { <-ctx.Done(); close(cancelled); return nil }

	start := time.Now()
	err := l.hold(context.Background(), check, 50*time.Millisecond, lead)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second, "bounded by the tick, not the TCP timeout")
	select {
	case <-cancelled:
	default:
		t.Fatal("lead was not cancelled")
	}
	assert.Equal(t, []bool{true, false}, changes)
}

func TestLeaderHold_FailedCheckAndNormalReturn(t *testing.T) {
	l := NewLeader(nil, time.Second, nil)
	boom := errors.New("backend gone")
	err := l.hold(context.Background(), func(context.Context) error { return boom }, 20*time.Millisecond,
		func(ctx context.Context) error { <-ctx.Done(); return nil })
	assert.ErrorIs(t, err, boom)

	err = l.hold(context.Background(), func(context.Context) error { return nil }, time.Hour,
		func(context.Context) error { return nil })
	assert.NoError(t, err, "lead returning ends the hold")
}
