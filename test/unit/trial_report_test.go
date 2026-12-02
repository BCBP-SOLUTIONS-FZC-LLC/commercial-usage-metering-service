package unit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// §8.13 rows and P-4A metrics.
func TestBuildTrialReport(t *testing.T) {
	conv := oct.AddDate(0, 0, 14)
	profile := "reduced"
	periods := []domain.TrialPeriod{
		// Converted mid-month; used its whole base and part of the add-on.
		{TenantID: "a", PeriodStart: oct, PlanCode: "pro", TrialProfile: &profile, TokensTotal: 1_200, BaseQuota: i64(1_000),
			AddonCapacity: 500, AddonConsumed: 200, ConvertedAt: &conv, TokensByBackend: map[string]int64{"sonnet": 1_200}},
		// In trial last month too; bought add-on tokens and used them all.
		{TenantID: "b", PeriodStart: oct, PlanCode: "enterprise", TokensTotal: 3_000, BaseQuota: i64(2_500),
			AddonCapacity: 500, AddonConsumed: 500, TokensByBackend: map[string]int64{"sonnet": 2_000, "titan": 1_000}},
		// Unlimited base, nothing bought.
		{TenantID: "c", PeriodStart: oct, PlanCode: "starter", TokensTotal: 800, TokensByBackend: map[string]int64{}},
		// A second trial period of c in the same month: one row.
		{TenantID: "c", PeriodStart: oct.AddDate(0, 0, 3), PlanCode: "starter", TokensTotal: 200, BaseQuota: i64(100),
			ConvertedAt: ptrTime(oct.AddDate(0, -2, 0)), TokensByBackend: map[string]int64{"titan": 200}},
	}
	rows, th := domain.BuildTrialReport(oct, periods, map[string]bool{"b": true})
	require.Len(t, rows, 3)
	a, b, c := rows[0], rows[1], rows[2]
	assert.Equal(t, int64(1_000), a.TrialProfileTokensUsed)
	assert.Equal(t, int64(200), a.AddonTokensUsed)
	require.NotNil(t, a.ConvertedAt)
	assert.False(t, a.AddonsExhaustedBeforeConversion)
	assert.True(t, b.SecondAllocation)
	assert.Equal(t, int64(3_000), b.TokensAfterBoundary)
	assert.True(t, b.AddonsExhaustedBeforeConversion)
	assert.Equal(t, int64(1_000), c.TrialTokensTotal)
	assert.Equal(t, int64(900), c.TrialProfileTokensUsed, "800 (unlimited) + min(200, 100)")
	assert.Nil(t, c.ConvertedAt, "a conversion outside the month is not shown")
	assert.Equal(t, map[string]int64{"titan": 200}, c.TokensByBackend)

	assert.Equal(t, domain.TrialMetric{Value: 33.33, Threshold: 10, Breached: true}, th.SecondAllocationTenants)
	assert.Equal(t, 57.69, th.SecondAllocationTokens.Value, "3,000 of 5,200")
	assert.Equal(t, 33.33, th.AddonExhausted.Value, "b of all three trial tenants (HLD P-4A)")
	assert.True(t, th.EnterpriseTokens.Breached)

	rows, th = domain.BuildTrialReport(oct, nil, nil)
	assert.Empty(t, rows)
	assert.Zero(t, th.SecondAllocationTenants.Value)
}

func ptrTime(t time.Time) *time.Time { return &t }

type fakeTrialStore struct {
	failOn   string
	exists   bool
	unclosed int
	periods  []domain.TrialPeriod
	saved    *domain.TrialReport
	notSaved bool
}

func (f *fakeTrialStore) op(n string) error {
	if f.failOn == n {
		return errStore
	}
	return nil
}
func (f *fakeTrialStore) ReportExists(context.Context, time.Time) (bool, error) {
	return f.exists, f.op("exists")
}
func (f *fakeTrialStore) UnclosedPeriods(context.Context, time.Time) (int, error) {
	return f.unclosed, f.op("unclosed")
}
func (f *fakeTrialStore) TrialPeriods(context.Context, time.Time) ([]domain.TrialPeriod, error) {
	return f.periods, f.op("periods")
}
func (f *fakeTrialStore) TrialTenants(context.Context, time.Time) (map[string]bool, error) {
	return map[string]bool{}, f.op("tenants")
}
func (f *fakeTrialStore) SaveReport(_ context.Context, r domain.TrialReport) (bool, error) {
	f.saved = &r
	return !f.notSaved, f.op("save")
}
func (f *fakeTrialStore) Report(context.Context, time.Time) (domain.TrialReport, error) {
	if f.saved == nil {
		return domain.TrialReport{}, domain.ErrReportMissing
	}
	return *f.saved, f.op("report")
}

