package unit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// fakeSync is an in-memory port.SyncStore that can fail at any named step,
// for the worker's error paths (the SQL paths are covered in test/postgres).
type fakeSync struct {
	failOn      string
	requests    []string
	tenant      port.TenantSync
	counters    []port.CounterRow
	pending     []port.SyncRow
	ceilingRows []port.SyncRow
	cands       []port.RestoreCandidate
	restoreNew  bool
	removal     []port.SyncRow
	pages       [][]port.SampleTenant
	saved       []port.SyncRow
}

var errStore = errors.New("store failed")

func (f *fakeSync) op(name string) error {
	if f.failOn == name {
		return errStore
	}
	return nil
}

func (f *fakeSync) CoveredAddonTokens(context.Context, string, time.Time) (int64, error) {
	return 0, f.op("covered")
}
func (f *fakeSync) SaveCounterState(context.Context, port.CounterKey, domain.CounterState) error {
	return f.op("save_counter")
}
func (f *fakeSync) LogQuotaEvent(context.Context, port.CounterKey, domain.QuotaEvent, string) (bool, error) {
	return true, f.op("log_event")
}
func (f *fakeSync) SyncRequests(context.Context, time.Time, int) ([]string, error) {
	return f.requests, f.op("requests")
}
func (f *fakeSync) ClearSyncRequest(context.Context, string, time.Time) error { return f.op("clear") }
func (f *fakeSync) DeferSyncRequest(context.Context, string, time.Time) error { return f.op("defer") }
func (f *fakeSync) RequestResync(context.Context, time.Time, time.Time) (int, error) {
	return 3, f.op("resync")
}
func (f *fakeSync) LockTenantForSync(context.Context, string) (port.TenantSync, error) {
	return f.tenant, f.op("lock")
}
func (f *fakeSync) SaveEffectiveLimits(context.Context, domain.EffectiveLimits) error {
	return f.op("save_limits")
}
func (f *fakeSync) OpenPeriod(_ context.Context, _ string, now time.Time) (port.Period, error) {
	return port.Period{Period: domain.MonthlyPeriodFor(now), Status: domain.PeriodOpen}, f.op("period")
}
func (f *fakeSync) SaveDesired(context.Context, string, int64, domain.DesiredValue, bool, time.Time) error {
	return f.op("save_desired")
}
func (f *fakeSync) Counters(context.Context, string, time.Time) ([]port.CounterRow, error) {
	return f.counters, f.op("counters")
}
func (f *fakeSync) PendingRenders(context.Context, domain.RenderTarget, int) ([]port.SyncRow, error) {
	return f.pending, f.op("pending")
}
func (f *fakeSync) StartApply(context.Context, string, domain.RenderTarget, []port.SyncRow) error {
	return f.op("start_apply")
}
func (f *fakeSync) SetApplyRevision(context.Context, string, string) error { return f.op("revision") }
func (f *fakeSync) AckApply(context.Context, string, []port.SyncRow, time.Time) error {
	return f.op("ack")
}
func (f *fakeSync) FailApply(context.Context, string, []port.SyncRow, string) error {
	return f.op("fail_apply")
}
func (f *fakeSync) SupersedeOpenApplies(context.Context) (int, error) { return 0, f.op("supersede") }
func (f *fakeSync) CeilingRows(context.Context, []string, bool, int) ([]port.SyncRow, error) {
	return f.ceilingRows, f.op("ceiling_rows")
}
func (f *fakeSync) SaveCeilingCheck(_ context.Context, r port.SyncRow, _ domain.ObservedCeiling, _ bool, _ time.Time) error {
	f.saved = append(f.saved, r)
	return f.op("save_check")
}
func (f *fakeSync) RestoreCandidates(context.Context, time.Time, int) ([]port.RestoreCandidate, error) {
	return f.cands, f.op("candidates")
}
func (f *fakeSync) CompleteRestore(context.Context, port.RestoreCandidate, *int64, string) (bool, error) {
	return f.restoreNew, f.op("complete")
}
func (f *fakeSync) RemovalRows(context.Context, int) ([]port.SyncRow, error) {
	return f.removal, f.op("removal")
}
func (f *fakeSync) DeleteSyncRow(context.Context, string, domain.RenderTarget) error {
	return f.op("delete")
}
func (f *fakeSync) DropCheckRows(context.Context) (int, error) { return 0, f.op("drop") }
func (f *fakeSync) SampleTenants(context.Context, string, int) ([]port.SampleTenant, error) {
	if err := f.op("sample_tenants"); err != nil {
		return nil, err
	}
	if len(f.pages) == 0 {
		return nil, nil
	}
	p := f.pages[0]
	f.pages = f.pages[1:]
	return p, nil
}
func (f *fakeSync) SetAPISample(_ context.Context, k port.CounterKey, n int64, _ time.Time) (port.CounterRow, bool, error) {
	return port.CounterRow{Key: k, UsedTenant: n}, false, f.op("set_sample")
}
func (f *fakeSync) Gauges(context.Context, time.Time, time.Duration) (port.SyncGauges, error) {
	return port.SyncGauges{}, f.op("gauges")
}

