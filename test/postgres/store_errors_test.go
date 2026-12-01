//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// storeCalls calls every store method once and returns the errors.
func storeCalls(ctx context.Context, tenant string) map[string]error {
	now := time.Now().UTC()
	ss := postgres.SyncStore{}
	ls := postgres.LifecycleStore{}
	is := postgres.IngestStore{}
	key := port.CounterKey{TenantID: tenant, PeriodStart: domain.MonthStart(now), Resource: domain.ResourceLLMTokens}
	row := port.SyncRow{TenantID: tenant, Target: domain.TargetIngressAPI, DesiredHash: []byte{1}}
	d := domain.DesiredValue{Target: domain.TargetIngressAPI, RPS: 1}
	errs := map[string]error{}
	rec := func(name string, err error) { errs[name] = err }

	_, err := ls.IsPurged(ctx, tenant)
	rec("IsPurged", err)
	_, err = ls.RequestSync(ctx, tenant, 0, now)
	rec("RequestSync", err)
	_, _, err = ls.LockTenant(ctx, tenant)
	rec("LockTenant", err)
	rec("SetLifecycle", ls.SetLifecycle(ctx, tenant, domain.MeteringActive, now))
	rec("SplitAtConversion", ls.SplitAtConversion(ctx, tenant, now, now, true))
	rec("Purge", ls.Purge(ctx, tenant))

	_, err = ss.SyncRequests(ctx, now, 1)
	rec("SyncRequests", err)
	rec("ClearSyncRequest", ss.ClearSyncRequest(ctx, tenant, now))
	_, err = ss.RequestResync(ctx, now, now)
	rec("RequestResync", err)
	_, err = ss.LockTenantForSync(ctx, tenant)
	rec("LockTenantForSync", err)
	rec("SaveEffectiveLimits", ss.SaveEffectiveLimits(ctx, domain.EffectiveLimits{TenantID: tenant, PlanCode: "pro", ModelTier: "standard"}))
	_, err = ss.OpenPeriod(ctx, tenant, now)
	rec("OpenPeriod", err)
	rec("SaveDesired", ss.SaveDesired(ctx, tenant, 1, d, false, now))
	_, err = ss.Counters(ctx, tenant, key.PeriodStart)
	rec("Counters", err)
	_, err = ss.PendingRenders(ctx, domain.TargetIngressAPI, 1)
	rec("PendingRenders", err)
	rec("StartApply", ss.StartApply(ctx, "00000000-0000-7000-8000-000000000001", domain.TargetIngressAPI, []port.SyncRow{row}))
	rec("SetApplyRevision", ss.SetApplyRevision(ctx, "00000000-0000-7000-8000-000000000001", "1"))
	rec("AckApply", ss.AckApply(ctx, "00000000-0000-7000-8000-000000000001", []port.SyncRow{row}, now))
	rec("FailApply", ss.FailApply(ctx, "00000000-0000-7000-8000-000000000001", []port.SyncRow{row}, "x"))
	_, err = ss.SupersedeOpenApplies(ctx)
	rec("SupersedeOpenApplies", err)
	_, err = ss.CeilingRows(ctx, nil, true, 1)
	rec("CeilingRows", err)
	rec("SaveCeilingCheck", ss.SaveCeilingCheck(ctx, row, domain.ObservedCeiling{Value: 1}, true, now))
	rec("SaveCeilingCheckMismatch", ss.SaveCeilingCheck(ctx, row, domain.ObservedCeiling{Value: 1}, false, now))
	_, err = ss.RestoreCandidates(ctx, now, 1)
	rec("RestoreCandidates", err)
	_, err = ss.CompleteRestore(ctx, port.RestoreCandidate{Key: key}, nil, "00000000-0000-7000-8000-000000000002")
	rec("CompleteRestore", err)
	_, err = ss.RemovalRows(ctx, 1)
	rec("RemovalRows", err)
	rec("DeleteSyncRow", ss.DeleteSyncRow(ctx, tenant, domain.TargetIngressAPI))
	_, err = ss.DropCheckRows(ctx)
	rec("DropCheckRows", err)
	_, err = ss.SampleTenants(ctx, "", 1)
	rec("SampleTenants", err)
	_, _, err = ss.SetAPISample(ctx, key, 1, now)
	rec("SetAPISample", err)
	_, err = ss.Gauges(ctx, now)
	rec("Gauges", err)

	_, err = is.PurgedTenants(ctx, []string{tenant})
	rec("PurgedTenants", err)
	rec("EnsureTenants", is.EnsureTenants(ctx, []string{tenant}))
	_, err = is.TenantContexts(ctx, []string{tenant})
	rec("TenantContexts", err)
	_, err = is.PeriodFor(ctx, tenant, now, now)
	rec("PeriodFor", err)
	_, err = is.InsertEvents(ctx, []port.EventRow{{Record: domain.UsageRecord{CallID: tenant, TenantID: tenant, OccurredAt: now}, PeriodStart: now}})
	rec("InsertEvents", err)
	_, err = is.AddToCounters(ctx, []port.CounterDelta{{Key: key}})
	rec("AddToCounters", err)
	_, err = is.CoveredAddonTokens(ctx, tenant, now)
	rec("CoveredAddonTokens", err)
	rec("SaveCounterState", is.SaveCounterState(ctx, key, domain.CounterState{RestoreCause: domain.RestoreLimitRaised}))
	_, err = is.LogQuotaEvent(ctx, key, domain.QuotaEvent{Type: domain.EventQuotaWarning}, "00000000-0000-7000-8000-000000000003")
	rec("LogQuotaEvent", err)
	return errs
}

// Every store method needs the transaction RunInTx puts in the context, and
// returns the database's error unchanged (so the caller rolls back and the
// work is retried).
func TestStores_ErrorsSurface(t *testing.T) {
	d := newDB(t)
	tenant := newTenant()

	for name, err := range storeCalls(context.Background(), tenant) {
		assert.ErrorIs(t, err, postgres.ErrNoTx, name)
	}

	// Inside a transaction the database has aborted: every call fails.
	var errs map[string]error
	require.Error(t, postgres.NewTxRunner(d.system).RunInTx(context.Background(), func(ctx context.Context) error {
		tx, _ := postgres.TxFrom(ctx)
		_, _ = tx.Exec(ctx, `SELECT 1/0`)
		errs = storeCalls(ctx, tenant)
		return assert.AnError
	}))
	for name, err := range errs {
		assert.Error(t, err, name)
	}
}
