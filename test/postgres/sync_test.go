//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// ── fakes for the worker's outside world ──────────────────────────────────

type fakeEnt struct {
	mu        sync.Mutex
	sets      map[string]domain.EffectiveLimits
	errs      map[string]error
	drawdowns []domain.Drawdown
	ddErr     error
	covered   func(d domain.Drawdown) int64 // default: all of it
}

func (f *fakeEnt) EffectiveLimits(_ context.Context, id string) (domain.EffectiveLimits, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.errs[id]; err != nil {
		return domain.EffectiveLimits{}, err
	}
	e, ok := f.sets[id]
	if !ok {
		return domain.EffectiveLimits{}, domain.ErrTenantUnknown
	}
	return e, nil
}

func (f *fakeEnt) RecordDrawdown(_ context.Context, d domain.Drawdown) (domain.DrawdownResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drawdowns = append(f.drawdowns, d)
	if f.ddErr != nil {
		return domain.DrawdownResult{}, f.ddErr
	}
	covered := d.Tokens
	if f.covered != nil {
		covered = f.covered(d)
	}
	return domain.DrawdownResult{DrawdownID: "dd-" + d.RequestID[:8], TokensCovered: covered, RecordedAt: time.Now().UTC()}, nil
}

type fakeRenderer struct {
	mu         sync.Mutex
	configured map[domain.RenderTarget]bool
	applied    map[domain.RenderTarget][]domain.DesiredValueFor
	removed    []string
	applyErr   error
	active     bool
}

func (f *fakeRenderer) Configured(t domain.RenderTarget) bool { return f.configured[t] }
func (f *fakeRenderer) Apply(_ context.Context, t domain.RenderTarget, _ string, e []domain.DesiredValueFor) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.applyErr != nil {
		return "", f.applyErr
	}
	f.applied[t] = append(f.applied[t], e...)
	return "451", nil
}
func (f *fakeRenderer) Remove(_ context.Context, t domain.RenderTarget, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.configured[t] {
		return "", port.ErrTargetNotConfigured
	}
	f.removed = append(f.removed, string(t)+":"+id)
	return "452", nil
}
func (f *fakeRenderer) Status(context.Context, domain.RenderTarget, string) (bool, error) {
	return f.active, nil
}

type fakeCeilings struct {
	mu  sync.Mutex
	obs map[string]domain.ObservedCeiling
	err error
}

func (f *fakeCeilings) Read(_ context.Context, ids []string) (map[string]domain.ObservedCeiling, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]domain.ObservedCeiling{}
	for _, id := range ids {
		if o, ok := f.obs[id]; ok {
			out[id] = o
		} else {
			out[id] = domain.ObservedCeiling{Missing: true}
		}
	}
	return out, nil
}

type fakeCounts struct {
	counts map[string]int64
	err    error
}

