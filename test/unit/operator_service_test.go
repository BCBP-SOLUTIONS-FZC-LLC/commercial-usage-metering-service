package unit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// fakeQueries is an in-memory port.QueryStore that fails at a named step.
type fakeQueries struct {
	failOn   string
	found    bool
	periods  []port.Period
	month    port.MonthView
	inserted bool
	applied  *int
	ins      []domain.Correction
	prev     *domain.Correction
	unknown  bool // no ENT-I1 read yet
}

func (f *fakeQueries) op(name string) error {
	if f.failOn == name {
		return errStore
	}
	return nil
}
func (f *fakeQueries) ViewInputs(_ context.Context, tenantID string, _ time.Time) (domain.UsageViewInputs, bool, error) {
	return domain.UsageViewInputs{TenantID: tenantID, Period: nov, LimitKnown: !f.unknown}, f.found, f.op("view")
}
func (f *fakeQueries) Correction(context.Context, string, string) (*domain.Correction, error) {
	return f.prev, f.op("correction")
}
func (f *fakeQueries) MonthView(context.Context, string, time.Time) (port.MonthView, error) {
	return f.month, f.op("month")
}
func (f *fakeQueries) SyncDrift(context.Context, int) ([]port.DriftRow, error) {
	return nil, f.op("drift")
}
func (f *fakeQueries) PeriodsOfMonth(context.Context, string, time.Time) ([]port.Period, error) {
	return f.periods, f.op("periods")
}
func (f *fakeQueries) InsertCorrection(_ context.Context, c domain.Correction) (bool, *int, error) {
	f.ins = append(f.ins, c)
	return f.inserted, f.applied, f.op("insert")
}

type auditRec struct {
	entries []domain.AuditEntry
	err     error
}

func (a *auditRec) Enqueue(_ context.Context, e domain.AuditEntry) error {
	a.entries = append(a.entries, e)
	return a.err
}

// UM-T1 / UM-O1 / UM-O7 paths: not metered, no period, store failures,
// freshness from the ingest lag.
func TestQueryService(t *testing.T) {
	q := &fakeQueries{found: true}
	progress := &fakeClose{lag: 20 * time.Second, fresh: true}
	s := service.NewQueryService(passTx{}, q, progress, 0, nil)
	v, err := s.View(context.Background(), tA)
	require.NoError(t, err)
	require.NotNil(t, v.Freshness.IngestLagSeconds)
	assert.Equal(t, int64(20), *v.Freshness.IngestLagSeconds)

	progress.fresh = false
	v, err = s.View(context.Background(), tA)
	require.NoError(t, err)
	assert.Nil(t, v.Freshness.IngestLagSeconds, "no fresh progress row")

	progress.failOn = "lag"
	_, err = s.View(context.Background(), tA)
	assert.ErrorIs(t, err, errStore)
	q.failOn = "view"
	_, err = s.View(context.Background(), tA)
	assert.ErrorIs(t, err, errStore)
	q.failOn, q.unknown, progress.failOn = "", true, ""
	_, err = s.View(context.Background(), tA)
	assert.ErrorIs(t, err, domain.ErrTenantNotMetered, "no ENT-I1 read: never shown unlimited")
	q.unknown, q.found = false, false
	_, err = s.View(context.Background(), tA)
	assert.ErrorIs(t, err, domain.ErrTenantNotMetered)

	_, err = s.MonthView(context.Background(), tA, nov.Start)
	assert.ErrorIs(t, err, domain.ErrPeriodNotFound, "no period in the month")
	q.month = port.MonthView{Periods: []port.MonthPeriod{{Period: nov}}}
	mv, err := s.MonthView(context.Background(), tA, nov.Start)
	require.NoError(t, err)
	assert.Len(t, mv.Periods, 1)
	q.failOn = "month"
	_, err = s.MonthView(context.Background(), tA, nov.Start)
	assert.ErrorIs(t, err, errStore)
	q.failOn = "drift"
	_, err = s.SyncDrift(context.Background(), 1)
	assert.ErrorIs(t, err, errStore)
}

type orig struct {
	q     *fakeQueries
	close *fakeClose
	sync  *fakeSync
	life  *fakeLifeStore
	audit *auditRec
	ent   *cEnt
}

func newOrig() *orig {
	snap := closingSnap()
	snap.Status = domain.PeriodOpen
	return &orig{
		q: &fakeQueries{inserted: true, periods: []port.Period{
			{Period: domain.Period{Start: nov.Start, End: nov.Start.Add(13 * 24 * time.Hour), Kind: domain.PeriodMonthly}},
			{Period: domain.Period{Start: nov.Start.Add(13 * 24 * time.Hour), End: nov.End, Kind: domain.PeriodConversionSplit}},
		}},
		close: &fakeClose{snap: snap}, sync: &fakeSync{tenant: port.TenantSync{TenantID: tA, Exists: true, EntitlementVersion: 44}},
		life: &fakeLifeStore{}, audit: &auditRec{}, ent: &cEnt{},
	}
}

