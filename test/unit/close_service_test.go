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

// fakeClose is an in-memory CloseStore + SettlementStore + IngestProgress
// that can fail at any named step (the SQL is covered in test/postgres).
type fakeClose struct {
	failOn   string
	keys     []port.PeriodKey
	snap     port.CloseSnapshot
	pending  []port.Settlement
	lag      time.Duration
	fresh    bool
	saved    int
	unclosed bool
}

func (f *fakeClose) op(name string) error {
	if f.failOn == name {
		return errStore
	}
	return nil
}
func (f *fakeClose) MarkClosing(context.Context, time.Time, string) (int, error) {
	return 0, f.op("mark")
}
func (f *fakeClose) ClosingPeriods(_ context.Context, _ time.Time, after port.PeriodKey, _ int) ([]port.PeriodKey, error) {
	if after.TenantID != "" {
		return nil, f.op("closing")
	}
	return f.keys, f.op("closing")
}
func (f *fakeClose) LockTenant(context.Context, string) error { return f.op("lock") }
func (f *fakeClose) Snapshot(context.Context, port.PeriodKey) (port.CloseSnapshot, error) {
	return f.snap, f.op("snapshot")
}
func (f *fakeClose) SaveTotals(context.Context, domain.PeriodTotals) error {
	f.saved++
	return f.op("save_totals")
}
func (f *fakeClose) InsertSettlement(context.Context, port.Settlement) error { return f.op("insert") }
func (f *fakeClose) ArmWindowReset(context.Context, port.PeriodKey) error    { return f.op("arm") }
func (f *fakeClose) SetFinalSample(context.Context, port.PeriodKey, int64, time.Time) error {
	return f.op("final_sample")
}
func (f *fakeClose) ActiveTenants(context.Context, string, int) ([]string, error) { return nil, nil }
func (f *fakeClose) RequestSyncAll(context.Context, time.Time) (int, error) {
	return 1, f.op("sync_all")
}
func (f *fakeClose) RecloseCandidates(context.Context, time.Time, int) ([]port.PeriodKey, error) {
	return f.keys, f.op("reclose")
}
func (f *fakeClose) LateBeyondWindow(context.Context, time.Time, time.Duration) (int64, error) {
	return 2, nil
}
func (f *fakeClose) HasUnclosedEnded(context.Context, string, time.Time) (bool, error) {
	return f.unclosed, f.op("unclosed")
}
func (f *fakeClose) PendingSettlements(context.Context, string, int) ([]port.Settlement, error) {
	return f.pending, f.op("pending")
}
func (f *fakeClose) RecordSettlement(context.Context, port.Settlement, domain.DrawdownResult) error {
	return f.op("record")
}
func (f *fakeClose) FailSettlement(context.Context, port.Settlement, string, bool) error {
	return f.op("fail")
}
func (f *fakeClose) RecordProgress(context.Context, string, time.Duration, time.Time) error {
	return nil
}
func (f *fakeClose) IngestLag(context.Context, time.Time) (time.Duration, bool, error) {
	return f.lag, f.fresh, f.op("lag")
}

type cEnt struct {
	limitsErr error
	ddErr     error
	reads     int
}

func (e *cEnt) EffectiveLimits(context.Context, string) (domain.EffectiveLimits, error) {
	e.reads++
	return proLimits(6_000_000, 1_000_000), e.limitsErr
}
func (e *cEnt) RecordDrawdown(_ context.Context, d domain.Drawdown) (domain.DrawdownResult, error) {
	if e.ddErr != nil {
		return domain.DrawdownResult{}, e.ddErr
	}
	return domain.DrawdownResult{DrawdownID: "d", TokensCovered: d.Tokens}, nil
}

type nopCloseObs struct{}

func (nopCloseObs) PeriodClosed(time.Duration)                      {}
func (nopCloseObs) Settlement(domain.SettlementKind, string, int64) {}
func (nopCloseObs) LateBeyondWindow(int64)                          {}