type fEnt struct {
	e   domain.EffectiveLimits
	err error
}

func (f fEnt) EffectiveLimits(context.Context, string) (domain.EffectiveLimits, error) {
	return f.e, f.err
}
func (f fEnt) RecordDrawdown(context.Context, domain.Drawdown) (domain.DrawdownResult, error) {
	return domain.DrawdownResult{}, nil
}

type fRenderer struct {
	applyErr, statusErr, removeErr error
	active                         bool
	configured                     bool
}

func (f *fRenderer) Configured(domain.RenderTarget) bool { return f.configured }
func (f *fRenderer) Apply(context.Context, domain.RenderTarget, string, []domain.DesiredValueFor) (string, error) {
	return "1", f.applyErr
}
func (f *fRenderer) Remove(context.Context, domain.RenderTarget, string) (string, error) {
	return "2", f.removeErr
}
func (f *fRenderer) Status(context.Context, domain.RenderTarget, string) (bool, error) {
	return f.active, f.statusErr
}

type fCeil struct {
	obs map[string]domain.ObservedCeiling
}

func (f fCeil) Read(context.Context, []string) (map[string]domain.ObservedCeiling, error) {
	return f.obs, nil
}

type fCounts struct{ n map[string]int64 }

func (f fCounts) Read(context.Context, []string, time.Time) (map[string]int64, error) {
	return f.n, nil
}

type fPub struct{ err error }

func (f fPub) Enqueue(context.Context, string, domain.Event) error { return f.err }

type nopSyncObs struct{}

func (nopSyncObs) CeilingRead(string)                               {}
func (nopSyncObs) RenderApply(domain.RenderTarget, string)          {}
func (nopSyncObs) RenderLatency(domain.RenderTarget, time.Duration) {}
func (nopSyncObs) QuotaEvent(string, domain.Resource)               {}
func (nopSyncObs) APISample(bool)                                   {}
func (nopSyncObs) Gauges(port.SyncGauges)                           {}

type rig struct {
	store *fakeSync
	ren   *fRenderer
	deps  service.SyncDeps
	cfg   service.SyncConfig
	now   time.Time
}

func newRig() *rig {
	r := &rig{store: &fakeSync{tenant: port.TenantSync{TenantID: tA, Exists: true, State: domain.MeteringActive}},
		ren: &fRenderer{active: true, configured: true}, now: now}
	quota := int64(1000)
	r.deps = service.SyncDeps{Tx: passTx{}, Store: r.store,
		Entitlements: fEnt{e: domain.EffectiveLimits{TenantID: tA, Version: 2, State: domain.EntitlementActive, TokenQuota: &quota, APIRateRPS: 1}},
		Renderer:     r.ren, Ceilings: fCeil{obs: map[string]domain.ObservedCeiling{tA: {Value: 1000}}},
		APICount: fCounts{n: map[string]int64{tA: 5}}, Publisher: fPub{}, IDs: &seqIDs{}, Observer: nopSyncObs{}}
	r.cfg = service.SyncConfig{RenderEnabled: true, QuotaEvents: true, Now: func() time.Time { return r.now },
		Sleep: func(_ context.Context, d time.Duration) error { r.now = r.now.Add(d); return nil }}
	return r
}