func (f *fakeCounts) Read(_ context.Context, ids []string, _ time.Time) (map[string]int64, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]int64{}
	for _, id := range ids {
		if n, ok := f.counts[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

type syncObs struct {
	mu      sync.Mutex
	reads   map[string]int
	applies map[string]int
	events  map[string]int
	samples [2]int
	gauges  port.SyncGauges
}

func (o *syncObs) CeilingRead(outcome string) { o.mu.Lock(); o.reads[outcome]++; o.mu.Unlock() }
func (o *syncObs) RenderApply(t domain.RenderTarget, outcome string) {
	o.mu.Lock()
	o.applies[string(t)+":"+outcome]++
	o.mu.Unlock()
}
func (o *syncObs) RenderLatency(domain.RenderTarget, time.Duration) {}
func (o *syncObs) QuotaEvent(typ string, r domain.Resource) {
	o.mu.Lock()
	o.events[typ+":"+string(r)]++
	o.mu.Unlock()
}
func (o *syncObs) APISample(ok bool) {
	if ok {
		o.samples[0]++
	} else {
		o.samples[1]++
	}
}
func (o *syncObs) Gauges(g port.SyncGauges) { o.gauges = g }

type worker struct {
	svc      *service.SyncService
	ent      *fakeEnt
	renderer *fakeRenderer
	ceilings *fakeCeilings
	counts   *fakeCounts
	obs      *syncObs
	now      *time.Time
}

func newWorker(t *testing.T, d *db, render bool) *worker {
	t.Helper()
	v, err := eventbus.NewValidator()
	require.NoError(t, err)
	now := time.Now().UTC()
	w := &worker{
		ent:      &fakeEnt{sets: map[string]domain.EffectiveLimits{}, errs: map[string]error{}},
		renderer: &fakeRenderer{configured: map[domain.RenderTarget]bool{domain.TargetIngressAPI: true}, applied: map[domain.RenderTarget][]domain.DesiredValueFor{}, active: true},
		ceilings: &fakeCeilings{obs: map[string]domain.ObservedCeiling{}},
		counts:   &fakeCounts{counts: map[string]int64{}},
		obs:      &syncObs{reads: map[string]int{}, applies: map[string]int{}, events: map[string]int{}},
		now:      &now,
	}
	w.svc = service.NewSyncService(service.SyncDeps{
		Tx: postgres.NewTxRunner(d.system), Store: postgres.SyncStore{}, Entitlements: w.ent,
		Renderer: w.renderer, Ceilings: w.ceilings, APICount: w.counts,
		Publisher: eventbus.NewPublisher(v, "worker", nil), IDs: eventbus.IDs{}, Observer: w.obs,
	}, service.SyncConfig{
		RenderEnabled: render, QuotaEvents: true, Debounce: time.Nanosecond, AckTimeout: time.Second, AckPoll: time.Millisecond,
		ENTReadRPS: 1000,
		Now:        func() time.Time { return w.now.Add(time.Second) }, // past the debounce
		Sleep:      func(_ context.Context, d time.Duration) error { *w.now = w.now.Add(d); return nil },
	})
	return w
}

// sync syncs one tenant, creating its row first as a consumer or ingest
// would have.
func (w *worker) sync(t *testing.T, d *db, tenant string) {
	t.Helper()
	require.NoError(t, exec(context.Background(), d.system, `INSERT INTO tenant_metering (tenant_id) VALUES ($1) ON CONFLICT DO NOTHING`, tenant))
	require.NoError(t, w.svc.SyncTenant(context.Background(), tenant))
}

func lifecycleSvc(d *db, at time.Time, reset bool) *service.LifecycleService {
	return service.NewLifecycleService(postgres.NewTxRunner(d.system), postgres.LifecycleStore{},
		service.LifecycleConfig{ConversionReset: reset, Now: func() time.Time { return at }})
}

func limits(tenant string, version, quota int64, budget *int64) domain.EffectiveLimits {
	return domain.EffectiveLimits{TenantID: tenant, Version: version, State: domain.EntitlementActive, PlanCode: "pro",
		ModelTier: "standard", TokenQuota: &quota, APIBudget: budget, APIRateRPS: 20}
}

func syncRow(t *testing.T, d *db, tenant string, target domain.RenderTarget) (desired string, ackedVersion *int64, mismatch *time.Time, frozen bool, attempts int) {
	t.Helper()
	require.NoError(t, queryRow(context.Background(), d.system, `SELECT desired_value::text, acked_version, mismatch_since, frozen, attempts
		FROM limit_sync_state WHERE tenant_id = $1 AND target = $2`, []any{tenant, string(target)},
		&desired, &ackedVersion, &mismatch, &frozen, &attempts))
	return
}

func requested(t *testing.T, d *db, tenant string) bool {
	t.Helper()
	return queryInt(t, context.Background(), d.system,
		`SELECT count(*) FROM tenant_metering WHERE tenant_id = $1 AND sync_requested_at IS NOT NULL`, tenant) == 1
}

// ── §7.3.2 → §8.4 → §8.4.1 end to end ─────────────────────────────────────

// §7.3.2: TenantEntitlementsChanged requests a sync; the worker re-reads
// ENT-I1, stores the read, builds the desired state of each target and reads
// the ceiling back. A later event at or below the stored version is skipped.
func TestSync_EventToDesiredStateAndReadBack(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, false)
	life := lifecycleSvc(d, *w.now, true)
	tenant := newTenant()

	ok, err := life.EntitlementsChanged(ctx, tenant, 44)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.True(t, requested(t, d, tenant), "the tenant row is created with the request")

	w.ent.sets[tenant] = limits(tenant, 44, 1_000_000, nil)
	w.ceilings.obs[tenant] = domain.ObservedCeiling{Value: 1_000_000}
	n, err := w.svc.ProcessSyncRequests(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.False(t, requested(t, d, tenant), "cleared")

	var version int64
	var plan, tier, eff string
	require.NoError(t, queryRow(ctx, d.system, `SELECT entitlement_version, plan_code, model_tier, effective_limits::text
		FROM tenant_metering WHERE tenant_id = $1`, []any{tenant}, &version, &plan, &tier, &eff))
	assert.Equal(t, int64(44), version)
	assert.Equal(t, "standard", tier)
	assert.JSONEq(t, `{"llm_token_quota_monthly":{"value":1000000,"addon_balance":0},
		"api_request_budget_monthly":{"value":null},"api_rate_limit_rps":{"value":20}}`, eff)

	desired, acked, mismatch, frozen, _ := syncRow(t, d, tenant, domain.TargetGatewayTokens)
	assert.JSONEq(t, `{"limit":1000000}`, desired)
	require.NotNil(t, acked, "read back equal: acknowledged")
	assert.Equal(t, int64(44), *acked)
	assert.Nil(t, mismatch)
	assert.False(t, frozen)
	desired, acked, _, _, _ = syncRow(t, d, tenant, domain.TargetIngressAPI)
	assert.JSONEq(t, `{"rps":20,"budget":null}`, desired)
	assert.Nil(t, acked, "FEATURE_LIMIT_RENDER off: nothing written, nothing acknowledged")
	assert.Equal(t, 1, w.obs.reads["ok"])

	ok, err = life.EntitlementsChanged(ctx, tenant, 44)
	require.NoError(t, err)
	assert.False(t, ok, "version already applied: skipped")
	assert.False(t, requested(t, d, tenant))
	ok, err = life.EntitlementsChanged(ctx, tenant, 45)
	require.NoError(t, err)
	assert.True(t, ok)

	// TM-1, USG-INV-7: an older read is discarded.
	w.ent.sets[tenant] = limits(tenant, 43, 5, nil)
	_, err = w.svc.ProcessSyncRequests(ctx)
	require.NoError(t, err)
	desired, _, _, _, _ = syncRow(t, d, tenant, domain.TargetGatewayTokens)
	assert.JSONEq(t, `{"limit":1000000}`, desired)
	assert.Equal(t, int64(44), queryInt(t, ctx, d.system, `SELECT entitlement_version FROM tenant_metering WHERE tenant_id = $1`, tenant))
	assert.False(t, requested(t, d, tenant), "discarded and cleared")
}

// §8.4.1 steps 3–5: lower, higher and missing are recorded, never written;
// a later match clears mismatch_since.
func TestSync_CeilingMismatchKinds(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, false)
	tenants := map[string]domain.ObservedCeiling{
		newTenant(): {Value: 900},
		newTenant(): {Value: 1100},
		newTenant(): {Missing: true},
		newTenant(): {Unlimited: true},
	}
	for id, o := range tenants {
		w.ent.sets[id] = limits(id, 1, 1000, nil)
		w.ceilings.obs[id] = o
		w.sync(t, d, id)
		_, acked, mismatch, _, _ := syncRow(t, d, id, domain.TargetGatewayTokens)
		assert.Nil(t, acked)
		assert.NotNil(t, mismatch)
	}
	require.NoError(t, w.svc.RefreshGauges(ctx))
	g := w.obs.gauges
	assert.Equal(t, 1, g.CeilingMismatch[domain.CeilingLower])
	assert.Equal(t, 2, g.CeilingMismatch[domain.CeilingHigher], "unlimited is above 1000")
	assert.Equal(t, 1, g.CeilingMismatch[domain.CeilingMissing])
	assert.Equal(t, int64(1), g.VersionDrift[domain.TargetGatewayTokens])

	// Entitlements repairs it; the periodic check of unmatched rows sees it.
	for id := range tenants {
		w.ceilings.obs[id] = domain.ObservedCeiling{Value: 1000}
	}
	*w.now = w.now.Add(time.Minute)
	require.NoError(t, w.svc.CheckCeilings(ctx, nil, true))
	for id := range tenants {
		_, acked, mismatch, _, _ := syncRow(t, d, id, domain.TargetGatewayTokens)
		assert.NotNil(t, acked)
		assert.Nil(t, mismatch)
	}
	require.NoError(t, w.svc.RefreshGauges(ctx))
	assert.Zero(t, w.obs.gauges.CeilingMismatch[domain.CeilingLower]+w.obs.gauges.CeilingMismatch[domain.CeilingMissing])

	// Valkey unreachable: skipped, nothing changes (§9.5).
	w.ceilings.err = errors.New("NOAUTH")
	require.NoError(t, w.svc.CheckCeilings(ctx, nil, false))
	assert.Equal(t, 1, w.obs.reads["error"])
}

// §8.4 steps 4–5: only changed tenants are sent; the ack moves acked_*;
// a failed apply counts an attempt; the allow-list without an API stays
// pending (UM-OQ-11).
func TestSync_RenderAndAcknowledge(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, true)
	a, b := newTenant(), newTenant()
	budget := int64(50_000)
	for _, id := range []string{a, b} {
		w.ent.sets[id] = limits(id, 3, 1000, &budget)
		w.sync(t, d, id)
	}
	require.NoError(t, w.svc.Render(ctx, domain.TargetIngressAPI))
	require.Len(t, w.renderer.applied[domain.TargetIngressAPI], 2)
	_, acked, _, _, _ := syncRow(t, d, a, domain.TargetIngressAPI)
	require.NotNil(t, acked)
	assert.Equal(t, int64(3), *acked)
	assert.Equal(t, 1, w.obs.applies["ingress_api:acknowledged"])
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM render_applies WHERE status = 'acknowledged' AND remote_revision = '451'`))

	require.NoError(t, w.svc.Render(ctx, domain.TargetIngressAPI))
	assert.Len(t, w.renderer.applied[domain.TargetIngressAPI], 2, "nothing changed: nothing sent")

	// Same value at a newer version: acknowledged without a send.
	w.ent.sets[a] = limits(a, 4, 1000, &budget)
	w.sync(t, d, a)
	_, acked, _, _, _ = syncRow(t, d, a, domain.TargetIngressAPI)
	assert.Equal(t, int64(4), *acked)

	// A changed value fails to apply: an attempt, then it is sent again.
	budget2 := int64(60_000)
	w.ent.sets[a] = limits(a, 5, 1000, &budget2)
	w.sync(t, d, a)
	w.renderer.applyErr = errors.New("503")
	assert.Error(t, w.svc.Render(ctx, domain.TargetIngressAPI))
	_, _, _, _, attempts := syncRow(t, d, a, domain.TargetIngressAPI)
	assert.Equal(t, 1, attempts)
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM render_applies WHERE status = 'failed'`))
	w.renderer.applyErr = nil
	require.NoError(t, w.svc.Render(ctx, domain.TargetIngressAPI), "in backoff: skipped")
	*w.now = w.now.Add(time.Minute)
	require.NoError(t, w.svc.Render(ctx, domain.TargetIngressAPI))
	_, acked, _, _, attempts = syncRow(t, d, a, domain.TargetIngressAPI)
	assert.Equal(t, int64(5), *acked)
	assert.Zero(t, attempts)

	// Not active everywhere within RENDER_ACK_TIMEOUT: a timeout, no ack.
	w.ent.sets[b] = limits(b, 9, 1000, &budget2)
	w.sync(t, d, b)
	w.renderer.active = false
	*w.now = w.now.Add(time.Hour)
	assert.Error(t, w.svc.Render(ctx, domain.TargetIngressAPI))
	assert.Equal(t, 1, w.obs.applies["ingress_api:timeout"])

	// The allow-list has no configuration API: pending, never sent.
	require.NoError(t, w.svc.Render(ctx, domain.TargetGatewayModelTier))
	assert.Empty(t, w.renderer.applied[domain.TargetGatewayModelTier])
	require.NoError(t, w.svc.RefreshGauges(ctx))
	assert.Equal(t, int64(9), w.obs.gauges.VersionDrift[domain.TargetGatewayModelTier])

	// A new leader supersedes what the old one left submitted.
	require.NoError(t, exec(ctx, d.system, `INSERT INTO render_applies (apply_id, target, tenant_count, status) VALUES ($1, 'ingress_api', 1, 'submitted')`, uuid.NewString()))
	require.NoError(t, w.svc.LeaderStarted(ctx))
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM render_applies WHERE status = 'submitted'`))
}

// §8.3 + §8.4 step 6 + USG-INV-5: a raised limit makes an exceeded counter
// restorable; TenantQuotaRestored is emitted once the ceiling read back
// admits the tenant, and not before.
func TestSync_RestoreAfterReadBack(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, true)
	tenant := newTenant()
	knownLimit(t, d, tenant, 1000)
	ingest := ingestService(t, d, *w.now)
	_, err := ingest.IngestBatch(ctx, []domain.UsageRecord{usage(tenant, w.now.Add(-time.Minute), 1000, domain.PayerTenant)})
	require.NoError(t, err)
	_, _, _, state := counter(t, d, tenant, domain.MonthStart(*w.now))
	require.Equal(t, "exceeded", state)

	w.ent.sets[tenant] = limits(tenant, 2, 2000, nil)
	w.ceilings.obs[tenant] = domain.ObservedCeiling{Value: 1000} // Entitlements has not written yet
	w.sync(t, d, tenant)
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_counters WHERE tenant_id = $1 AND restore_pending`, tenant))
	n, err := w.svc.EmitRestores(ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "the ceiling read back is lower: held")
	require.NoError(t, w.svc.RefreshGauges(ctx))
	assert.Equal(t, 1, w.obs.gauges.RestoresHeld[domain.ResourceLLMTokens])

	w.ceilings.obs[tenant] = domain.ObservedCeiling{Value: 2000}
	require.NoError(t, w.svc.CheckCeilings(ctx, nil, true))
	n, err = w.svc.EmitRestores(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	n, err = w.svc.EmitRestores(ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "once")

	var payload string
	require.NoError(t, queryRow(ctx, d.system, `SELECT payload::text FROM outbox_events WHERE event_type = 'TenantQuotaRestored'`, nil, &payload))
	var env struct {
		Data domain.QuotaRestoredPayload `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(payload), &env))
	assert.Equal(t, int64(2000), *env.Data.Limit)
	assert.Equal(t, domain.RestoreLimitRaised, env.Data.Cause)
	assert.Equal(t, int64(2), env.Data.EntitlementVersion)
	assert.Nil(t, env.Data.Detail)
	assert.Equal(t, 1, w.obs.events["TenantQuotaRestored:llm_tokens"])
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM quota_event_log
		WHERE tenant_id = $1 AND event_type = 'TenantQuotaRestored' AND limit_value = 2000 AND cause = 'limit_raised'`, tenant))
}

