//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// The month under test is November 2026; the close runs on 1 December.
var (
	novStart = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	decStart = novStart.AddDate(0, 1, 0)
)

type closeObs struct {
	mu          sync.Mutex
	closed      int
	settlements map[string]int
	beyond      int64
}

func (o *closeObs) PeriodClosed(time.Duration) { o.mu.Lock(); o.closed++; o.mu.Unlock() }
func (o *closeObs) Settlement(k domain.SettlementKind, outcome string, _ int64) {
	o.mu.Lock()
	o.settlements[string(k)+":"+outcome]++
	o.mu.Unlock()
}
func (o *closeObs) LateBeyondWindow(n int64) { o.mu.Lock(); o.beyond += n; o.mu.Unlock() }

type fakeWatermark struct{ drained bool }

func (f *fakeWatermark) Drained(context.Context) (bool, error) { return f.drained, nil }

type closer struct {
	svc   *service.CloseService
	ent   *fakeEnt
	obs   *closeObs
	wm    *fakeWatermark
	count *fakeCounts
	mu    sync.Mutex // the close runs tenants in parallel
	now   time.Time
}

func (c *closer) clock() time.Time        { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *closer) advance(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

func newCloser(t *testing.T, d *db, drawdown bool, at time.Time) *closer {
	t.Helper()
	v, err := eventbus.NewValidator()
	require.NoError(t, err)
	c := &closer{ent: &fakeEnt{sets: map[string]domain.EffectiveLimits{}, errs: map[string]error{}},
		obs: &closeObs{settlements: map[string]int{}}, wm: &fakeWatermark{drained: true},
		count: &fakeCounts{counts: map[string]int64{}}, now: at}
	c.svc = service.NewCloseService(service.CloseDeps{
		Tx: postgres.NewTxRunner(d.system), Store: postgres.CloseStore{}, Settlements: postgres.CloseStore{},
		Limits: postgres.SyncStore{}, Entitlements: c.ent, APICount: c.count, Watermark: c.wm,
		Publisher: eventbus.NewPublisher(v, "job", nil), IDs: eventbus.IDs{}, Observer: c.obs,
	}, service.CloseConfig{DrawdownEnabled: drawdown, Concurrency: 2,
		Now:   c.clock,
		Sleep: func(_ context.Context, d time.Duration) error { c.advance(d); return nil }})
	return c
}

// novUsage meters tokens for tenant in November, with the ENT-I1 read of
// limits stored first (version 44).
func novUsage(t *testing.T, d *db, tenant string, e domain.EffectiveLimits, tokens int64) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, exec(ctx, d.system, `INSERT INTO tenant_metering (tenant_id) VALUES ($1) ON CONFLICT DO NOTHING`, tenant))
	require.NoError(t, postgres.NewTxRunner(d.system).RunInTx(ctx, func(ctx context.Context) error {
		return postgres.SyncStore{}.SaveEffectiveLimits(ctx, e)
	}))
	at := novStart.AddDate(0, 0, 10)
	_, err := ingestService(t, d, at).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, at, tokens, domain.PayerTenant)})
	require.NoError(t, err)
}

func proSet(tenant string, v, bal int64) domain.EffectiveLimits {
	budget := int64(2_500_000)
	return domain.EffectiveLimits{TenantID: tenant, Version: 44, State: domain.EntitlementActive, PlanCode: "pro", ModelTier: "standard",
		TokenQuota: &v, AddonBalance: bal, APIBudget: &budget, APIRateRPS: 50}
}

type totalsRow struct {
	tokens, consumed, capacity, settledMid int64
	base                                   *int64
	limits                                 string
	complete                               bool
}

func latestTotals(t *testing.T, d *db, tenant string, start time.Time) (int, totalsRow) {
	t.Helper()
	var rev int
	var r totalsRow
	require.NoError(t, queryRow(context.Background(), d.system, `SELECT revision, tokens_total, addon_consumed, addon_capacity,
			addon_settled_mid, base_token_quota, limits::text, ingest_complete
		FROM period_totals WHERE tenant_id = $1 AND period_start = $2 ORDER BY revision DESC LIMIT 1`, []any{tenant, start},
		&rev, &r.tokens, &r.consumed, &r.capacity, &r.settledMid, &r.base, &r.limits, &r.complete))
	return rev, r
}