func (r *rig) svc() *service.SyncService { return service.NewSyncService(r.deps, r.cfg) }

func row(target domain.RenderTarget) port.SyncRow {
	d := domain.DesiredValue{Target: target, RPS: 1, Limit: i64(1000)}
	return port.SyncRow{TenantID: tA, Target: target, Desired: d, DesiredHash: d.Hash(), DesiredAt: now}
}

// Every store failure in a sync surfaces, so the request stays for the
// next pass.
func TestSyncService_SyncStepFailures(t *testing.T) {
	for _, op := range []string{"lock", "save_limits", "period", "covered", "save_desired", "counters", "save_counter", "log_event", "clear", "ceiling_rows"} {
		r := newRig()
		r.store.counters = []port.CounterRow{
			{Key: port.CounterKey{TenantID: tA, Resource: domain.ResourceLLMTokens}, UsedTenant: 900},
			{Key: port.CounterKey{TenantID: tA, Resource: domain.ResourceAPIRequests}, UsedTenant: 1}}
		r.store.failOn = op
		assert.Error(t, r.svc().SyncTenant(context.Background(), tA), op)
	}
	r := newRig()
	r.deps.Publisher = fPub{err: errors.New("outbox")}
	r.store.counters = []port.CounterRow{{Key: port.CounterKey{TenantID: tA, Resource: domain.ResourceLLMTokens}, UsedTenant: 900}}
	assert.Error(t, r.newSvc().SyncTenant(context.Background(), tA), "enqueue failure")
}

func (r *rig) newSvc() *service.SyncService { return r.svc() }

func TestSyncService_SyncBranches(t *testing.T) {
	ctx := context.Background()
	r := newRig()
	r.store.tenant.Exists = false
	assert.NoError(t, r.svc().SyncTenant(ctx, tA), "purged meanwhile")

	r = newRig()
	quota := int64(1)
	r.deps.Entitlements = fEnt{e: domain.EffectiveLimits{TenantID: tA, Version: 2, State: domain.EntitlementOffboarded, TokenQuota: &quota}}
	assert.NoError(t, r.svc().SyncTenant(ctx, tA), "offboarded at Entitlements: no desired rebuild")

	r = newRig()
	r.deps.Entitlements = fEnt{err: domain.ErrEntitlementsUnavailable}
	r.store.failOn = "defer"
	assert.ErrorIs(t, r.svc().SyncTenant(ctx, tA), errStore, "the deferral failure is reported too")

	r = newRig()
	r.store.requests = []string{tA, tB}
	r.cfg.SyncPassBudget = time.Nanosecond
	r.cfg.Now = func() time.Time { r.now = r.now.Add(time.Millisecond); return r.now } // time passes
	n0, err0 := r.svc().ProcessSyncRequests(ctx)
	require.NoError(t, err0)
	assert.Zero(t, n0, "the pass budget is spent before the first tenant")

	r = newRig()
	r.deps.Entitlements = fEnt{err: domain.ErrTenantUnknown}
	r.store.failOn = "clear"
	assert.Error(t, r.svc().SyncTenant(ctx, tA))

	r = newRig()
	r.cfg.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	s := r.svc()
	require.NoError(t, s.SyncTenant(ctx, tA))
	assert.ErrorIs(t, s.SyncTenant(ctx, tA), context.Canceled, "the RESYNC_RPS wait was cancelled")

	r = newRig()
	r.store.failOn = "requests"
	_, err := r.svc().ProcessSyncRequests(ctx)
	assert.Error(t, err)
	r = newRig()
	r.store.requests = []string{tA, tB}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	n, err := r.svc().ProcessSyncRequests(cctx)
	assert.Zero(t, n, "cancelled: stops")
	assert.NoError(t, err)

	r = newRig()
	r.store.failOn = "resync"
	_, err = r.svc().Resync(ctx)
	assert.Error(t, err)
	r.store.failOn = "gauges"
	assert.Error(t, r.svc().RefreshGauges(ctx))
	r.store.failOn = "supersede"
	assert.Error(t, r.svc().LeaderStarted(ctx))
}