// A limit that returns to an earlier value within a period (pack added, pack
// expired, pack added again) is a new episode: the second Exceeded and the
// second Restored are emitted, not dropped by a log key that has seen the
// limit before. Without it the restore cleared restore_pending and sent
// nothing, so the AI team's runs were never resumed.
func TestSync_LimitReturnsToAnEarlierValue(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, true)
	tenant := newTenant()
	knownLimit(t, d, tenant, 1000)
	ingest := ingestService(t, d, *w.now)
	_, err := ingest.IngestBatch(ctx, []domain.UsageRecord{usage(tenant, w.now.Add(-time.Minute), 1000, domain.PayerTenant)})
	require.NoError(t, err)

	events := func(typ string) int64 {
		return queryInt(t, ctx, d.system, `SELECT count(*) FROM outbox_events WHERE event_type = $1 AND tenant_id = $2`, typ, tenant)
	}
	raise := func(version int64, limit int64) int {
		w.ent.sets[tenant] = limits(tenant, version, limit, nil)
		w.ceilings.obs[tenant] = domain.ObservedCeiling{Value: limit}
		w.sync(t, d, tenant)
		require.NoError(t, w.svc.CheckCeilings(ctx, nil, true))
		n, err := w.svc.EmitRestores(ctx)
		require.NoError(t, err)
		return n
	}
	require.Equal(t, int64(1), events("TenantQuotaExceeded"))

	assert.Equal(t, 1, raise(2, 2000), "first restore")
	assert.Equal(t, int64(1), events("TenantQuotaRestored"))

	// The pack expires: the limit is 1000 again and the tenant is over it.
	w.ent.sets[tenant] = limits(tenant, 3, 1000, nil)
	w.ceilings.obs[tenant] = domain.ObservedCeiling{Value: 1000}
	w.sync(t, d, tenant)
	assert.Equal(t, int64(2), events("TenantQuotaExceeded"), "exceeded again at the same limit is a new episode")

	assert.Equal(t, 1, raise(4, 2000), "second restore at the same limit")
	assert.Equal(t, int64(2), events("TenantQuotaRestored"), "the restore at 2000 is emitted again, not dropped")
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_counters WHERE tenant_id = $1 AND restore_pending`, tenant))

	// A redelivery inside one episode is still dropped (USG-EVT-1).
	n, err := w.svc.EmitRestores(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Equal(t, int64(2), events("TenantQuotaRestored"))
}

// §12: while FEATURE_LIMIT_RENDER is off no restore is emitted.
func TestSync_NoRestoreWithRenderOff(t *testing.T) {
	d := newDB(t)
	w := newWorker(t, d, false)
	n, err := w.svc.EmitRestores(context.Background())
	require.NoError(t, err)
	assert.Zero(t, n)
}

// §8.2: max(previous, sample), evaluated against the finite budget.
func TestSync_APISampling(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, false)
	tenant, noBudget := newTenant(), newTenant()
	budget := int64(100)
	w.ent.sets[tenant] = limits(tenant, 1, 1000, &budget)
	w.ent.sets[noBudget] = limits(noBudget, 1, 1000, nil)
	w.sync(t, d, tenant)
	w.sync(t, d, noBudget)

	apiUsed := func() int64 {
		return queryInt(t, ctx, d.system, `SELECT used_tenant FROM usage_counters WHERE tenant_id = $1 AND resource = 'api_requests'`, tenant)
	}
	w.counts.counts[tenant] = 85
	w.counts.counts[noBudget] = 5
	require.NoError(t, w.svc.SampleAPI(ctx))
	assert.Equal(t, int64(85), apiUsed())
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_counters WHERE tenant_id = $1 AND resource = 'api_requests'`, noBudget),
		"no finite budget: not sampled")
	assert.Equal(t, 1, w.obs.events["TenantQuotaWarning:api_requests"])

	w.counts.counts[tenant] = 40
	require.NoError(t, w.svc.SampleAPI(ctx))
	assert.Equal(t, int64(85), apiUsed(), "a smaller sample is never applied")

	w.counts.err = errors.New("down")
	require.NoError(t, w.svc.SampleAPI(ctx))
	assert.Equal(t, 1, w.obs.samples[1])
}