type wm struct {
	drained bool
	err     error
}

func (w wm) Drained(context.Context) (bool, error) { return w.drained, w.err }

type crig struct {
	store *fakeClose
	ent   *cEnt
	deps  service.CloseDeps
	cfg   service.CloseConfig
	now   time.Time
}

func closingSnap() port.CloseSnapshot {
	return port.CloseSnapshot{Found: true, Period: nov, Status: domain.PeriodClosing, NextSeq: 1,
		Inputs: domain.CloseInputs{TenantID: tA, Period: nov, UsedTenant: 5_400_000, Limits: proLimits(6_000_000, 1_000_000), LimitKnown: true}}
}

func newCrig() *crig {
	r := &crig{store: &fakeClose{keys: []port.PeriodKey{{TenantID: tA, PeriodStart: nov.Start}}, snap: closingSnap(), fresh: true},
		ent: &cEnt{}, now: nov.End.Add(time.Hour)}
	r.deps = service.CloseDeps{Tx: passTx{}, Store: r.store, Settlements: r.store, Limits: &fakeSync{}, Entitlements: r.ent,
		APICount: fCounts{n: map[string]int64{tA: 5}}, Watermark: wm{drained: true}, Publisher: fPub{}, IDs: &seqIDs{}, Observer: nopCloseObs{}}
	r.cfg = service.CloseConfig{DrawdownEnabled: true, Now: func() time.Time { return r.now },
		Sleep: func(_ context.Context, d time.Duration) error { r.now = r.now.Add(d); return nil }}
	return r
}

func (r *crig) svc() *service.CloseService { return service.NewCloseService(r.deps, r.cfg) }

func TestCloseService_Steps(t *testing.T) {
	ctx := context.Background()
	rep, err := newCrig().svc().Close(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Closed)
	assert.True(t, rep.IngestComplete)

	for _, op := range []string{"mark", "closing", "lock", "snapshot", "save_totals", "insert", "arm", "sync_all", "pending"} {
		r := newCrig()
		r.store.failOn = op
		_, err := r.svc().Close(ctx, false)
		assert.Error(t, err, op)
	}
	r := newCrig()
	r.deps.Publisher = fPub{err: errors.New("outbox")}
	_, err = r.svc().Close(ctx, false)
	assert.Error(t, err, "enqueue")

	r = newCrig()
	r.store.snap.Inputs.Limits = proLimits(10, 20) // invalid: ComputeClose fails
	_, err = r.svc().Close(ctx, false)
	assert.Error(t, err)

	// Already closed, or gone: skipped.
	r = newCrig()
	r.store.snap.Status = domain.PeriodClosed
	rep, err = r.svc().Close(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Skipped)
	r.store.snap.Found = false
	rep, err = r.svc().Close(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Skipped)

	// Cancelled before the loop: nothing closed.
	r = newCrig()
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	rep, _ = r.svc().Close(cctx, false)
	assert.Zero(t, rep.Closed)
}

