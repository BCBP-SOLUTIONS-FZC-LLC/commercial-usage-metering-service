package unit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

type fakeLifeStore struct {
	purged   bool
	state    domain.MeteringState
	last     *time.Time
	failOn   string
	calls    []string
	resetArg bool
}

func (f *fakeLifeStore) fail(op string) error {
	f.calls = append(f.calls, op)
	if f.failOn == op {
		return errors.New(op + " failed")
	}
	return nil
}
func (f *fakeLifeStore) IsPurged(context.Context, string) (bool, error) {
	return f.purged, f.fail("purged")
}
func (f *fakeLifeStore) RequestSync(context.Context, string, int64, time.Time) (bool, error) {
	return true, f.fail("request")
}
func (f *fakeLifeStore) LockTenant(context.Context, string) (domain.MeteringState, *time.Time, error) {
	return f.state, f.last, f.fail("lock")
}
func (f *fakeLifeStore) SetLifecycle(context.Context, string, domain.MeteringState, time.Time) error {
	return f.fail("set")
}
func (f *fakeLifeStore) SplitAtConversion(_ context.Context, _ string, _, _ time.Time, reset bool) error {
	f.resetArg = reset
	return f.fail("split")
}
func (f *fakeLifeStore) Purge(context.Context, string) error { return f.fail("purge") }

type passTx struct{}

func (passTx) RunInTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

func TestLifecycleService(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	ev := func(k domain.LifecycleKind) domain.LifecycleEvent {
		return domain.LifecycleEvent{Kind: k, TenantID: tA, At: at}
	}

	st := &fakeLifeStore{state: domain.MeteringActive}
	svc := service.NewLifecycleService(passTx{}, st, service.LifecycleConfig{ConversionReset: true})
	ok, err := svc.Lifecycle(ctx, ev(domain.LifecycleConverted))
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, []string{"purged", "lock", "set", "split", "request"}, st.calls)
	assert.True(t, st.resetArg)

	st = &fakeLifeStore{state: domain.MeteringActive}
	svc = service.NewLifecycleService(passTx{}, st, service.LifecycleConfig{})
	ok, err = svc.Lifecycle(ctx, ev(domain.LifecycleSuspended))
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, []string{"purged", "lock", "set"}, st.calls, "suspension requests no sync")

	for _, op := range []string{"purged", "lock", "set", "split", "request"} {
		st := &fakeLifeStore{state: domain.MeteringActive, failOn: op}
		_, err := service.NewLifecycleService(passTx{}, st, service.LifecycleConfig{}).Lifecycle(ctx, ev(domain.LifecycleConverted))
		assert.Error(t, err, op)
	}

	st = &fakeLifeStore{purged: true}
	ok, err = service.NewLifecycleService(passTx{}, st, service.LifecycleConfig{}).Lifecycle(ctx, ev(domain.LifecycleSuspended))
	require.NoError(t, err)
	assert.False(t, ok, "purged: ignored")
	ok, err = service.NewLifecycleService(passTx{}, st, service.LifecycleConfig{}).EntitlementsChanged(ctx, tA, 3)
	require.NoError(t, err)
	assert.False(t, ok)

	later := at.Add(time.Hour)
	st = &fakeLifeStore{state: domain.MeteringActive, last: &later}
	ok, err = service.NewLifecycleService(passTx{}, st, service.LifecycleConfig{}).Lifecycle(ctx, ev(domain.LifecycleSuspended))
	require.NoError(t, err)
	assert.False(t, ok, "older than the last applied event")

	st = &fakeLifeStore{}
	ok, err = service.NewLifecycleService(passTx{}, st, service.LifecycleConfig{}).EntitlementsChanged(ctx, tA, 3)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.NoError(t, service.NewLifecycleService(passTx{}, st, service.LifecycleConfig{}).Purge(ctx, tA))
	st.failOn = "purge"
	assert.Error(t, service.NewLifecycleService(passTx{}, st, service.LifecycleConfig{}).Purge(ctx, tA))
}