// §8.9: suspension freezes (no render, no check, no restore); reactivation
// unfreezes and requests a sync; offboarding removes the entries and stops
// the read-back. TM-2: nothing moves an offboarded tenant back.
func TestLifecycle_SuspendReactivateOffboard(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, true)
	tenant := newTenant()
	budget := int64(500)
	w.ent.sets[tenant] = limits(tenant, 1, 1000, &budget)
	w.sync(t, d, tenant)
	require.NoError(t, w.svc.Render(ctx, domain.TargetIngressAPI))

	t0 := *w.now
	life := lifecycleSvc(d, t0, true)
	ev := func(k domain.LifecycleKind, at time.Time) domain.LifecycleEvent {
		return domain.LifecycleEvent{Kind: k, TenantID: tenant, At: at}
	}
	applied, err := life.Lifecycle(ctx, ev(domain.LifecycleSuspended, t0))
	require.NoError(t, err)
	assert.True(t, applied)
	_, _, _, frozen, _ := syncRow(t, d, tenant, domain.TargetIngressAPI)
	assert.True(t, frozen)

	budget2 := int64(900)
	w.ent.sets[tenant] = limits(tenant, 2, 1000, &budget2)
	w.sync(t, d, tenant)
	require.NoError(t, w.svc.Render(ctx, domain.TargetIngressAPI))
	assert.Len(t, w.renderer.applied[domain.TargetIngressAPI], 1, "frozen: not re-rendered")

	applied, err = life.Lifecycle(ctx, ev(domain.LifecycleReactivated, t0.Add(-time.Minute)))
	require.NoError(t, err)
	assert.False(t, applied, "older than the suspension")
	applied, err = life.Lifecycle(ctx, ev(domain.LifecycleReactivated, t0.Add(time.Minute)))
	require.NoError(t, err)
	assert.True(t, applied)
	assert.True(t, requested(t, d, tenant))
	_, err = w.svc.ProcessSyncRequests(ctx)
	require.NoError(t, err)
	require.NoError(t, w.svc.Render(ctx, domain.TargetIngressAPI))
	assert.Len(t, w.renderer.applied[domain.TargetIngressAPI], 2, "unfrozen and re-rendered")

	applied, err = life.Lifecycle(ctx, ev(domain.LifecycleOffboarded, t0.Add(2*time.Minute)))
	require.NoError(t, err)
	assert.True(t, applied)
	applied, err = life.Lifecycle(ctx, ev(domain.LifecycleReactivated, t0.Add(time.Hour)))
	require.NoError(t, err)
	assert.False(t, applied, "TM-2")
	require.NoError(t, w.svc.RemoveStopped(ctx))
	assert.Contains(t, w.renderer.removed, "ingress_api:"+tenant)
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM limit_sync_state WHERE tenant_id = $1 AND target IN ('ingress_api', 'gateway_tokens')`, tenant))
	// The allow-list has no API: its row stays for the removal once it does.
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM limit_sync_state WHERE tenant_id = $1`, tenant))
}