func TestSyncService_Render(t *testing.T) {
	ctx := context.Background()
	r := newRig()
	r.cfg.RenderEnabled = false
	assert.NoError(t, r.svc().Render(ctx, domain.TargetIngressAPI), "flag off")
	r = newRig()
	assert.NoError(t, r.svc().Render(ctx, domain.TargetGatewayTokens), "never rendered")
	r.deps.Renderer = nil
	assert.NoError(t, r.svc().Render(ctx, domain.TargetIngressAPI), "no renderer")

	for _, op := range []string{"pending", "start_apply", "revision", "ack"} {
		r := newRig()
		r.store.pending = []port.SyncRow{row(domain.TargetIngressAPI)}
		r.store.failOn = op
		assert.Error(t, r.svc().Render(ctx, domain.TargetIngressAPI), op)
	}
	r = newRig()
	r.store.pending = []port.SyncRow{row(domain.TargetIngressAPI)}
	r.ren.statusErr = errors.New("status")
	r.store.failOn = "fail_apply"
	assert.ErrorIs(t, r.svc().Render(ctx, domain.TargetIngressAPI), errStore, "the failure record fails too")

	r = newRig()
	r.store.pending = []port.SyncRow{row(domain.TargetIngressAPI)}
	r.ren.active = false
	r.cfg.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	assert.ErrorIs(t, r.svc().Render(ctx, domain.TargetIngressAPI), context.Canceled)
}