func closedEvent(t *testing.T, d *db, tenant string, revision int) domain.UsagePeriodClosedPayload {
	t.Helper()
	var payload string
	require.NoError(t, queryRow(context.Background(), d.system, `SELECT payload::text FROM outbox_events
		WHERE event_type = 'UsagePeriodClosed' AND tenant_id = $1 AND (payload -> 'data' ->> 'revision')::int = $2`,
		[]any{tenant, revision}, &payload))
	var env struct {
		Data domain.UsagePeriodClosedPayload `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(payload), &env))
	return env.Data
}

// §8.6 + §8.5 worked example: the close computes A = N = 400,000, writes
// revision 1, a pending settlement, UsagePeriodClosed and closed in one
// transaction; ENT-I3 then records it with the deterministic request_id. A
// second run changes nothing (USG-INV-8).
func TestClose_TotalsSettlementAndEvent(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 6_000_000, 1_000_000), 5_400_000)
	c := newCloser(t, d, true, decStart.Add(5*time.Minute))
	c.ent.sets[tenant] = proSet(tenant, 6_000_000, 1_000_000)
	c.count.counts[tenant] = 1_934_110

	rep, err := c.svc.Close(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Closed)
	assert.True(t, rep.IngestComplete)
	assert.Equal(t, 1, rep.Settlements)

	rev, tot := latestTotals(t, d, tenant, novStart)
	assert.Equal(t, 1, rev)
	assert.Equal(t, int64(5_400_000), tot.tokens)
	assert.Equal(t, int64(400_000), tot.consumed)
	assert.Equal(t, int64(1_000_000), tot.capacity)
	assert.Equal(t, int64(5_000_000), *tot.base)
	assert.True(t, tot.complete)
	assert.JSONEq(t, `{"llm_token_quota_monthly":6000000,"base_token_quota":5000000,"api_request_budget_monthly":2500000,
		"api_rate_limit_rps":50,"model_tier":"standard","entitlement_version":44}`, tot.limits)

	require.Len(t, c.ent.drawdowns, 1)
	dd := c.ent.drawdowns[0]
	assert.Equal(t, int64(400_000), dd.Tokens)
	assert.Equal(t, domain.SettlementRequestID(tenant, novStart, domain.SettlementPeriodClose, 1), dd.RequestID, "§8.6 step 4")
	var status string
	var covered int64
	require.NoError(t, queryRow(ctx, d.system, `SELECT status, tokens_covered FROM addon_settlements WHERE tenant_id = $1`,
		[]any{tenant}, &status, &covered))
	assert.Equal(t, "recorded", status)
	assert.Equal(t, int64(400_000), covered)

	ev := closedEvent(t, d, tenant, 1)
	assert.Equal(t, int64(1_934_110), ev.APIRequestsTotal, "the final API sample (§8.2 step 4)")
	assert.Equal(t, int64(400_000), ev.AddonConsumed)
	assert.Equal(t, novStart, ev.PeriodStart.UTC())
	assert.Equal(t, decStart, ev.PeriodEnd.UTC())

	var pstatus string
	require.NoError(t, queryRow(ctx, d.system, `SELECT status::text FROM usage_periods WHERE tenant_id = $1 AND period_start = $2`,
		[]any{tenant, novStart}, &pstatus))
	assert.Equal(t, "closed", pstatus)
	assert.True(t, requested(t, d, tenant), "the worker renders the new month (§8.6 step 5)")

	rep, err = c.svc.Close(ctx, false)
	require.NoError(t, err)
	assert.Zero(t, rep.Closed)
	assert.Len(t, c.ent.drawdowns, 1, "never reported twice")
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM period_totals WHERE tenant_id = $1`, tenant))
}