// §8.8 (FEATURE_CONVERSION_RESET=true): the month splits at the envelope
// time; the trial part goes to closing for the close job; an exceeded
// counter becomes restorable with window_reset and detail "conversion".
func TestLifecycle_ConversionSplit(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, true)
	tenant := newTenant()
	now := *w.now
	month := domain.MonthStart(now)
	if now.Sub(month) < 2*time.Hour {
		t.Skip("too close to a month boundary for this scenario")
	}
	converted := domain.DBTime(now.Add(-time.Hour))
	knownLimit(t, d, tenant, 1000)
	ingest := ingestService(t, d, now)
	_, err := ingest.IngestBatch(ctx, []domain.UsageRecord{usage(tenant, converted.Add(-time.Minute), 1000, domain.PayerTenant)})
	require.NoError(t, err)

	life := lifecycleSvc(d, now, true)
	_, err = life.Lifecycle(ctx, domain.LifecycleEvent{Kind: domain.LifecycleConverted, TenantID: tenant, At: converted})
	require.NoError(t, err)
	_, err = life.Lifecycle(ctx, domain.LifecycleEvent{Kind: domain.LifecycleConverted, TenantID: tenant, At: converted})
	require.NoError(t, err, "a repeat changes nothing")

	type period struct {
		start, end time.Time
		kind, st   string
	}
	var ps []period
	require.NoError(t, withRows(ctx, d, `SELECT period_start, period_end, kind::text, status::text FROM usage_periods
		WHERE tenant_id = '`+tenant+`' ORDER BY period_start`, func(scan func(...any) error) error {
		var p period
		if err := scan(&p.start, &p.end, &p.kind, &p.st); err != nil {
			return err
		}
		ps = append(ps, p)
		return nil
	}))
	require.Len(t, ps, 2)
	assert.Equal(t, period{month, converted, "monthly", "closing"}, period{ps[0].start.UTC(), ps[0].end.UTC(), ps[0].kind, ps[0].st})
	assert.Equal(t, converted, ps[1].start.UTC())
	assert.Equal(t, "conversion_split", ps[1].kind)
	assert.Equal(t, "open", ps[1].st)
	var convertedAt time.Time
	require.NoError(t, queryRow(ctx, d.system, `SELECT converted_at FROM tenant_metering WHERE tenant_id = $1`, []any{tenant}, &convertedAt))
	assert.Equal(t, converted, convertedAt.UTC(), "the envelope time, Entitlements' reset moment")

	// A record after the conversion counts in the paid part; one before, in
	// the trial part, which is closing, not closed (§8.1 step 3).
	_, err = ingest.IngestBatch(ctx, []domain.UsageRecord{
		usage(tenant, converted.Add(time.Minute), 7, domain.PayerTenant),
		usage(tenant, converted.Add(-2*time.Minute), 3, domain.PayerTenant)})
	require.NoError(t, err)
	used, _, _, _ := counter(t, d, tenant, converted)
	assert.Equal(t, int64(7), used)
	used, _, _, _ = counter(t, d, tenant, month)
	assert.Equal(t, int64(1003), used)

	// The paid limits arrive; the ceiling (reset by Entitlements) reads back.
	w.ent.sets[tenant] = limits(tenant, 2, 5000, nil)
	w.ceilings.obs[tenant] = domain.ObservedCeiling{Value: 5000}
	w.sync(t, d, tenant)
	n, err := w.svc.EmitRestores(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	var payload string
	require.NoError(t, queryRow(ctx, d.system, `SELECT payload::text FROM outbox_events WHERE event_type = 'TenantQuotaRestored'`, nil, &payload))
	var env struct {
		Data domain.QuotaRestoredPayload `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(payload), &env))
	assert.Equal(t, domain.RestoreWindowReset, env.Data.Cause)
	require.NotNil(t, env.Data.Detail)
	assert.Equal(t, "conversion", *env.Data.Detail)
	assert.Equal(t, converted, env.Data.PeriodStart.UTC())

	// FEATURE_CONVERSION_RESET=false (rollback): converted_at only.
	other := newTenant()
	_, err = lifecycleSvc(d, now, false).Lifecycle(ctx, domain.LifecycleEvent{Kind: domain.LifecycleConverted, TenantID: other, At: converted})
	require.NoError(t, err)
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_periods WHERE tenant_id = $1`, other))
}

