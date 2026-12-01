package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events/mock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

const tenant = "aaaaaaaa-0000-4000-8000-000000000001"

// memInbox runs fn once per event id.
type memInbox struct{ seen map[string]bool }

func (m *memInbox) ProcessOnce(ctx context.Context, id, _ string, fn func(context.Context) error) (bool, error) {
	if m.seen[id] {
		return true, nil
	}
	if err := fn(ctx); err != nil {
		return false, err
	}
	m.seen[id] = true
	return false, nil
}

type svcCall struct {
	kind    string
	tenant  string
	version int64
	ev      domain.LifecycleEvent
}

type fakeSvc struct {
	calls []svcCall
	err   error
}

func (f *fakeSvc) EntitlementsChanged(_ context.Context, t string, v int64) (bool, error) {
	f.calls = append(f.calls, svcCall{kind: "changed", tenant: t, version: v})
	return true, f.err
}
func (f *fakeSvc) Lifecycle(_ context.Context, ev domain.LifecycleEvent) (bool, error) {
	f.calls = append(f.calls, svcCall{kind: "lifecycle", tenant: ev.TenantID, ev: ev})
	return true, f.err
}
func (f *fakeSvc) Purge(_ context.Context, t string) error {
	f.calls = append(f.calls, svcCall{kind: "purge", tenant: t})
	return f.err
}

type nopLog struct{}

func (nopLog) Info(string, map[string]interface{}) {}
func (nopLog) Warn(string, map[string]interface{}) {}

type harness struct {
	svc   *fakeSvc
	dlq   *mock.DLQPublisher
	inbox *memInbox
	cons  *mock.Consumer
}

func newHarness(queue string, withDLQ bool) *harness {
	h := &harness{svc: &fakeSvc{}, dlq: &mock.DLQPublisher{}, inbox: &memInbox{seen: map[string]bool{}}, cons: &mock.Consumer{}}
	var dlq events.DLQPublisher
	if withDLQ {
		dlq = h.dlq
	}
	h.cons.SetHandler(New(queue, h.inbox, h.svc, dlq, nopLog{}).Handle)
	return h
}

var at = time.Date(2026, 11, 14, 9, 30, 0, 0, time.UTC)

func env(typ string, data string) events.Envelope[json.RawMessage] {
	return events.Envelope[json.RawMessage]{ID: uuid.NewString(), Type: typ, Source: "test", Timestamp: at, Payload: json.RawMessage(data)}
}

// §7.3.2: a thin invalidation, as Entitlements builds it (snake_case type).
func TestEntitlementsChanged(t *testing.T) {
	h := newHarness(QueueEntitlementUsage, true)
	e := env("tenant_entitlements_changed", `{"tenant_id":"`+tenant+`","version":44,"cause":"addon_change"}`)
	require.NoError(t, h.cons.Inject(e))
	require.NoError(t, h.cons.Inject(e), "redelivery")
	require.NoError(t, h.cons.Inject(env("TenantEntitlementsChanged", `{"tenant_id":"`+tenant+`","version":45}`)))
	require.Len(t, h.svc.calls, 2, "a duplicate is applied once")
	assert.Equal(t, svcCall{kind: "changed", tenant: tenant, version: 44}, h.svc.calls[0])
	assert.Equal(t, int64(45), h.svc.calls[1].version)
	assert.Empty(t, h.dlq.Sent())
}