// §12: FEATURE_ADDON_DRAWDOWN off — addon_consumed 0, no settlement; an
// exceeded counter is armed for the window_reset restore (§8.6 step 6).
func TestClose_DrawdownOffArmsWindowReset(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 1_000, 0), 0)
	knownLimit(t, d, tenant, 1_000)
	at := novStart.AddDate(0, 0, 11)
	_, err := ingestService(t, d, at).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, at, 1_200, domain.PayerTenant)})
	require.NoError(t, err)
	_, _, _, state := counter(t, d, tenant, novStart)
	require.Equal(t, "exceeded", state)

	c := newCloser(t, d, false, decStart.Add(time.Hour))
	c.wm.drained = false // never drained: give up after PERIOD_CLOSE_MAX_WAIT
	rep, err := c.svc.Close(ctx, false)
	require.NoError(t, err)
	assert.False(t, rep.IngestComplete)
	_, tot := latestTotals(t, d, tenant, novStart)
	assert.Zero(t, tot.consumed)
	assert.False(t, tot.complete)
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM addon_settlements WHERE tenant_id = $1`, tenant))
	assert.Empty(t, c.ent.drawdowns)
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_counters
		WHERE tenant_id = $1 AND period_start = $2 AND restore_pending AND restore_cause = 'window_reset'`, tenant, novStart))
}