// §15.2: one transaction, financial records kept, a tombstone; rendered
// entries are removed by the worker afterwards; later events are ignored.
func TestLifecycle_Purge(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, true)
	tenant := newTenant()
	knownLimit(t, d, tenant, 1000)
	_, err := ingestService(t, d, *w.now).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, w.now.Add(-time.Minute), 10, domain.PayerTenant)})
	require.NoError(t, err)
	budget := int64(50)
	w.ent.sets[tenant] = limits(tenant, 2, 1000, &budget)
	w.sync(t, d, tenant)
	require.NoError(t, w.svc.Render(ctx, domain.TargetIngressAPI))

	life := lifecycleSvc(d, *w.now, true)
	require.NoError(t, life.Purge(ctx, tenant))
	require.NoError(t, life.Purge(ctx, tenant), "a repeat is a no-op")
	for _, table := range []string{"usage_events", "usage_counters", "usage_periods", "quota_event_log", "tenant_metering"} {
		assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, tenant), table)
	}
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM purged_tenants WHERE tenant_id = $1`, tenant))
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM limit_sync_state WHERE tenant_id = $1`, tenant),
		"the rendered ingress entry waits for its removal")

	require.NoError(t, w.svc.RemoveStopped(ctx))
	assert.Contains(t, w.renderer.removed, "ingress_api:"+tenant)
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM limit_sync_state WHERE tenant_id = $1`, tenant))

	ok, err := life.EntitlementsChanged(ctx, tenant, 9)
	require.NoError(t, err)
	assert.False(t, ok, "purged: ignored")
	applied, err := life.Lifecycle(ctx, domain.LifecycleEvent{Kind: domain.LifecycleSuspended, TenantID: tenant, At: *w.now})
	require.NoError(t, err)
	assert.False(t, applied)
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM tenant_metering WHERE tenant_id = $1`, tenant), "never re-created")
}