// §7.3.3: the envelope time is the moment; Billing's reactivation is skipped.
func TestLifecycleEvents(t *testing.T) {
	h := newHarness(QueueTenantUsage, true)
	data := `{"tenant_id":"` + tenant + `","realm":"r","source":"operator","reason":"never read","export_s3_key":"never read"}`
	for _, typ := range []string{"TenantConverted", "TenantSuspended", "TenantReactivated", "TenantOffboarded"} {
		require.NoError(t, h.cons.Inject(env(typ, data)), typ)
	}
	require.NoError(t, h.cons.Inject(env("TenantReactivated", `{"tenant_id":"`+tenant+`","source":"billing"}`)))
	require.NoError(t, h.cons.Inject(env("TrialExpired", `{"tenant_id":"`+tenant+`"}`)))
	require.Len(t, h.svc.calls, 4)
	kinds := []domain.LifecycleKind{domain.LifecycleConverted, domain.LifecycleSuspended, domain.LifecycleReactivated, domain.LifecycleOffboarded}
	for i, c := range h.svc.calls {
		assert.Equal(t, kinds[i], c.ev.Kind)
		assert.Equal(t, at, c.ev.At.UTC())
		assert.Equal(t, tenant, c.ev.TenantID)
	}
	assert.Len(t, h.inbox.seen, 6, "skipped types are still recorded, so they never storm")
}

// §15.2 on membership-usage-q.
func TestPurge(t *testing.T) {
	h := newHarness(QueueMembershipUsage, true)
	require.NoError(t, h.cons.Inject(env("TenantMembershipsPurged", `{"tenant_id":"`+tenant+`"}`)))
	assert.Equal(t, []svcCall{{kind: "purge", tenant: tenant}}, h.svc.calls)
}

// §7.4: a message that can never be applied goes to the DLQ at once.
func TestRejections(t *testing.T) {
	for name, e := range map[string]events.Envelope[json.RawMessage]{
		"no tenant":       env("TenantSuspended", `{"realm":"r"}`),
		"nil tenant":      env("TenantSuspended", `{"tenant_id":"00000000-0000-0000-0000-000000000000"}`),
		"not an object":   env("TenantSuspended", `[1]`),
		"no version":      env("tenant_entitlements_changed", `{"tenant_id":"`+tenant+`"}`),
		"version 0":       env("tenant_entitlements_changed", `{"tenant_id":"`+tenant+`","version":0}`),
		"purge no tenant": env("TenantMembershipsPurged", `{}`),
	} {
		h := newHarness(QueueTenantUsage, true)
		require.NoError(t, h.cons.Inject(e), name)
		assert.Len(t, h.dlq.Sent(), 1, name)
		assert.Empty(t, h.svc.calls, name)
	}
	// Envelope tenant disagreeing with data.
	h := newHarness(QueueTenantUsage, true)
	e := env("TenantSuspended", `{"tenant_id":"`+tenant+`"}`)
	e.TenantID = "bbbbbbbb-0000-4000-8000-000000000002"
	require.NoError(t, h.cons.Inject(e))
	assert.Len(t, h.dlq.Sent(), 1)
	// No envelope time on a lifecycle event.
	h = newHarness(QueueTenantUsage, true)
	e = env("TenantSuspended", `{"tenant_id":"`+tenant+`"}`)
	e.Timestamp = time.Time{}
	h2 := New(QueueTenantUsage, h.inbox, h.svc, h.dlq, nopLog{})
	assert.Error(t, h2.Handle(context.Background(), e), "no source message: left to the queue's redrive")
	assert.Empty(t, h.svc.calls)
	// No DLQ publisher: the reject is returned.
	h = newHarness(QueueTenantUsage, false)
	assert.Error(t, h.cons.Inject(env("TenantSuspended", `{}`)))
	// A failing DLQ is an error (the message stays).
	h = newHarness(QueueTenantUsage, true)
	h.dlq.SetError(errors.New("sqs down"))
	assert.Error(t, h.cons.Inject(env("TenantSuspended", `{}`)))
}

func TestServiceErrorIsRetried(t *testing.T) {
	h := newHarness(QueueTenantUsage, true)
	h.svc.err = errors.New("db down")
	e := env("TenantSuspended", `{"tenant_id":"`+tenant+`","source":"operator"}`)
	assert.Error(t, h.cons.Inject(e))
	assert.Empty(t, h.dlq.Sent())
	assert.Empty(t, h.inbox.seen, "not recorded: redelivered")
	h.svc.err = nil
	require.NoError(t, h.cons.Inject(e))
	assert.Len(t, h.svc.calls, 2)
}