func (o *orig) svc() *service.OperatorService {
	closer := service.NewCloseService(service.CloseDeps{Tx: passTx{}, Store: o.close, Settlements: o.close, Limits: o.sync,
		Entitlements: o.ent, Publisher: fPub{}, IDs: &seqIDs{}, Observer: nopCloseObs{}, Audit: o.audit},
		service.CloseConfig{DrawdownEnabled: true})
	return service.NewOperatorService(service.OperatorDeps{Tx: passTx{}, Queries: o.q, Close: o.close, Lifecycle: o.life,
		Sync: o.sync, Closer: closer, Audit: o.audit, IDs: &seqIDs{}})
}

// UM-O4 (§8.12): validation, period choice (B-46), the below-zero check per
// resource, a duplicate, and every failing step.
func TestOperatorService_Correct(t *testing.T) {
	in := service.CorrectionInput{Month: nov.Start, Resource: domain.ResourceLLMTokens, Delta: 10, Reason: " r ", OperatorID: tA}
	ctx := context.Background()

	o := newOrig()
	res, err := o.svc().Correct(ctx, tA, in)
	require.NoError(t, err)
	assert.NotEmpty(t, res.CorrectionID, "a random id when none is given")
	assert.Nil(t, res.AppliedRevision, "open period")
	require.Len(t, o.q.ins, 1)
	assert.Equal(t, "r", o.q.ins[0].Reason)
	assert.Equal(t, nov.Start, o.q.ins[0].PeriodStart, "the calendar-month part")
	require.Len(t, o.audit.entries, 1)
	assert.Equal(t, domain.AuditUsageCorrected, o.audit.entries[0].EntryType)
	assert.Equal(t, tA, o.audit.entries[0].ActorUser)

	// The conversion_split part, by period_start.
	o = newOrig()
	split := nov.Start.Add(13 * 24 * time.Hour)
	ref := "ref"
	in2 := in
	in2.PeriodStart, in2.ShortfallRef, in2.FindingID, in2.ID = &split, &ref, &ref, "given"
	res, err = o.svc().Correct(ctx, tA, in2)
	require.NoError(t, err)
	assert.Equal(t, "given", res.CorrectionID)
	assert.Equal(t, split, o.q.ins[0].PeriodStart)
	assert.Equal(t, "ref", o.audit.entries[0].Metadata["shortfall_ref"])
	assert.Equal(t, "ref", o.audit.entries[0].Metadata["reconciliation_finding_id"])

	// A duplicate: the first answer, before the below-zero check (its own
	// effect is already in the total), no audit.
	o = newOrig()
	rev := 3
	dup := in
	dup.ID, dup.Delta = "k", -5_400_000
	o.q.prev = &domain.Correction{ID: "k", PeriodStart: nov.Start, Resource: domain.ResourceLLMTokens, Delta: -5_400_000, AppliedRevision: &rev}
	o.close.snap.Inputs.Corrections = -5_400_000
	res, err = o.svc().Correct(ctx, tA, dup)
	require.NoError(t, err)
	assert.Equal(t, &rev, res.AppliedRevision)
	assert.Empty(t, o.audit.entries)
	assert.Empty(t, o.q.ins)
	// The same id for a different correction: a reused key.
	dup.Delta = -1
	_, err = o.svc().Correct(ctx, tA, dup)
	assert.ErrorIs(t, err, service.ErrIdempotencyKeyReused)
	// The insert's own conflict (a race the lock prevents) also answers.
	o = newOrig()
	o.q.inserted, o.q.applied = false, &rev
	res, err = o.svc().Correct(ctx, tA, in)
	require.NoError(t, err)
	assert.Equal(t, &rev, res.AppliedRevision)

	// A closed period is re-closed in the same transaction.
	o = newOrig()
	o.close.snap.Status = domain.PeriodClosed
	o.close.snap.LastTotal = i64(5_400_000)
	o.close.snap.Revision = 1
	res, err = o.svc().Correct(ctx, tA, in)
	require.NoError(t, err)
	require.NotNil(t, res.AppliedRevision)
	assert.Equal(t, 2, *res.AppliedRevision)

	for name, c := range map[string]struct {
		in   func(service.CorrectionInput) service.CorrectionInput
		want error
	}{
		"no reason":  {func(i service.CorrectionInput) service.CorrectionInput { i.Reason = " "; return i }, domain.ErrReasonRequired},
		"zero":       {func(i service.CorrectionInput) service.CorrectionInput { i.Delta = 0; return i }, domain.ErrInvalidCorrection},
		"resource":   {func(i service.CorrectionInput) service.CorrectionInput { i.Resource = "x"; return i }, domain.ErrInvalidCorrection},
		"no period":  {func(i service.CorrectionInput) service.CorrectionInput { i.Month = nov.End; return i }, domain.ErrPeriodNotFound},
		"below zero": {func(i service.CorrectionInput) service.CorrectionInput { i.Delta = -5_400_001; return i }, domain.ErrCorrectionBelowZero},
		"api below 0": {func(i service.CorrectionInput) service.CorrectionInput {
			i.Resource, i.Delta = domain.ResourceAPIRequests, -1
			return i
		}, domain.ErrCorrectionBelowZero},
	} {
		_, err := newOrig().svc().Correct(ctx, tA, c.in(in))
		assert.ErrorIs(t, err, c.want, name)
	}

	for _, step := range []string{"lock", "snapshot", "periods", "correction", "insert", "audit", "save_totals"} {
		o := newOrig()
		o.close.snap.Status, o.close.snap.LastTotal = domain.PeriodClosed, i64(5_400_000)
		in := in
		in.ID = "id"
		switch step {
		case "periods", "insert", "correction":
			o.q.failOn = step
		case "audit":
			o.audit.err = errStore
		default:
			o.close.failOn = step
		}
		_, err := o.svc().Correct(ctx, tA, in)
		assert.ErrorIs(t, err, errStore, step)
	}
}