// §8.4 step 1: the resync requests tenants not synced within the interval;
// a 404 NOT_FOUND clears the request and renders nothing; an unavailable
// Entitlements keeps it, with backoff.
func TestSync_ResyncUnknownAndUnavailable(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, false)
	unknown, down, gone := newTenant(), newTenant(), newTenant()
	for _, id := range []string{unknown, down, gone} {
		require.NoError(t, exec(ctx, d.system, `INSERT INTO tenant_metering (tenant_id, updated_at) VALUES ($1, now() - interval '1 hour')`, id))
	}
	require.NoError(t, exec(ctx, d.system, `UPDATE tenant_metering SET state = 'offboarded' WHERE tenant_id = $1`, gone))
	require.NoError(t, exec(ctx, d.system, `UPDATE tenant_metering SET updated_at = now() - interval '1 hour' WHERE tenant_id = $1`, gone))

	n, err := w.svc.Resync(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, n, "offboarded tenants are not re-synced")
	*w.now = w.now.Add(time.Second) // past the debounce
	w.ent.errs[down] = domain.ErrEntitlementsUnavailable
	_, err = w.svc.ProcessSyncRequests(ctx)
	assert.ErrorIs(t, err, domain.ErrEntitlementsUnavailable)
	assert.False(t, requested(t, d, unknown), "unknown to Entitlements: cleared")
	assert.True(t, requested(t, d, down), "kept for retry")
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM limit_sync_state WHERE tenant_id = $1`, unknown))

	n, err = w.svc.ProcessSyncRequests(ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "in backoff")
	require.NoError(t, w.svc.RefreshGauges(ctx))
	assert.Equal(t, 1, w.obs.gauges.PendingSyncs)
}

// §8.4 step 1: an event that arrives while a sync of the tenant is running
// is not cleared by that sync (B-29).
func TestSync_RequestDuringSyncSurvives(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	w := newWorker(t, d, false)
	tenant := newTenant()
	life := lifecycleSvc(d, *w.now, true)
	_, err := life.EntitlementsChanged(ctx, tenant, 5)
	require.NoError(t, err)
	w.ent.sets[tenant] = limits(tenant, 5, 1000, nil)
	// Version 6's event lands after the first request, before the worker
	// clears it (the worker's clock is behind the event's).
	later := lifecycleSvc(d, w.now.Add(time.Minute), true)
	_, err = later.EntitlementsChanged(ctx, tenant, 6)
	require.NoError(t, err)
	require.NoError(t, w.svc.SyncTenant(ctx, tenant))
	assert.True(t, requested(t, d, tenant), "version 6's request outlives the sync that read version 5")
}

// §8.8: a conversion while last month's period is still open (the close has
// not run) moves it to closing instead of failing on UP-1.
func TestLifecycle_ConversionWithLastMonthOpen(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	now := time.Now().UTC()
	month := domain.MonthStart(now)
	prev := month.AddDate(0, -1, 0)
	require.NoError(t, exec(ctx, d.system, `INSERT INTO tenant_metering (tenant_id) VALUES ($1)`, tenant))
	require.NoError(t, exec(ctx, d.system, `INSERT INTO usage_periods (tenant_id, period_start, period_end, month, kind, status)
		VALUES ($1, $2, $3, $2::date, 'monthly', 'open')`, tenant, prev, month))
	at := domain.DBTime(now.Add(-time.Second))
	if at.Before(month) {
		t.Skip("at a month boundary")
	}
	_, err := lifecycleSvc(d, now, true).Lifecycle(ctx, domain.LifecycleEvent{Kind: domain.LifecycleConverted, TenantID: tenant, At: at})
	require.NoError(t, err)
	var st string
	require.NoError(t, queryRow(ctx, d.system, `SELECT status::text FROM usage_periods WHERE tenant_id = $1 AND period_start = $2`, []any{tenant, prev}, &st))
	assert.Equal(t, "closing", st)
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_periods WHERE tenant_id = $1 AND kind = 'conversion_split' AND status = 'open'`, tenant))
}