func TestCloseService_WatermarkSampleRefresh(t *testing.T) {
	ctx := context.Background()
	// No reader, no watermark: no sample, ingest_complete false.
	r := newCrig()
	r.deps.APICount, r.deps.Watermark = nil, nil
	rep, err := r.svc().Close(ctx, false)
	require.NoError(t, err)
	assert.False(t, rep.IngestComplete)

	// A failing reader and a failing sample write are tolerated (known loss).
	r = newCrig()
	r.deps.APICount = fCounts{n: map[string]int64{}}
	_, err = r.svc().Close(ctx, false)
	require.NoError(t, err)
	r = newCrig()
	r.store.failOn = "final_sample"
	_, err = r.svc().Close(ctx, false)
	require.NoError(t, err)

	// Watermark: before the grace the job waits; never drained gives up;
	// a watermark error counts as not drained; a cancelled sleep gives up.
	r = newCrig()
	r.now = nov.End // the boundary itself: wait out the grace
	r.deps.Watermark = wm{drained: true}
	rep, err = r.svc().Close(ctx, false)
	require.NoError(t, err)
	assert.True(t, rep.IngestComplete)
	r = newCrig()
	r.deps.Watermark = wm{err: errors.New("sqs")}
	rep, _ = r.svc().Close(ctx, false)
	assert.False(t, rep.IngestComplete)
	r = newCrig()
	r.deps.Watermark = wm{}
	r.cfg.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	rep, _ = r.svc().Close(ctx, false)
	assert.False(t, rep.IngestComplete)

	// ENT-I1 refresh: fresh read skipped; unknown and rejected stop at once;
	// unavailable retries until CLOSE_ENT_WAIT, then closes with the old read.
	fresh := nov.End.Add(59 * time.Minute)
	r = newCrig()
	r.store.snap.ReadAt = &fresh
	_, err = r.svc().Close(ctx, false)
	require.NoError(t, err)
	assert.Zero(t, r.ent.reads)
	for _, e := range []error{domain.ErrTenantUnknown, domain.ErrEntitlementsRejected} {
		r = newCrig()
		r.ent.limitsErr = e
		_, err = r.svc().Close(ctx, false)
		require.NoError(t, err)
		assert.Equal(t, 1, r.ent.reads)
	}
	r = newCrig()
	r.ent.limitsErr = domain.ErrEntitlementsUnavailable
	_, err = r.svc().Close(ctx, false)
	require.NoError(t, err)
	assert.Greater(t, r.ent.reads, 2, "retried within CLOSE_ENT_WAIT")
	r = newCrig()
	r.ent.limitsErr = domain.ErrEntitlementsUnavailable
	r.cfg.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	_, err = r.svc().Close(ctx, false)
	require.NoError(t, err)
}

