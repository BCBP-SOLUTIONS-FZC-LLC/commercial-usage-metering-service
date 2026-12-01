//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/auditoutbox"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

func auditEnqueuer(t *testing.T) *postgres.AuditEnqueuer {
	t.Helper()
	q, err := auditoutbox.NewEnqueuer(auditoutbox.EnqueueConfig{SourceService: "commercial-usage-metering", Strict: true})
	require.NoError(t, err)
	return postgres.NewAuditEnqueuer(q)
}

// operators builds the api's P6 services as cmd/server does: the views,
// corrections and limit sync on the app pool (tenant bound), UM-O7 on the
// sysPool.
type operators struct {
	views *service.QueryService
	drift *service.QueryService
	ops   *service.OperatorService
	ent   *fakeEnt
}

func newOperators(t *testing.T, d *db, now time.Time, lateWindow ...time.Duration) *operators {
	t.Helper()
	v, err := eventbus.NewValidator()
	require.NoError(t, err)
	clock := func() time.Time { return now }
	audit := auditEnqueuer(t)
	o := &operators{ent: &fakeEnt{sets: map[string]domain.EffectiveLimits{}, errs: map[string]error{}}}
	tx := postgres.NewTxRunner(d.app)
	cs := postgres.CloseStore{}
	if len(lateWindow) > 0 {
		cs.LateWindow = lateWindow[0]
	}
	o.views = service.NewQueryService(tx, postgres.QueryStore{}, postgres.IngestProgressStore{}, 80, clock)
	o.drift = service.NewQueryService(postgres.NewTxRunner(d.system), postgres.QueryStore{}, nil, 80, clock)
	closer := service.NewCloseService(service.CloseDeps{
		Tx: tx, Store: cs, Settlements: cs, Limits: postgres.SyncStore{},
		Entitlements: o.ent, Publisher: eventbus.NewPublisher(v, "api", nil), IDs: eventbus.IDs{},
		Observer: &closeObs{settlements: map[string]int{}}, Audit: audit,
	}, service.CloseConfig{DrawdownEnabled: true, Now: clock})
	o.ops = service.NewOperatorService(service.OperatorDeps{
		Tx: tx, Queries: postgres.QueryStore{}, Close: cs, Lifecycle: postgres.LifecycleStore{},
		Sync: postgres.SyncStore{}, Closer: closer, Audit: audit, IDs: eventbus.IDs{}, Now: clock,
	})
	return o
}

// UM-T1 / UM-I1 (§5.4): the §8.5 worked example mid-month, read on the app
// pool with the tenant bound; another tenant's binding sees nothing.
func TestUsageView_OpenPeriod(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 6_000_000, 1_000_000), 5_400_000)
	o := newOperators(t, d, novStart.AddDate(0, 0, 15))

	v, err := o.views.View(asTenant(ctx, tenant), tenant)
	require.NoError(t, err)
	tok := v.Resources.LLMTokens
	assert.Equal(t, novStart, v.Period.Start)
	assert.Equal(t, int64(5_400_000), tok.Used)
	require.NotNil(t, tok.Limit)
	assert.Equal(t, int64(6_000_000), *tok.Limit)
	assert.Equal(t, "warning", tok.Status)
	require.NotNil(t, tok.PlanQuota)
	assert.Equal(t, int64(5_000_000), tok.PlanQuota.Limit)
	assert.Equal(t, int64(400_000), tok.Addon.Used)
	assert.Equal(t, int64(44), tok.Activation.EntitlementVersion)
	assert.False(t, tok.Activation.Active, "nothing acknowledged yet")
	assert.Equal(t, int64(50), v.Resources.APIRequests.RateLimitRPS)

	other := newTenant()
	_, err = o.views.View(asTenant(ctx, other), tenant)
	assert.ErrorIs(t, err, domain.ErrTenantNotMetered, "RLS: another tenant's binding reads no row")

	// Metered but never read from ENT-I1: not shown as unlimited (B-53).
	at := novStart.AddDate(0, 0, 10)
	_, err = ingestService(t, d, at).IngestBatch(ctx, []domain.UsageRecord{usage(other, at, 5, domain.PayerTenant)})
	require.NoError(t, err)
	_, err = o.views.View(asTenant(ctx, other), other)
	assert.ErrorIs(t, err, domain.ErrTenantNotMetered)
}