// §3: one active worker. A second campaigner leads only after the first
// stops.
func TestLeader_OneActive(t *testing.T) {
	d := newDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	leading := map[string]bool{}
	run := func(name string, l *postgres.Leader, ctx context.Context) {
		_ = l.Run(ctx, func(ctx context.Context) error {
			mu.Lock()
			leading[name] = true
			mu.Unlock()
			<-ctx.Done()
			mu.Lock()
			leading[name] = false
			mu.Unlock()
			return nil
		})
	}
	ctxA, stopA := context.WithCancel(ctx)
	go run("a", postgres.NewLeader(d.system, 300*time.Millisecond, nil), ctxA)
	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return leading["a"] }, 5*time.Second, 20*time.Millisecond)
	go run("b", postgres.NewLeader(d.system, 300*time.Millisecond, nil), ctx)
	time.Sleep(500 * time.Millisecond)
	mu.Lock()
	assert.False(t, leading["b"], "a holds the lease")
	mu.Unlock()
	stopA()
	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return leading["b"] && !leading["a"] }, 5*time.Second, 20*time.Millisecond)
}

// §7.4: the inbox runs an event once per consumer.
func TestInbox_OncePerConsumer(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	a, err := postgres.NewIdempotencyRepository(d.system, "tenant-usage-q")
	require.NoError(t, err)
	b, err := postgres.NewIdempotencyRepository(d.system, "membership-usage-q")
	require.NoError(t, err)
	assert.Equal(t, "tenant-usage-q", a.Consumer())
	id := uuid.NewString()
	runs := 0
	fn := func(ctx context.Context) error {
		_, ok := postgres.TxFrom(ctx)
		assert.True(t, ok, "fn runs in the claiming transaction")
		runs++
		return nil
	}
	dup, err := a.ProcessOnce(ctx, id, "TenantSuspended", fn)
	require.NoError(t, err)
	assert.False(t, dup)
	dup, err = a.ProcessOnce(ctx, id, "TenantSuspended", fn)
	require.NoError(t, err)
	assert.True(t, dup)
	dup, err = b.ProcessOnce(ctx, id, "TenantSuspended", fn)
	require.NoError(t, err)
	assert.False(t, dup, "another consumer dedupes independently")
	assert.Equal(t, 2, runs)
	_, err = a.ProcessOnce(ctx, uuid.NewString(), "X", func(context.Context) error { return errors.New("boom") })
	assert.Error(t, err)
	_, err = postgres.NewIdempotencyRepository(d.system, "")
	assert.Error(t, err)
}

// §7.4, §8.1: a receive's envelope ids are claimed in one statement; the
// unseen ones are handed to fn in the claiming transaction, a duplicate (also
// within one call) is left out, a failing fn leaves no claim, and an id that
// is not a UUID claims nothing.
func TestInbox_BatchOnce(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	repo, err := postgres.NewIdempotencyRepository(d.system, "gateway-usage-q")
	require.NoError(t, err)
	a, b, c := uuid.NewString(), uuid.NewString(), uuid.NewString()
	run := func(evs ...string) (fresh []int, err error) {
		in := make([]port.InboxEvent, len(evs))
		for i, id := range evs {
			in[i] = port.InboxEvent{ID: id, Type: "ModelCallCompleted"}
		}
		err = repo.ProcessBatchOnce(ctx, in, func(ctx context.Context, f []int) error {
			_, ok := postgres.TxFrom(ctx)
			assert.True(t, ok, "fn runs in the claiming transaction")
			fresh = f
			return nil
		})
		return fresh, err
	}

	fresh, err := run(a, b, a)
	require.NoError(t, err)
	assert.Equal(t, []int{0, 1}, fresh, "the repeat of a within one call is a duplicate")
	fresh, err = run(b, c)
	require.NoError(t, err)
	assert.Equal(t, []int{1}, fresh, "b was seen before")
	fresh, err = run(a, c)
	require.NoError(t, err)
	assert.Empty(t, fresh, "all duplicates: fn is not called")

	failing := uuid.NewString()
	err = repo.ProcessBatchOnce(ctx, []port.InboxEvent{{ID: failing, Type: "X"}}, func(context.Context, []int) error { return errors.New("boom") })
	assert.Error(t, err)
	fresh, err = run(failing)
	require.NoError(t, err)
	assert.Equal(t, []int{0}, fresh, "a failed batch left no claim")

	_, err = run(uuid.NewString(), "not-a-uuid")
	var invalid *port.InvalidEventIDsError
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, []int{1}, invalid.Indexes)
}
