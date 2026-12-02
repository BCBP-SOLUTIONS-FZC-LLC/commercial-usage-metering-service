package service

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// TrialReportService builds the trial-usage-report (§8.13) and serves UM-O6.
// It runs on the sysPool: it reads every trial tenant.
type TrialReportService struct {
	tx    port.TxRunner
	store port.TrialReportStore
	audit port.AuditEnqueuer // optional
	ids   port.IDGenerator
	now   func() time.Time
}

// NewTrialReportService wires it.
func NewTrialReportService(tx port.TxRunner, store port.TrialReportStore, audit port.AuditEnqueuer, ids port.IDGenerator, now func() time.Time) *TrialReportService {
	if now == nil {
		now = time.Now
	}
	return &TrialReportService{tx: tx, store: store, audit: audit, ids: ids, now: now}
}

// TrialBuildResult says what a run did.
type TrialBuildResult struct {
	Month   string
	Built   bool
	Skipped string // "exists" or "not_closed" when nothing was built
	Rows    int
	RunID   string
}

// Build builds the previous calendar month once (a later run is a no-op). A
// month with a period not closed yet is skipped and built by a later run
// (the next day's, or the catch-up's alert first). The report and the AL-5
// entry commit together.
func (s *TrialReportService) Build(ctx context.Context) (TrialBuildResult, error) {
	month := domain.MonthStart(s.now()).AddDate(0, -1, 0)
	res := TrialBuildResult{Month: month.Format("2006-01"), RunID: s.ids.NewEventID()}
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		res.Built, res.Skipped, res.Rows = false, "", 0
		exists, err := s.store.ReportExists(ctx, month)
		if err != nil || exists {
			res.Skipped = "exists"
			return err
		}
		unclosed, err := s.store.UnclosedPeriods(ctx, month)
		if err != nil {
			return err
		}
		if unclosed > 0 {
			res.Skipped = "not_closed"
			return nil
		}
		periods, err := s.store.TrialPeriods(ctx, month)
		if err != nil {
			return err
		}
		prev, err := s.store.TrialTenants(ctx, month.AddDate(0, -1, 0))
		if err != nil {
			return err
		}
		rows, th := domain.BuildTrialReport(month, periods, prev)
		if rows == nil {
			rows = []domain.TrialRow{}
		}
		saved, err := s.store.SaveReport(ctx, domain.TrialReport{Month: res.Month, Rows: rows, Thresholds: th, JobRunID: res.RunID})
		if err != nil || !saved {
			res.Skipped = "exists"
			return err
		}
		res.Built, res.Rows = true, len(rows)
		if s.audit == nil {
			return nil
		}
		return s.audit.Enqueue(ctx, domain.AuditEntry{
			TenantID: domain.PlatformTenantID, EntryType: domain.AuditCrossTenantJobRan, Action: "trial-usage-report.completed",
			SourceEventType: domain.AuditSourceJobRan, TargetType: "trial_usage_report", TargetID: res.Month,
			OccurredAt: s.now(), KeyParts: []string{"trial-usage-report", res.RunID},
			Metadata: map[string]any{"job": "trial-usage-report", "run_id": res.RunID, "month": res.Month, "rows": len(rows),
				"thresholds_breached": breached(th)},
		})
	})
	return res, err
}

func breached(t domain.TrialThresholds) []string {
	var out []string
	for name, m := range map[string]domain.TrialMetric{
		"second_allocation_tenants_pct": t.SecondAllocationTenants, "second_allocation_tokens_pct": t.SecondAllocationTokens,
		"addon_exhausted_tenants_pct": t.AddonExhausted, "enterprise_trial_tokens_pct": t.EnterpriseTokens,
	} {
		if m.Breached {
			out = append(out, name)
		}
	}
	return out
}

// Report is UM-O6. domain.ErrReportMissing when the month has none yet.
func (s *TrialReportService) Report(ctx context.Context, month time.Time) (domain.TrialReport, error) {
	var r domain.TrialReport
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		r, err = s.store.Report(ctx, month)
		return err
	})
	return r, err
}

// MaintenanceService is partition-maintenance (§4.2.3 UE-3, §15.3) and the
// idempotency prune.
type MaintenanceService struct {
	tx        port.TxRunner
	store     port.MaintenanceStore
	retention int // RAW_USAGE_RETENTION_MONTHS, 13
	now       func() time.Time
}

// NewMaintenanceService wires it. retention below 4 months is raised to 4
// (the database refuses a cut-off later than three months ago).
func NewMaintenanceService(tx port.TxRunner, store port.MaintenanceStore, retentionMonths int, now func() time.Time) *MaintenanceService {
	if now == nil {
		now = time.Now
	}
	if retentionMonths < 4 {
		retentionMonths = 4
	}
	return &MaintenanceService{tx: tx, store: store, retention: retentionMonths, now: now}
}

// PartitionResult is what partition-maintenance did.
type PartitionResult struct {
	Created     int
	Dropped     int
	DefaultRows int64
	Cutoff      string
}

// Partitions keeps the current month and the next three partitioned, drops
// the months wholly older than the retention, and counts rows that fell in
// the default partition (UsageMeteringPartitionMissing).
func (s *MaintenanceService) Partitions(ctx context.Context) (PartitionResult, error) {
	now := s.now()
	cutoff := domain.MonthStart(now).AddDate(0, -s.retention, 0)
	res := PartitionResult{Cutoff: cutoff.Format("2006-01-02")}
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		if res.Created, err = s.store.EnsurePartitions(ctx, domain.MonthStart(now), 4); err != nil {
			return err
		}
		if res.Dropped, err = s.store.DropPartitionsBefore(ctx, cutoff); err != nil {
			return err
		}
		res.DefaultRows, err = s.store.DefaultPartitionRows(ctx)
		return err
	})
	return res, err
}

// PruneRenderApplies deletes finished render_applies older than retention.
func (s *MaintenanceService) PruneRenderApplies(ctx context.Context, retention time.Duration) (int64, error) {
	var n int64
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		n, err = s.store.PruneRenderApplies(ctx, retention)
		return err
	})
	return n, err
}

// PruneIdempotency deletes idempotency_records past the 24 h replay window
// (§4.2.13).
func (s *MaintenanceService) PruneIdempotency(ctx context.Context) (int64, error) {
	var n int64
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		n, err = s.store.PruneIdempotency(ctx, 24*time.Hour)
		return err
	})
	return n, err
}