func TestSyncService_CeilingsRestoresRemoval(t *testing.T) {
	ctx := context.Background()
	r := newRig()
	r.deps.Ceilings = nil
	assert.NoError(t, r.svc().CheckCeilings(ctx, nil, true))
	r = newRig()
	r.store.failOn = "ceiling_rows"
	assert.Error(t, r.svc().CheckCeilings(ctx, nil, true))
	r = newRig()
	other := row(domain.TargetGatewayTokens)
	other.TenantID = tB
	r.store.ceilingRows = []port.SyncRow{row(domain.TargetGatewayTokens), other}
	require.NoError(t, r.svc().CheckCeilings(ctx, nil, true))
	assert.Len(t, r.store.saved, 1, "a tenant not read is not compared")
	r.store.failOn = "save_check"
	assert.Error(t, r.svc().CheckCeilings(ctx, nil, true))

	// Restores.
	acked := row(domain.TargetIngressAPI)
	acked.AckedHash = acked.DesiredHash
	acked.Desired.Budget = i64(10)
	cand := port.RestoreCandidate{Key: port.CounterKey{TenantID: tA, Resource: domain.ResourceAPIRequests}, Cause: domain.RestoreLimitRaised,
		Target: acked, CurrentUsed: 3}
	r = newRig()
	r.store.failOn = "candidates"
	_, err := r.svc().EmitRestores(ctx)
	assert.Error(t, err)
	r = newRig()
	r.store.cands = []port.RestoreCandidate{cand}
	r.store.restoreNew = true
	n, err := r.svc().EmitRestores(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	r.store.restoreNew = false
	n, err = r.svc().EmitRestores(ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "already logged: nothing enqueued")
	r.store.restoreNew = true
	r.deps.Publisher = fPub{err: errors.New("outbox")}
	_, err = r.svc().EmitRestores(ctx)
	assert.Error(t, err)
	r.store.failOn = "complete"
	_, err = r.svc().EmitRestores(ctx)
	assert.Error(t, err)

	// Held: budget at used, unacknowledged, frozen, token without a read-back.
	r = newRig()
	held := []port.RestoreCandidate{cand, cand, cand, cand}
	held[0].CurrentUsed = 10
	held[1].Target.AckedHash = nil
	held[2].TenantFrozen = true
	tok := row(domain.TargetGatewayTokens)
	tok.AckedHash = tok.DesiredHash
	held[3] = port.RestoreCandidate{Key: port.CounterKey{TenantID: tA, Resource: domain.ResourceLLMTokens}, Target: tok, CurrentUsed: 1}
	r.store.cands = held
	r.store.restoreNew = true
	n, err = r.svc().EmitRestores(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	// §8.4.1 step 6: a lower ceiling holds even above used; a window reset
	// at conversion needs evidence from after the conversion.
	conv := now.Add(-time.Hour)
	lower := held[3]
	lower.Target.Observed = &domain.ObservedCeiling{Value: 500}
	stale := held[3]
	stale.Cause, stale.ResetAt = domain.RestoreWindowReset, &conv
	stale.Target.Observed = &domain.ObservedCeiling{Value: 1000}
	before := conv.Add(-time.Minute)
	stale.Target.ObservedAt = &before
	apiStale := cand
	apiStale.Cause, apiStale.ResetAt = domain.RestoreWindowReset, &conv
	apiStale.Target.AckedAt = &now
	r.store.cands = []port.RestoreCandidate{lower, stale, apiStale}
	n, err = r.svc().EmitRestores(ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "lower ceiling, stale read-back, API counter not sampled since: all held")
	// A month rollover: an unchanged budget is not re-applied, so no ack after
	// the reset is needed; a sample after it is.
	month := apiStale
	month.Target.AckedAt = &conv // acknowledged before the reset
	month.CurrentSampledAt = &now
	r.store.cands = []port.RestoreCandidate{month}
	n, err = r.svc().EmitRestores(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "month rollover: the sample is the evidence")
	conversion := month
	conversion.Conversion = true
	r.store.cands = []port.RestoreCandidate{conversion}
	n, err = r.svc().EmitRestores(ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "a conversion also needs the ingress acknowledged after it")

	fresh := stale
	fresh.Target.ObservedAt = &now
	apiFresh := apiStale
	apiFresh.CurrentSampledAt = &now
	r.store.cands = []port.RestoreCandidate{fresh, apiFresh}
	n, err = r.svc().EmitRestores(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	unl := cand
	unl.Target.Desired.Budget = nil
	r.store.cands = []port.RestoreCandidate{unl}
	n, err = r.svc().EmitRestores(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "an unlimited budget admits")

	// Removal.
	for _, op := range []string{"drop", "removal", "delete"} {
		r := newRig()
		r.store.removal = []port.SyncRow{row(domain.TargetIngressAPI)}
		r.store.failOn = op
		assert.Error(t, r.svc().RemoveStopped(ctx), op)
	}
	r = newRig()
	r.store.removal = []port.SyncRow{row(domain.TargetIngressAPI)}
	r.ren.removeErr = errors.New("503")
	s := r.svc()
	assert.Error(t, s.RemoveStopped(ctx))
	assert.NoError(t, s.RemoveStopped(ctx), "in backoff")
	r.cfg.RenderEnabled = false
	assert.NoError(t, r.svc().RemoveStopped(ctx), "flag off: only the read-back rows go")
}

func TestSyncService_SampleAPI(t *testing.T) {
	ctx := context.Background()
	page := []port.SampleTenant{{TenantID: tA, Budget: 10}, {TenantID: tB, Budget: 10}}
	r := newRig()
	r.deps.APICount = nil
	assert.NoError(t, r.svc().SampleAPI(ctx))
	for _, op := range []string{"sample_tenants", "period", "set_sample", "save_counter"} {
		r := newRig()
		r.store.pages = [][]port.SampleTenant{page}
		r.store.failOn = op
		assert.Error(t, r.svc().SampleAPI(ctx), op)
	}
	r = newRig()
	r.cfg.BatchMax = 2
	r.store.pages = [][]port.SampleTenant{page, {{TenantID: tA, Budget: 10}}}
	assert.NoError(t, r.svc().SampleAPI(ctx), "two pages; tB has no counter yet")
}

// Defaults (LLD §12) and the real sleep.
func TestSyncService_Defaults(t *testing.T) {
	r := newRig()
	r.cfg = service.SyncConfig{}
	s := r.svc()
	require.NoError(t, s.LeaderStarted(context.Background()))
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.store.pending = []port.SyncRow{row(domain.TargetIngressAPI)}
	r.ren.active = false
	r.cfg = service.SyncConfig{RenderEnabled: true, AckTimeout: time.Millisecond, AckPoll: time.Microsecond}
	assert.Error(t, r.svc().Render(context.Background(), domain.TargetIngressAPI), "ack timeout with the real clock")
	r.cfg = service.SyncConfig{RenderEnabled: true, AckTimeout: time.Hour}
	assert.ErrorIs(t, r.svc().Render(cctx, domain.TargetIngressAPI), context.Canceled, "the real sleep honours the context")
}