// trial-usage-report (§8.13): the previous month once, skipped while a period
// is open, the report and its AL-5 entry together.
func TestTrialReportService(t *testing.T) {
	ctx := context.Background()
	now := func() time.Time { return time.Date(2026, 11, 2, 5, 0, 0, 0, time.UTC) }
	store, a := &fakeTrialStore{periods: []domain.TrialPeriod{{TenantID: "a", TokensTotal: 10}}}, &auditRec{}
	svc := service.NewTrialReportService(passTx{}, store, a, &seqIDs{}, now)
	res, err := svc.Build(ctx)
	require.NoError(t, err)
	assert.True(t, res.Built)
	assert.Equal(t, "2026-10", res.Month)
	assert.Equal(t, 1, res.Rows)
	require.Len(t, a.entries, 1)
	assert.Equal(t, "trial-usage-report.completed", a.entries[0].Action)
	assert.Equal(t, "2026-10", a.entries[0].TargetID)
	r, err := svc.Report(ctx, oct)
	require.NoError(t, err)
	assert.Equal(t, "2026-10", r.Month)

	for name, c := range map[string]struct {
		store *fakeTrialStore
		skip  string
	}{
		"exists":     {&fakeTrialStore{exists: true}, "exists"},
		"not closed": {&fakeTrialStore{unclosed: 2}, "not_closed"},
		"raced":      {&fakeTrialStore{notSaved: true}, "exists"},
	} {
		res, err := service.NewTrialReportService(passTx{}, c.store, nil, &seqIDs{}, now).Build(ctx)
		require.NoError(t, err, name)
		assert.False(t, res.Built, name)
		assert.Equal(t, c.skip, res.Skipped, name)
	}
	res, err = service.NewTrialReportService(passTx{}, &fakeTrialStore{}, nil, &seqIDs{}, now).Build(ctx)
	require.NoError(t, err)
	assert.True(t, res.Built, "an empty month still records its report")
	for _, step := range []string{"exists", "unclosed", "periods", "tenants", "save"} {
		_, err := service.NewTrialReportService(passTx{}, &fakeTrialStore{failOn: step}, nil, &seqIDs{}, now).Build(ctx)
		assert.ErrorIs(t, err, errStore, step)
	}
	_, err = service.NewTrialReportService(passTx{}, &fakeTrialStore{periods: []domain.TrialPeriod{{TenantID: "a"}}},
		&auditRec{err: errStore}, &seqIDs{}, now).Build(ctx)
	assert.ErrorIs(t, err, errStore)
	_, err = service.NewTrialReportService(passTx{}, &fakeTrialStore{}, nil, &seqIDs{}, nil).Report(ctx, oct)
	assert.ErrorIs(t, err, domain.ErrReportMissing)
}

type fakeMaint struct {
	failOn string
	cutoff time.Time
	from   time.Time
	months int
}

func (f *fakeMaint) op(n string) error {
	if f.failOn == n {
		return errStore
	}
	return nil
}
func (f *fakeMaint) EnsurePartitions(_ context.Context, from time.Time, months int) (int, error) {
	f.from, f.months = from, months
	return 1, f.op("ensure")
}
func (f *fakeMaint) DropPartitionsBefore(_ context.Context, c time.Time) (int, error) {
	f.cutoff = c
	return 2, f.op("drop")
}
func (f *fakeMaint) DefaultPartitionRows(context.Context) (int64, error) { return 3, f.op("default") }
func (f *fakeMaint) PruneRenderApplies(context.Context, time.Duration) (int64, error) {
	return 0, nil
}

func (f *fakeMaint) PruneIdempotency(context.Context, time.Duration) (int64, error) {
	return 4, f.op("prune")
}

// partition-maintenance (UE-3, §15.3): the current month and three ahead;
// the cut-off RAW_USAGE_RETENTION_MONTHS before this month, never under 4.
func TestMaintenanceService(t *testing.T) {
	ctx := context.Background()
	now := func() time.Time { return time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC) }
	f := &fakeMaint{}
	res, err := service.NewMaintenanceService(passTx{}, f, 13, now).Partitions(ctx)
	require.NoError(t, err)
	assert.Equal(t, service.PartitionResult{Created: 1, Dropped: 2, DefaultRows: 3, Cutoff: "2025-11-01"}, res)
	assert.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), f.from)
	assert.Equal(t, 4, f.months)

	_, err = service.NewMaintenanceService(passTx{}, f, 1, now).Partitions(ctx)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), f.cutoff, "raised to 4 months")

	for _, step := range []string{"ensure", "drop", "default"} {
		_, err := service.NewMaintenanceService(passTx{}, &fakeMaint{failOn: step}, 13, nil).Partitions(ctx)
		assert.ErrorIs(t, err, errStore, step)
	}
	n, err := service.NewMaintenanceService(passTx{}, f, 13, nil).PruneIdempotency(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(4), n)
}

// B-63: the conversion moment decides whether a period was trial.
func TestPeriodIsTrial(t *testing.T) {
	conv := oct.AddDate(0, 0, 14)
	before := domain.Period{Start: oct, End: conv}
	after := domain.Period{Start: conv, End: oct.AddDate(0, 1, 0)}
	whole := domain.Period{Start: oct, End: oct.AddDate(0, 1, 0)}
	assert.True(t, domain.PeriodIsTrial(before, &conv, false), "ends at the conversion")
	assert.False(t, domain.PeriodIsTrial(after, &conv, true), "starts at the conversion")
	assert.True(t, domain.PeriodIsTrial(whole, &conv, true), "straddles (no split): the current flag")
	assert.False(t, domain.PeriodIsTrial(whole, &conv, false))
	assert.True(t, domain.PeriodIsTrial(whole, nil, true), "no conversion: the current flag")
}