// UM-O4 on a closed period (§8.12, §9.4): one transaction writes the
// correction, revision 2 with UsagePeriodClosed, the late_reclose
// settlement and the AL-5 entry; the same request again changes nothing.
func TestCorrection_ClosedPeriodRecloses(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 6_000_000, 1_000_000), 5_400_000)
	c := newCloser(t, d, true, decStart.Add(5*time.Minute))
	_, err := c.svc.Close(ctx, false)
	require.NoError(t, err)

	o := newOperators(t, d, decStart.AddDate(0, 0, 2))
	operator := uuid.NewString()
	in := service.CorrectionInput{ID: domain.CorrectionID(tenant, "key-1"), Month: novStart, Resource: domain.ResourceLLMTokens,
		Delta: 100_000, Reason: "Collector restart lost a batch", OperatorID: operator}
	tctx := asTenant(ctx, tenant)
	res, err := o.ops.Correct(tctx, tenant, in)
	require.NoError(t, err)
	require.NotNil(t, res.AppliedRevision)
	assert.Equal(t, 2, *res.AppliedRevision)
	rev, tot := latestTotals(t, d, tenant, novStart)
	assert.Equal(t, 2, rev)
	assert.Equal(t, int64(5_500_000), tot.tokens)
	assert.Equal(t, int64(500_000), tot.consumed)
	assert.Equal(t, 2, closedEvent(t, d, tenant, 2).Revision)
	assert.Equal(t, int64(100_000), o.ent.drawdowns[len(o.ent.drawdowns)-1].Tokens, "late_reclose settled after commit")
	assert.Equal(t, int64(2), queryInt(t, ctx, d.system,
		`SELECT applied_revision FROM usage_corrections WHERE correction_id = $1`, res.CorrectionID))

	var actor, target, meta string
	require.NoError(t, queryRow(ctx, d.system, `SELECT entry->'actor'->>'id', entry->'target'->>'id', entry->>'metadata'
		FROM pending_audit_entries WHERE tenant_id = $1 AND entry->>'entry_type' = 'commercial.usage.corrected'`, []any{tenant},
		&actor, &target, &meta))
	assert.Equal(t, operator, actor)
	assert.Equal(t, res.CorrectionID, target)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(meta), &m))
	assert.Equal(t, "2026-11", m["month"])
	assert.EqualValues(t, 100_000, m["delta"])

	again, err := o.ops.Correct(tctx, tenant, in)
	require.NoError(t, err)
	assert.Equal(t, res, again, "the same correction_id answers as the first")
	rev, _ = latestTotals(t, d, tenant, novStart)
	assert.Equal(t, 2, rev, "no third revision")
	reused := in
	reused.Delta = 5
	_, err = o.ops.Correct(tctx, tenant, reused)
	assert.ErrorIs(t, err, service.ErrIdempotencyKeyReused, "same key, different correction")
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_corrections WHERE tenant_id = $1`, tenant))

	// UM-O1 shows both revisions and the correction.
	mv, err := o.views.MonthView(tctx, tenant, novStart)
	require.NoError(t, err)
	require.Len(t, mv.Periods, 1)
	assert.Len(t, mv.Periods[0].Totals, 2)
	require.Len(t, mv.Corrections, 1)
	assert.Equal(t, operator, mv.Corrections[0].OperatorID)
	assert.NotEmpty(t, mv.Settlements)

	// The close job's own AL-5 entry is under platform_tenant.
	assert.Equal(t, int64(0), queryInt(t, ctx, d.system,
		`SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`, domain.PlatformTenantID),
		"newCloser has no audit enqueuer")
}

// UM-O4 errors and an open period (B-46): kept for the close, no revision.
func TestCorrection_ErrorsAndOpenPeriod(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 6_000_000, 1_000_000), 1_000)
	o := newOperators(t, d, novStart.AddDate(0, 0, 15))
	tctx := asTenant(ctx, tenant)
	base := service.CorrectionInput{Month: novStart, Resource: domain.ResourceLLMTokens, Reason: "r", OperatorID: uuid.NewString()}

	in := base
	in.Delta = -1_001
	_, err := o.ops.Correct(tctx, tenant, in)
	assert.ErrorIs(t, err, domain.ErrCorrectionBelowZero)

	in.Delta, in.Month = 5, novStart.AddDate(0, -1, 0)
	_, err = o.ops.Correct(tctx, tenant, in)
	assert.ErrorIs(t, err, domain.ErrPeriodNotFound)

	in = base
	in.Delta = -500
	res, err := o.ops.Correct(tctx, tenant, in)
	require.NoError(t, err)
	assert.Nil(t, res.AppliedRevision, "open period: applied at the close")
	assert.Equal(t, int64(0), queryInt(t, ctx, d.system, `SELECT count(*) FROM period_totals WHERE tenant_id = $1`, tenant))

	// The close applies it.
	c := newCloser(t, d, false, decStart.Add(5*time.Minute))
	_, err = c.svc.Close(ctx, false)
	require.NoError(t, err)
	_, tot := latestTotals(t, d, tenant, novStart)
	assert.Equal(t, int64(500), tot.tokens)
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system,
		`SELECT applied_revision FROM usage_corrections WHERE correction_id = $1`, res.CorrectionID))
}

// UM-O5 requests a re-read on the app pool; UM-O7 lists the lag on the
// sysPool across tenants.
func TestLimitSyncAndDrift(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 6_000_000, 0), 10)
	o := newOperators(t, d, novStart.AddDate(0, 0, 15))

	v, err := o.ops.LimitSync(asTenant(ctx, tenant), tenant, "runbook §20.2")
	require.NoError(t, err)
	assert.Equal(t, int64(44), v)
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system,
		`SELECT count(*) FROM tenant_metering WHERE tenant_id = $1 AND sync_requested_at IS NOT NULL`, tenant))

	_, err = o.ops.LimitSync(asTenant(ctx, tenant), tenant, " ")
	assert.ErrorIs(t, err, domain.ErrReasonRequired)
	unknown := newTenant()
	_, err = o.ops.LimitSync(asTenant(ctx, unknown), unknown, "r")
	assert.ErrorIs(t, err, domain.ErrTenantNotMetered)

	// The worker's rebuild writes the desired state (§8.4); seeded here.
	require.NoError(t, exec(ctx, d.system, `INSERT INTO limit_sync_state (tenant_id, target, desired_version, desired_value,
		desired_hash, desired_at) VALUES ($1, 'ingress_api', 44, '{}', '\x00', now())`, tenant))
	rows, err := o.drift.SyncDrift(ctx, 10)
	require.NoError(t, err)
	require.NotEmpty(t, rows, "desired version 44, nothing acknowledged")
	for _, r := range rows {
		assert.Equal(t, tenant, r.TenantID)
		assert.Nil(t, r.AckedVersion)
	}
}

// The close and re-close jobs write one commercial.cross_tenant_job.ran per
// run under platform_tenant (§10.6), as the Commercial system actor.
func TestJobAudit_PlatformTenant(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 6_000_000, 0), 10)
	v, err := eventbus.NewValidator()
	require.NoError(t, err)
	now := decStart.Add(5 * time.Minute)
	svc := service.NewCloseService(service.CloseDeps{
		Tx: postgres.NewTxRunner(d.system), Store: postgres.CloseStore{}, Settlements: postgres.CloseStore{},
		Limits: postgres.SyncStore{}, Entitlements: &fakeEnt{sets: map[string]domain.EffectiveLimits{}, errs: map[string]error{}},
		Watermark: &fakeWatermark{drained: true}, Publisher: eventbus.NewPublisher(v, "job", nil), IDs: eventbus.IDs{},
		Observer: &closeObs{settlements: map[string]int{}}, Audit: auditEnqueuer(t),
	}, service.CloseConfig{Now: func() time.Time { return now }})
	rep, err := svc.Close(ctx, false)
	require.NoError(t, err)
	var action, ttype, tid, actor string
	require.NoError(t, queryRow(ctx, d.system, `SELECT entry->>'action', entry->'target'->>'type', entry->'target'->>'id',
			entry->'actor'->>'id'
		FROM pending_audit_entries WHERE tenant_id = $1 AND entry->>'entry_type' = 'commercial.cross_tenant_job.ran'`,
		[]any{domain.PlatformTenantID}, &action, &ttype, &tid, &actor))
	assert.Equal(t, "period-close.completed", action)
	assert.Equal(t, "usage_period", ttype)
	assert.Equal(t, "2026-11", tid)
	assert.Equal(t, "00000000-0000-0000-0000-0000000000c1", actor)
	assert.Equal(t, 1, rep.Closed)

	_, err = svc.Reclose(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(2), queryInt(t, ctx, d.system,
		`SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`, domain.PlatformTenantID))
}

// The audit wiring of cmd/*: AUDIT_* with the LLD defaults, the app role's
// enqueue access, and a drainer on the sysPool (delivery off without
// AUDIT_LOG_BASE_URL). Bad entries are refused before the database.
func TestAuditSetup(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	setup, err := postgres.NewAuditFromEnv(ctx, d.app, nil)
	require.NoError(t, err)
	runner, err := setup.NewRunner(d.system, nil)
	require.NoError(t, err)
	require.NotNil(t, runner)

	_, err = postgres.NewAuditFromEnv(ctx, d.super, nil)
	require.NoError(t, err, "the superuser may enqueue too")

	tenant := newTenant()
	tx := postgres.NewTxRunner(d.system)
	for name, e := range map[string]domain.AuditEntry{
		"bad tenant": {TenantID: "x", EntryType: "e", Action: "a", SourceEventType: "S", KeyParts: []string{"1"}},
		"bad actor":  {TenantID: tenant, ActorUser: "x", EntryType: "e", Action: "a", SourceEventType: "S", KeyParts: []string{"1"}},
		"bad metadata": {TenantID: tenant, EntryType: "e", Action: "a", SourceEventType: "S", KeyParts: []string{"1"},
			Metadata: map[string]any{"f": func() {}}},
	} {
		err := tx.RunInTx(ctx, func(ctx context.Context) error { return setup.Enqueuer.Enqueue(ctx, e) })
		assert.Error(t, err, name)
	}
}

// A duplicate of a correction that took the total to zero answers as the
// first, not CORRECTION_BELOW_ZERO (its own effect is in the total).
func TestCorrection_DuplicateAtZero(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 6_000_000, 0), 1_000)
	o := newOperators(t, d, novStart.AddDate(0, 0, 15))
	in := service.CorrectionInput{ID: domain.CorrectionID(tenant, "k"), Month: novStart, Resource: domain.ResourceLLMTokens,
		Delta: -1_000, Reason: "r", OperatorID: uuid.NewString()}
	first, err := o.ops.Correct(asTenant(ctx, tenant), tenant, in)
	require.NoError(t, err)
	again, err := o.ops.Correct(asTenant(ctx, tenant), tenant, in)
	require.NoError(t, err)
	assert.Equal(t, first, again)
}

// UM-O4's re-close of a period does not fold in late records that arrived
// beyond LATE_RECORD_REVISION_WINDOW: they are left to reconciliation (§9.4).
func TestCorrection_LateBeyondWindowExcluded(t *testing.T) {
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

	// ingested_at is the database clock, past period_end + 1 s.
	o := newOperators(t, d, decStart.AddDate(0, 0, 20), time.Second)
	r, err := o.ops.Correct(asTenant(ctx, tenant), tenant, service.CorrectionInput{Month: novStart,
		Resource: domain.ResourceLLMTokens, Delta: 1_000, Reason: "r", OperatorID: uuid.NewString()})
	require.NoError(t, err)
	require.NotNil(t, r.AppliedRevision)
	_, tot := latestTotals(t, d, tenant, novStart)
	assert.Equal(t, int64(5_401_000), tot.tokens, "the late 100,000 stays out")
}

// B-62: once the month's raw rows are gone (partition dropped, §15.3), a
// correction re-closes with the late tokens the last revision included.
func TestCorrection_LateCarriedAfterRawRowsDropped(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	novUsage(t, d, tenant, proSet(tenant, 6_000_000, 1_000_000), 5_400_000)
	c := newCloser(t, d, true, decStart.Add(5*time.Minute))
	_, err := c.svc.Close(ctx, false)
	require.NoError(t, err)
	late := novStart.AddDate(0, 0, 29)
	_, err = ingestService(t, d, c.clock()).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, late, 100_000, domain.PayerTenant)})
	require.NoError(t, err)
	c.advance(3 * time.Hour)
	n, err := c.svc.Reclose(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	var lateTokens int64
	require.NoError(t, queryRow(ctx, d.system, `SELECT late_tokens FROM period_totals WHERE tenant_id = $1 AND revision = 2`,
		[]any{tenant}, &lateTokens))
	assert.Equal(t, int64(100_000), lateTokens)

	// The November partition cannot be dropped this close to now(); deleting
	// the rows has the same effect on the re-close.
	require.NoError(t, exec(ctx, d.super, `DELETE FROM usage_events WHERE tenant_id = $1`, tenant))
	o := newOperators(t, d, decStart.AddDate(0, 0, 20), 0)
	r, err := o.ops.Correct(asTenant(ctx, tenant), tenant, service.CorrectionInput{Month: novStart,
		Resource: domain.ResourceLLMTokens, Delta: 10, Reason: "r", OperatorID: uuid.NewString()})
	require.NoError(t, err)
	require.NotNil(t, r.AppliedRevision)
	rev, tot := latestTotals(t, d, tenant, novStart)
	assert.Equal(t, 3, rev)
	assert.Equal(t, int64(5_500_010), tot.tokens, "the late 100,000 is carried forward")
}
