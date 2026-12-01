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
	_, err = ss.Gauges(ctx, now, time.Hour)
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
	cs := postgres.CloseStore{}
	pk := port.PeriodKey{TenantID: tenant, PeriodStart: key.PeriodStart}
	st := port.Settlement{TenantID: tenant, PeriodStart: key.PeriodStart, Seq: 1, Kind: domain.SettlementPeriodClose,
		RequestID: "00000000-0000-5000-8000-000000000009", Tokens: 1}
	_, err = cs.MarkClosing(ctx, now, "00000000-0000-7000-8000-000000000004")
	rec("MarkClosing", err)
	_, err = cs.ClosingPeriods(ctx, now, port.PeriodKey{}, 1)
	rec("ClosingPeriods", err)
	rec("LockTenant", cs.LockTenant(ctx, tenant))
	_, err = cs.Snapshot(ctx, pk)
	rec("Snapshot", err)
	rec("SaveTotals", cs.SaveTotals(ctx, domain.PeriodTotals{TenantID: tenant, Period: domain.MonthlyPeriodFor(now), Revision: 1, PlanCode: "pro"}))
	rec("InsertSettlement", cs.InsertSettlement(ctx, st))
	rec("ArmWindowReset", cs.ArmWindowReset(ctx, pk))
	rec("SetFinalSample", cs.SetFinalSample(ctx, pk, 1, now))
	_, err = cs.ActiveTenants(ctx, "", 1)
	rec("ActiveTenants", err)
	_, err = cs.RequestSyncAll(ctx, now)
	rec("RequestSyncAll", err)
	_, err = cs.RecloseCandidates(ctx, now, 1)
	rec("RecloseCandidates", err)
	_, err = cs.LateBeyondWindow(ctx, now, time.Hour)
	rec("LateBeyondWindow", err)
	_, err = cs.HasUnclosedEnded(ctx, tenant, now)
	rec("HasUnclosedEnded", err)
	rec("LateBeyondWindow", err)
	_, err = cs.PendingSettlements(ctx, tenant, 1)
	rec("PendingSettlements", err)
	rec("RecordSettlement", cs.RecordSettlement(ctx, st, domain.DrawdownResult{DrawdownID: "d"}))
	rec("FailSettlement", cs.FailSettlement(ctx, st, "x", true))
	rec("DeferSyncRequest", ss.DeferSyncRequest(ctx, tenant, now))
	ip := postgres.IngestProgressStore{}
	rec("RecordProgress", ip.RecordProgress(ctx, "c", time.Second, now))
	_, _, err = ip.IngestLag(ctx, now)
	rec("IngestLag", err)
	is2 := postgres.IdempotencyStore{}
	_, _, _, _, err = is2.Lookup(ctx, "k")
	rec("Lookup", err)
	rec("Save", is2.Save(ctx, "k", []byte{1}, 200, []byte(`{}`)))
	qs := postgres.QueryStore{}
	_, _, err = qs.ViewInputs(ctx, tenant, now)
	rec("ViewInputs", err)
	_, err = qs.MonthView(ctx, tenant, domain.MonthStart(now))
	rec("MonthView", err)
	_, err = qs.PeriodsOfMonth(ctx, tenant, domain.MonthStart(now))
	rec("PeriodsOfMonth", err)
	_, err = qs.SyncDrift(ctx, 1)
	rec("SyncDrift", err)
	_, _, err = qs.InsertCorrection(ctx, domain.Correction{ID: tenant, TenantID: tenant, PeriodStart: now,
		Resource: domain.ResourceLLMTokens, Delta: 1, Reason: "r", OperatorID: tenant})
	rec("InsertCorrection", err)
	month := domain.MonthStart(now)
	rs := postgres.ReconStore{}
	_, err = rs.StartRun(ctx, port.NewReconRun{RunID: "00000000-0000-7000-8000-000000000005", Month: month,
		Provider: "bedrock", SourceKind: "s3", SourceRef: "s3://b/k", RequestedBy: tenant, Reason: "r"})
	rec("StartRun", err)
	_, err = rs.IngestedByBackendDay(ctx, month, time.Second)
	rec("IngestedByBackendDay", err)
	rec("CompleteRun", rs.CompleteRun(ctx, "00000000-0000-7000-8000-000000000005", domain.ReconTotals{},
		[]domain.ReconFinding{{FindingID: "00000000-0000-7000-8000-000000000006", Dimension: "backend", Key: "k"}}))
	rec("FailRun", rs.FailRun(ctx, "00000000-0000-7000-8000-000000000005", "x"))
	_, err = rs.FailStale(ctx, time.Hour)
	rec("FailStale", err)
	_, err = rs.Run(ctx, "00000000-0000-7000-8000-000000000005")
	rec("Run", err)
	ts := postgres.TrialReportStore{}
	_, err = ts.ReportExists(ctx, month)
	rec("ReportExists", err)
	_, err = ts.UnclosedPeriods(ctx, month)
	rec("UnclosedPeriods", err)
	_, err = ts.TrialPeriods(ctx, month)
	rec("TrialPeriods", err)
	_, err = ts.TrialTenants(ctx, month)
	rec("TrialTenants", err)
	_, err = ts.SaveReport(ctx, domain.TrialReport{Month: month.Format("2006-01"), GeneratedAt: now,
		JobRunID: "00000000-0000-7000-8000-000000000007"})
	rec("SaveReport", err)
	_, err = ts.Report(ctx, month)
	rec("Report", err)
	ms := postgres.MaintenanceStore{}
	_, err = ms.EnsurePartitions(ctx, month, 1)
	rec("EnsurePartitions", err)
	_, err = ms.DropPartitionsBefore(ctx, month.AddDate(-30, 0, 0))
	rec("DropPartitionsBefore", err)
	_, err = ms.DefaultPartitionRows(ctx)
	rec("DefaultPartitionRows", err)
	_, err = ms.PruneIdempotency(ctx, time.Hour)
	rec("PruneIdempotency", err)
	if auditQ != nil {
		rec("AuditEnqueue", auditQ.Enqueue(ctx, domain.AuditEntry{TenantID: tenant, EntryType: domain.AuditUsageCorrected,
			Action: "a", SourceEventType: "S", OccurredAt: now, KeyParts: []string{"x"}}))
	}
	return errs
}

// auditQ is set by TestStores_ErrorsSurface (Strict, so the library returns
// database errors).
var auditQ *postgres.AuditEnqueuer

// Every store method needs the transaction RunInTx puts in the context, and
// returns the database's error unchanged (so the caller rolls back and the
// work is retried).
func TestStores_ErrorsSurface(t *testing.T) {
	d := newDB(t)
	tenant := newTenant()
	auditQ = auditEnqueuer(t)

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