func TestCloseService_SettleAndReclose(t *testing.T) {
	ctx := context.Background()
	p := port.Settlement{TenantID: tA, PeriodStart: nov.Start, Seq: 1, Kind: domain.SettlementPeriodClose, RequestID: "r", Tokens: 5}

	r := newCrig()
	r.cfg.DrawdownEnabled = false
	n, err := r.svc().SettlePending(ctx, "")
	require.NoError(t, err)
	assert.Zero(t, n, "flag off: no ENT-I3")

	for _, c := range []struct {
		ddErr  error
		failOn string
	}{{nil, "record"}, {domain.ErrEntitlementsRejected, "fail"}, {domain.ErrEntitlementsUnavailable, "fail"}} {
		r := newCrig()
		r.store.pending = []port.Settlement{p}
		r.ent.ddErr, r.store.failOn = c.ddErr, c.failOn
		_, err := r.svc().SettlePending(ctx, "")
		assert.Error(t, err)
	}

	// Re-close.
	last := int64(5_400_000)
	base := int64(5_000_000)
	closedSnap := closingSnap()
	closedSnap.Status, closedSnap.Revision, closedSnap.LastTotal = domain.PeriodClosed, 1, &last
	closedSnap.Inputs.BaseAtClose, closedSnap.Inputs.CapacityAtClose, closedSnap.Inputs.LateTokens = &base, 1_000_000, 100_000
	r = newCrig()
	r.store.snap = closedSnap
	n, err = r.svc().Reclose(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	for _, op := range []string{"reclose", "lock", "snapshot", "save_totals", "pending"} {
		r := newCrig()
		r.store.snap = closedSnap
		r.store.failOn = op
		_, err := r.svc().Reclose(ctx)
		assert.Error(t, err, op)
	}
	r = newCrig() // not closed: skipped
	n, err = r.svc().Reclose(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
}

// UM-I2 error paths (§8.7); the happy path runs on Postgres.
func TestSettlementService_Paths(t *testing.T) {
	ctx := context.Background()
	mk := func(st *fakeClose, sync *fakeSync, ent *cEnt) *service.SettlementService {
		return service.NewSettlementService(service.SettleDeps{Tx: passTx{}, Store: st, Settlements: st, Sync: sync,
			Progress: st, Entitlements: ent, Observer: nopCloseObs{}}, service.SettleConfig{DrawdownEnabled: true,
			Now: func() time.Time { return now }})
	}
	base := func() (*fakeClose, *fakeSync, *cEnt) {
		st := &fakeClose{snap: closingSnap(), fresh: true}
		st.snap.Status = domain.PeriodOpen
		read := now
		st.snap.ReadAt = &read
		return st, &fakeSync{tenant: port.TenantSync{TenantID: tA, Exists: true}}, &cEnt{}
	}

	st, sy, ent := base()
	res, err := mk(st, sy, ent).Settle(ctx, tA)
	require.NoError(t, err)
	assert.Equal(t, int64(400_000), res.TokensSettled)
	assert.Zero(t, ent.reads, "a fresh read is not refreshed")

	for _, op := range []string{"lag", "pending", "snapshot", "lock", "insert", "record"} {
		st, sy, ent := base()
		st.failOn = op
		if op == "pending" {
			st.pending = []port.Settlement{{TenantID: tA, RequestID: "r", Tokens: 1}}
		}
		_, err := mk(st, sy, ent).Settle(ctx, tA)
		assert.Error(t, err, op)
	}
	for _, op := range []string{"lock", "period"} {
		st, sy, ent := base()
		sy.failOn = op
		_, err := mk(st, sy, ent).Settle(ctx, tA)
		assert.Error(t, err, op)
	}

	// Stale read: refreshed; unknown → not metered; unavailable → 503;
	// a failing save is an error.
	st, sy, ent = base()
	st.snap.ReadAt = nil
	_, err = mk(st, sy, ent).Settle(ctx, tA)
	require.NoError(t, err)
	assert.Equal(t, 1, ent.reads)
	st, sy, ent = base()
	st.snap.ReadAt, ent.limitsErr = nil, domain.ErrTenantUnknown
	_, err = mk(st, sy, ent).Settle(ctx, tA)
	assert.ErrorIs(t, err, domain.ErrTenantNotMetered)
	st, sy, ent = base()
	st.snap.ReadAt, ent.limitsErr = nil, domain.ErrEntitlementsUnavailable
	_, err = mk(st, sy, ent).Settle(ctx, tA)
	assert.ErrorIs(t, err, domain.ErrEntitlementsUnavailable)
	st, sy, ent = base()
	st.snap.ReadAt, sy.failOn = nil, "save_limits"
	_, err = mk(st, sy, ent).Settle(ctx, tA)
	assert.Error(t, err)

	// An ended period not closed yet: wait for its close (B-42).
	st, sy, ent = base()
	st.unclosed = true
	_, err = mk(st, sy, ent).Settle(ctx, tA)
	assert.ErrorIs(t, err, domain.ErrIngestBehind)
	st, sy, ent = base()
	st.failOn = "unclosed"
	_, err = mk(st, sy, ent).Settle(ctx, tA)
	assert.Error(t, err)

	// No ENT-I1 read yet: nothing to settle.
	st, sy, ent = base()
	st.snap.Inputs.LimitKnown = false
	res, err = mk(st, sy, ent).Settle(ctx, tA)
	require.NoError(t, err)
	assert.Zero(t, res.TokensSettled)

	// A rejected drawdown fails the settlement; the answer is 503.
	st, sy, ent = base()
	ent.ddErr = domain.ErrEntitlementsRejected
	_, err = mk(st, sy, ent).Settle(ctx, tA)
	assert.ErrorIs(t, err, domain.ErrEntitlementsUnavailable)

	// Defaults.
	svc := service.NewSettlementService(service.SettleDeps{}, service.SettleConfig{})
	_, err = svc.Settle(ctx, tA)
	assert.ErrorIs(t, err, domain.ErrSettlementDisabled)
	_ = service.NewCloseService(service.CloseDeps{}, service.CloseConfig{})
}