// UM-O5 (B-47): reason required, unknown tenant, the version known now.
func TestOperatorService_LimitSync(t *testing.T) {
	ctx := context.Background()
	o := newOrig()
	v, err := o.svc().LimitSync(ctx, tA, "r")
	require.NoError(t, err)
	assert.Equal(t, int64(44), v)
	assert.Contains(t, o.life.calls, "request")

	_, err = o.svc().LimitSync(ctx, tA, "")
	assert.ErrorIs(t, err, domain.ErrReasonRequired)
	o.sync.tenant.Exists = false
	_, err = o.svc().LimitSync(ctx, tA, "r")
	assert.ErrorIs(t, err, domain.ErrTenantNotMetered)
	o = newOrig()
	o.sync.failOn = "lock"
	_, err = o.svc().LimitSync(ctx, tA, "r")
	assert.ErrorIs(t, err, errStore)
}

// The worker's full resync writes one AL-5 entry per run that requested a
// re-read, in the same transaction (§10.6, B-49).
func TestSyncService_ResyncAudit(t *testing.T) {
	r := newRig()
	a := &auditRec{}
	r.deps.Audit = a
	n, err := r.svc().Resync(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	require.Len(t, a.entries, 1)
	assert.Equal(t, domain.PlatformTenantID, a.entries[0].TenantID)
	assert.Equal(t, "resync.completed", a.entries[0].Action)
	assert.Equal(t, 3, a.entries[0].Metadata["tenants_requested"])

	a.err = errStore
	_, err = r.svc().Resync(context.Background())
	assert.ErrorIs(t, err, errStore)
	r.store.failOn = "resync"
	_, err = r.svc().Resync(context.Background())
	assert.ErrorIs(t, err, errStore)
}

// One commercial.cross_tenant_job.ran per close run (§10.6, B-48): the month
// closed as target, the run for the catch-up; a run that stops early still
// writes one; a failed enqueue fails the job.
func TestCloseAudit(t *testing.T) {
	ctx := context.Background()
	r := newCrig()
	a := &auditRec{}
	r.deps.Audit = a
	_, err := r.svc().Close(ctx, false)
	require.NoError(t, err)
	require.Len(t, a.entries, 1)
	e := a.entries[0]
	assert.Equal(t, "period-close.completed", e.Action)
	assert.Equal(t, "usage_period", e.TargetType)
	assert.Equal(t, "2026-11", e.TargetID)
	assert.Equal(t, "2026-11", e.Metadata["month"])
	assert.Equal(t, 1, e.Metadata["closed"])

	r = newCrig()
	a = &auditRec{}
	r.deps.Audit = a
	_, err = r.svc().Close(ctx, true)
	require.NoError(t, err)
	require.Len(t, a.entries, 1)
	assert.Equal(t, "job_run", a.entries[0].TargetType)
	assert.NotContains(t, a.entries[0].Metadata, "month", "the catch-up closes whatever is overdue")

	for _, step := range []string{"mark", "closing"} {
		r = newCrig()
		a = &auditRec{}
		r.deps.Audit = a
		r.store.failOn = step
		_, err = r.svc().Close(ctx, false)
		assert.ErrorIs(t, err, errStore, step)
		require.Len(t, a.entries, 1, step)
		assert.NotEmpty(t, a.entries[0].Metadata["aborted_at"], step)
	}

	r = newCrig()
	r.deps.Audit = &auditRec{err: errStore}
	_, err = r.svc().Close(ctx, false)
	assert.ErrorIs(t, err, errStore, "a lost entry is reported")

	r = newCrig()
	a = &auditRec{}
	r.deps.Audit = a
	r.store.failOn = "reclose"
	_, err = r.svc().Reclose(ctx)
	assert.ErrorIs(t, err, errStore)
	require.Len(t, a.entries, 1)
	assert.Equal(t, "late-usage-reclose.completed", a.entries[0].Action)
	r.store.failOn = ""
	r.deps.Audit = &auditRec{err: errStore}
	_, err = r.svc().Reclose(ctx)
	assert.ErrorIs(t, err, errStore)
}
