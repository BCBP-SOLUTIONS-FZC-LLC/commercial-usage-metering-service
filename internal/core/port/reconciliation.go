package port

import (
	"context"
	"io"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// ReconSource opens the provider's usage export named by a run's source_ref
// (an s3:// key in the reconciliation bucket, §8.11).
type ReconSource interface {
	Open(ctx context.Context, sourceRef string) (io.ReadCloser, error)
}

// NewReconRun is a run to start (UM-O2).
type NewReconRun struct {
	RunID       string
	Month       time.Time
	Provider    string
	SourceKind  string
	SourceRef   string
	RequestedBy string
	Reason      string
	// StaleAfter: a run still running after this long (twice
	// RECON_RUN_TIMEOUT, so the original has timed out and written its
	// failure) was interrupted and may be taken over by a new start.
	StaleAfter time.Duration
}

// ReconStore keeps reconciliation runs and findings (global tables, sysPool).
// Methods run in the transaction ctx carries.
type ReconStore interface {
	// StartRun inserts a running run, or restarts a failed one, or one
	// running for longer than r.StaleAfter, with the same (month, provider,
	// source_ref) under its existing run_id. Otherwise a running or
	// completed one is domain.ErrRunExists. It returns the run_id used.
	StartRun(ctx context.Context, r NewReconRun) (string, error)
	// IngestedByBackendDay sums usage_events of a month (all payers, late
	// included) by backend and UTC day (§8.11 step 2), with the transaction's
	// statement timeout raised to timeout (the pool's default is seconds).
	IngestedByBackendDay(ctx context.Context, month time.Time, timeout time.Duration) (map[domain.BackendDay]int64, error)
	// CompleteRun writes the totals and findings and marks the run completed.
	CompleteRun(ctx context.Context, runID string, t domain.ReconTotals, f []domain.ReconFinding) error
	// FailRun marks a running run failed with its reason.
	FailRun(ctx context.Context, runID, reason string) error
	// FailStale marks runs still running after maxAge failed (an api restart
	// interrupted them) and returns how many.
	FailStale(ctx context.Context, maxAge time.Duration) (int, error)
	// Run reads a run with its findings; domain.ErrRunNotFound if absent.
	Run(ctx context.Context, runID string) (domain.ReconRun, error)
}

// ReconObserver records the run's metrics (§11.2).
type ReconObserver interface {
	ReconCompleted(provider string, delta int64, overThreshold int)
}

// TrialReportStore builds and reads trial_usage_reports (global, sysPool).
type TrialReportStore interface {
	// ReportExists reports whether the month's report is already stored.
	ReportExists(ctx context.Context, month time.Time) (bool, error)
	// UnclosedPeriods counts the month's periods not closed yet.
	UnclosedPeriods(ctx context.Context, month time.Time) (int, error)
	// TrialPeriods returns the month's trial periods (latest revision with
	// is_trial), with tokens by backend.
	TrialPeriods(ctx context.Context, month time.Time) ([]domain.TrialPeriod, error)
	// TrialTenants returns the tenants with a trial period in the month.
	TrialTenants(ctx context.Context, month time.Time) (map[string]bool, error)
	// SaveReport inserts the month's report; false if one already exists.
	SaveReport(ctx context.Context, r domain.TrialReport) (bool, error)
	// Report reads a month's report; domain.ErrReportMissing if absent.
	Report(ctx context.Context, month time.Time) (domain.TrialReport, error)
}

// MaintenanceStore runs partition-maintenance and the prunes (sysPool).
type MaintenanceStore interface {
	// EnsurePartitions creates the monthly usage_events partitions from
	// `from` for `months` months and returns how many were new.
	EnsurePartitions(ctx context.Context, from time.Time, months int) (int, error)
	// DropPartitionsBefore drops monthly partitions wholly before cut-off.
	DropPartitionsBefore(ctx context.Context, cutoff time.Time) (int, error)
	// DefaultPartitionRows counts rows in usage_events_default (UE-3).
	DefaultPartitionRows(ctx context.Context) (int64, error)
	// PruneIdempotency deletes idempotency_records older than retention.
	PruneIdempotency(ctx context.Context, retention time.Duration) (int64, error)
	// PruneRenderApplies deletes finished render_applies (not `submitted`)
	// older than retention.
	PruneRenderApplies(ctx context.Context, retention time.Duration) (int64, error)
}