// §8.6 step 4, §18.1.2: a retryable ENT-I3 failure leaves the settlement
// pending (the period stays closed); the catch-up resends the same
// request_id; a non-retryable 4xx makes it failed.
func TestClose_SettlementRetryAndFailure(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	a, b := newTenant(), newTenant()
	for _, id := range []string{a, b} {
		novUsage(t, d, id, proSet(id, 6_000_000, 1_000_000), 5_400_000)
	}
	c := newCloser(t, d, true, decStart.Add(5*time.Minute))
	c.ent.ddErr = domain.ErrEntitlementsUnavailable
	_, err := c.svc.Close(ctx, false)
	assert.ErrorIs(t, err, domain.ErrEntitlementsUnavailable)
	assert.Equal(t, int64(2), queryInt(t, ctx, d.system, `SELECT count(*) FROM addon_settlements WHERE status = 'pending' AND attempts = 1`))
	gauges := func() port.SyncGauges {
		var g port.SyncGauges
		require.NoError(t, postgres.NewTxRunner(d.system).RunInTx(ctx, func(ctx context.Context) error {
			var err error
			g, err = postgres.SyncStore{}.Gauges(ctx, time.Now().Add(time.Hour), time.Hour)
			return err
		}))
		return g
	}
	g := gauges()
	assert.Zero(t, g.SettlementsFailed)
	assert.GreaterOrEqual(t, g.SettlementPendingMaxAge, 59*time.Minute, "the oldest pending settlement's age")
	assert.Equal(t, int64(2), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_periods WHERE status = 'closed'`))

	c.ent.ddErr = nil
	c.advance(2 * time.Hour)
	_, err = c.svc.Close(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, int64(2), queryInt(t, ctx, d.system, `SELECT count(*) FROM addon_settlements WHERE status = 'recorded'`))
	assert.Equal(t, c.ent.drawdowns[0].RequestID, c.ent.drawdowns[2].RequestID, "retried with the same request_id (USG-INV-8)")

	other := newTenant()
	novUsage(t, d, other, proSet(other, 6_000_000, 1_000_000), 5_400_000)
	c.ent.ddErr = domain.ErrEntitlementsRejected
	_, err = c.svc.Close(ctx, true)
	assert.ErrorIs(t, err, domain.ErrEntitlementsRejected)
	var status string
	require.NoError(t, queryRow(ctx, d.system, `SELECT status FROM addon_settlements WHERE tenant_id = $1`, []any{other}, &status))
	assert.Equal(t, "failed", status)
	assert.Equal(t, 1, c.obs.settlements["period_close:failed"])
	g = gauges()
	assert.Equal(t, 1, g.SettlementsFailed, "UsageMeteringAddonSettlementFailed")
	assert.Zero(t, g.SettlementPendingMaxAge, "nothing pending")
}

// §9.4: late records after the close make revision 2 with the late tokens,
// a late_reclose settlement for the rise of addon_consumed, and a second
// UsagePeriodClosed. Outside the window they are only counted.
func TestReclose_LateRecords(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 6_000_000, 1_000_000), 5_400_000)
	c := newCloser(t, d, true, decStart.Add(5*time.Minute))
	_, err := c.svc.Close(ctx, false)
	require.NoError(t, err)

	late := novStart.AddDate(0, 0, 29)
	res, err := ingestService(t, d, c.clock()).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, late, 100_000, domain.PayerTenant)})
	require.NoError(t, err)
	require.Equal(t, 1, res.Late)

	c.advance(3 * time.Hour)
	n, err := c.svc.Reclose(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	rev, tot := latestTotals(t, d, tenant, novStart)
	assert.Equal(t, 2, rev)
	assert.Equal(t, int64(5_500_000), tot.tokens)
	assert.Equal(t, int64(500_000), tot.consumed)
	assert.Equal(t, int64(100_000), c.ent.drawdowns[len(c.ent.drawdowns)-1].Tokens)
	assert.Equal(t, domain.SettlementRequestID(tenant, novStart, domain.SettlementLateReclose, 2), c.ent.drawdowns[len(c.ent.drawdowns)-1].RequestID)
	assert.Equal(t, 2, closedEvent(t, d, tenant, 2).Revision)

	n, err = c.svc.Reclose(ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "nothing new")

	// Outside LATE_RECORD_REVISION_WINDOW: counted, not re-closed.
	_, err = ingestService(t, d, c.clock()).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, late, 1, domain.PayerTenant)})
	require.NoError(t, err)
	c.mu.Lock()
	c.now = decStart.Add(20 * 24 * time.Hour)
	c.mu.Unlock()
	n, err = c.svc.Reclose(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Equal(t, int64(1), c.obs.beyond)
}

// §8.7 UM-I2 on the app pool with the tenant bound: settle N before a pack
// expires; a repeat settles nothing new; behind ingest, unknown tenant and
// the disabled flag answer as §5.4 says.
func TestSettle_UMI2(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	mid := novStart.AddDate(0, 0, 14)
	require.NoError(t, exec(ctx, d.system, `INSERT INTO tenant_metering (tenant_id) VALUES ($1)`, tenant))
	_, err := ingestService(t, d, mid).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, mid.Add(-time.Hour), 5_400_000, domain.PayerTenant)})
	require.NoError(t, err)

	ent := &fakeEnt{sets: map[string]domain.EffectiveLimits{tenant: proSet(tenant, 6_000_000, 1_000_000)}, errs: map[string]error{}}
	progress := postgres.IngestProgressStore{}
	record := func(lag time.Duration) {
		require.NoError(t, postgres.NewTxRunner(d.system).RunInTx(ctx, func(ctx context.Context) error {
			return progress.RecordProgress(ctx, "ingest-0", lag, mid)
		}))
	}
	svc := func(enabled bool) *service.SettlementService {
		return service.NewSettlementService(service.SettleDeps{
			Tx: postgres.NewTxRunner(d.app), Store: postgres.CloseStore{}, Settlements: postgres.CloseStore{},
			Sync: postgres.SyncStore{}, Progress: progress, Entitlements: ent, Observer: &closeObs{settlements: map[string]int{}},
		}, service.SettleConfig{DrawdownEnabled: enabled, Now: func() time.Time { return mid }})
	}
	tctx := asTenant(ctx, tenant)

	_, err = svc(false).Settle(tctx, tenant)
	assert.ErrorIs(t, err, domain.ErrSettlementDisabled)
	_, err = svc(true).Settle(tctx, tenant)
	assert.ErrorIs(t, err, domain.ErrIngestBehind, "no consumer heard from")
	record(10 * time.Minute)
	_, err = svc(true).Settle(tctx, tenant)
	assert.ErrorIs(t, err, domain.ErrIngestBehind, "lag above SETTLEMENT_MAX_INGEST_LAG")
	record(0)
	other := newTenant()
	_, err = svc(true).Settle(asTenant(ctx, other), other)
	assert.ErrorIs(t, err, domain.ErrTenantNotMetered)

	res, err := svc(true).Settle(tctx, tenant)
	require.NoError(t, err)
	assert.Equal(t, int64(400_000), res.TokensSettled)
	assert.Equal(t, int64(400_000), res.SettledThisPeriod)
	assert.Equal(t, domain.SettlementRequestID(tenant, novStart, domain.SettlementPackExpiry, 1), *res.RequestID)
	require.NotNil(t, res.DrawdownID)

	res, err = svc(true).Settle(tctx, tenant)
	require.NoError(t, err)
	assert.Zero(t, res.TokensSettled, "nothing new: no ENT-I3 call")
	assert.Equal(t, int64(400_000), res.SettledThisPeriod)
	assert.Len(t, ent.drawdowns, 1)

	// A failed ENT-I3 leaves the settlement pending; the next attempt sends it
	// first, with its own request_id.
	_, err = ingestService(t, d, mid).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, mid.Add(-time.Minute), 50_000, domain.PayerTenant)})
	require.NoError(t, err)
	ent.ddErr = errors.New("timeout")
	_, err = svc(true).Settle(tctx, tenant)
	assert.ErrorIs(t, err, domain.ErrEntitlementsUnavailable)
	ent.ddErr = nil
	res, err = svc(true).Settle(tctx, tenant)
	require.NoError(t, err)
	assert.Zero(t, res.TokensSettled, "the pending one was reported first; nothing more")
	assert.Equal(t, int64(450_000), res.SettledThisPeriod)
	assert.Equal(t, ent.drawdowns[1].RequestID, ent.drawdowns[2].RequestID)

	// Idempotency records.
	idem := service.NewIdempotency(postgres.NewTxRunner(d.app), postgres.IdempotencyStore{})
	require.NoError(t, idem.Save(tctx, "UM-I2:k", []byte{1}, 200, []byte(`{"ok":true}`)))
	st, body, found, err := idem.Replay(tctx, "UM-I2:k", []byte{1})
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, 200, st)
	assert.JSONEq(t, `{"ok":true}`, string(body))
	_, _, _, err = idem.Replay(tctx, "UM-I2:k", []byte{2})
	assert.ErrorIs(t, err, service.ErrIdempotencyKeyReused)
	_, _, found, err = idem.Replay(tctx, "UM-I2:other", []byte{1})
	require.NoError(t, err)
	assert.False(t, found)
}

// B-63: the trial part of a converted tenant closes as trial with its
// profile, although the ENT-I1 read after the conversion has cleared the
// tenant's flags; the paid part closes as paid.
func TestClose_TrialPartAfterConversion(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	profile := "reduced"
	trial := proSet(tenant, 6_000_000, 0)
	trial.TrialProfile = &profile
	novUsage(t, d, tenant, trial, 1_000)
	conv := novStart.AddDate(0, 0, 15)
	tx := postgres.NewTxRunner(d.system)
	require.NoError(t, tx.RunInTx(ctx, func(ctx context.Context) error {
		return postgres.LifecycleStore{}.SplitAtConversion(ctx, tenant, conv, conv, true)
	}))
	paid := proSet(tenant, 6_000_000, 0)
	paid.Version = 45
	require.NoError(t, tx.RunInTx(ctx, func(ctx context.Context) error {
		return postgres.SyncStore{}.SaveEffectiveLimits(ctx, paid)
	}))

	c := newCloser(t, d, false, decStart.Add(5*time.Minute))
	_, err := c.svc.Close(ctx, false)
	require.NoError(t, err)
	var isTrial bool
	var gotProfile *string
	require.NoError(t, queryRow(ctx, d.system, `SELECT is_trial, trial_profile FROM period_totals
		WHERE tenant_id = $1 AND period_start = $2 ORDER BY revision DESC LIMIT 1`, []any{tenant, novStart}, &isTrial, &gotProfile))
	assert.True(t, isTrial, "the trial part")
	require.NotNil(t, gotProfile)
	assert.Equal(t, profile, *gotProfile)
	var eventTrial bool
	require.NoError(t, queryRow(ctx, d.system, `SELECT (payload -> 'data' ->> 'is_trial')::boolean FROM outbox_events
		WHERE event_type = 'UsagePeriodClosed' AND tenant_id = $1 AND (payload -> 'data' ->> 'period_start')::timestamptz = $2`,
		[]any{tenant, novStart}, &eventTrial))
	assert.True(t, eventTrial, "UsagePeriodClosed of the trial part")
	require.NoError(t, queryRow(ctx, d.system, `SELECT is_trial, trial_profile FROM period_totals
		WHERE tenant_id = $1 AND period_start = $2 ORDER BY revision DESC LIMIT 1`, []any{tenant, conv}, &isTrial, &gotProfile))
	assert.False(t, isTrial, "the paid part")
	assert.Nil(t, gotProfile)
}
