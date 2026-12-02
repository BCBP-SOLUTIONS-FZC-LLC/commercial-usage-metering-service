package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// ReconStore implements port.ReconStore (global tables; sysPool).
type ReconStore struct{}

var _ port.ReconStore = ReconStore{}

// StartRun inserts a running run, or restarts the failed (or stale running)
// one with the same (month, provider, source_ref).
func (ReconStore) StartRun(ctx context.Context, r port.NewReconRun) (string, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO reconciliation_runs (run_id, month, provider, source_ref, source_kind, status, requested_by, reason)
		VALUES ($1, $2::date, $3, $4, $5, 'running', $6, $7)
		ON CONFLICT (month, provider, source_ref) DO UPDATE
		SET status = 'running', source_kind = EXCLUDED.source_kind, requested_by = EXCLUDED.requested_by,
		    reason = EXCLUDED.reason, started_at = now(), completed_at = NULL, last_error = NULL
		WHERE reconciliation_runs.status = 'failed'
		   OR (reconciliation_runs.status = 'running' AND reconciliation_runs.started_at < now() - $8::bigint * interval '1 millisecond')
		RETURNING run_id::text`,
		r.RunID, r.Month, r.Provider, r.SourceRef, r.SourceKind, r.RequestedBy, r.Reason, staleMillis(r.StaleAfter)).Scan(&id)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return "", domain.ErrRunExists
	}
	return id, err
}

// IngestedByBackendDay sums a month's usage_events by backend and UTC day.
func (ReconStore) IngestedByBackendDay(ctx context.Context, month time.Time, timeout time.Duration) (map[domain.BackendDay]int64, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	if timeout > 0 {
		if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`,
			fmt.Sprintf("%dms", timeout.Milliseconds())); err != nil {
			return nil, err
		}
	}
	rows, err := tx.Query(ctx, `SELECT backend, (occurred_at AT TIME ZONE 'UTC')::date, sum(tokens_in + tokens_out)
		FROM usage_events WHERE month = $1::date GROUP BY 1, 2`, month)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.BackendDay]int64{}
	for rows.Next() {
		var k domain.BackendDay
		var n int64
		if err := rows.Scan(&k.Backend, &k.Day, &n); err != nil {
			return nil, err
		}
		k.Day = time.Date(k.Day.Year(), k.Day.Month(), k.Day.Day(), 0, 0, 0, 0, time.UTC)
		out[k] += n
	}
	return out, rows.Err()
}

// CompleteRun writes the totals and findings of a running run.
func (ReconStore) CompleteRun(ctx context.Context, runID string, t domain.ReconTotals, f []domain.ReconFinding) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE reconciliation_runs SET status = 'completed', ingested_tokens = $2, provider_tokens = $3,
			delta_tokens = $4, delta_pct = $5, completed_at = now()
		WHERE run_id = $1 AND status = 'running'`, runID, t.IngestedTokens, t.ProviderTokens, t.DeltaTokens, t.DeltaPct)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("reconciliation run is not running")
	}
	for _, x := range f {
		if _, err := tx.Exec(ctx, `INSERT INTO reconciliation_findings (finding_id, run_id, dimension, key, ingested_tokens,
				provider_tokens, delta_tokens, over_threshold) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			x.FindingID, runID, x.Dimension, x.Key, x.IngestedTokens, x.ProviderTokens, x.DeltaTokens, x.OverThreshold); err != nil {
			return err
		}
	}
	return nil
}

// FailRun marks a running run failed.
func (ReconStore) FailRun(ctx context.Context, runID, reason string) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE reconciliation_runs SET status = 'failed', last_error = $2, completed_at = now()
		WHERE run_id = $1 AND status = 'running'`, runID, reason)
	return err
}

// FailStale fails runs running longer than maxAge (database clock).
func (ReconStore) FailStale(ctx context.Context, maxAge time.Duration) (int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `UPDATE reconciliation_runs SET status = 'failed', last_error = 'interrupted (api restart)', completed_at = now()
		WHERE status = 'running' AND started_at < now() - make_interval(secs => $1::float8)`, maxAge.Seconds())
	return int(tag.RowsAffected()), err
}

// Run reads a run and its findings, over-threshold first.
func (ReconStore) Run(ctx context.Context, runID string) (domain.ReconRun, error) {
	var r domain.ReconRun
	tx, err := txOf(ctx)
	if err != nil {
		return r, err
	}
	var month time.Time
	var in, prov, delta *int64
	var pct *float64
	err = tx.QueryRow(ctx, `SELECT run_id::text, month, provider, source_kind, source_ref, status, ingested_tokens, provider_tokens,
			delta_tokens, delta_pct::float8, requested_by::text, reason, started_at, completed_at, last_error
		FROM reconciliation_runs WHERE run_id = $1`, runID).Scan(&r.RunID, &month, &r.Provider, &r.SourceKind, &r.SourceRef,
		&r.Status, &in, &prov, &delta, &pct, &r.RequestedBy, &r.Reason, &r.StartedAt, &r.CompletedAt, &r.Error)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return r, domain.ErrRunNotFound
	}
	if err != nil {
		return r, err
	}
	r.Month = month.Format("2006-01")
	if in != nil && prov != nil && delta != nil {
		r.Totals = &domain.ReconTotals{IngestedTokens: *in, ProviderTokens: *prov, DeltaTokens: *delta, DeltaPct: pct}
	}
	rows, err := tx.Query(ctx, `SELECT finding_id::text, dimension, key, ingested_tokens, provider_tokens, delta_tokens, over_threshold
		FROM reconciliation_findings WHERE run_id = $1 ORDER BY over_threshold DESC, dimension, key`, runID)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	r.Findings = []domain.ReconFinding{}
	for rows.Next() {
		var f domain.ReconFinding
		if err := rows.Scan(&f.FindingID, &f.Dimension, &f.Key, &f.IngestedTokens, &f.ProviderTokens, &f.DeltaTokens, &f.OverThreshold); err != nil {
			return r, err
		}
		r.Findings = append(r.Findings, f)
	}
	return r, rows.Err()
}

// TrialReportStore implements port.TrialReportStore (sysPool).
type TrialReportStore struct{}

var _ port.TrialReportStore = TrialReportStore{}

// ReportExists reports whether a month's report is stored.
func (TrialReportStore) ReportExists(ctx context.Context, month time.Time) (bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return false, err
	}
	var ok bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM trial_usage_reports WHERE month = $1::date)`, month).Scan(&ok)
	return ok, err
}

// UnclosedPeriods counts the month's periods not closed.
func (TrialReportStore) UnclosedPeriods(ctx context.Context, month time.Time) (int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM usage_periods WHERE month = $1::date AND status <> 'closed'`, month).Scan(&n)
	return n, err
}

const latestTrialTotals = `SELECT * FROM (
		SELECT DISTINCT ON (t.tenant_id, t.period_start) t.tenant_id, t.period_start, t.plan_code, t.is_trial,
			t.trial_profile, t.tokens_total, t.base_token_quota, t.addon_capacity, t.addon_consumed
		FROM period_totals t JOIN usage_periods p ON p.tenant_id = t.tenant_id AND p.period_start = t.period_start
		WHERE p.month = $1::date
		ORDER BY t.tenant_id, t.period_start, t.revision DESC) latest
	WHERE is_trial`

// TrialPeriods returns the month's trial periods from their latest revision,
// with the tenant's trial profile and conversion moment, and tenant-paid
// tokens by backend.
func (TrialReportStore) TrialPeriods(ctx context.Context, month time.Time) ([]domain.TrialPeriod, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT l.tenant_id::text, l.period_start, coalesce(l.plan_code, ''), l.trial_profile, l.tokens_total,
			l.base_token_quota, l.addon_capacity, l.addon_consumed, m.converted_at
		FROM (`+latestTrialTotals+`) l JOIN tenant_metering m ON m.tenant_id = l.tenant_id
		ORDER BY l.tenant_id, l.period_start`, month)
	if err != nil {
		return nil, err
	}
	var out []domain.TrialPeriod
	idx := map[[2]string]int{}
	for rows.Next() {
		var p domain.TrialPeriod
		if err := rows.Scan(&p.TenantID, &p.PeriodStart, &p.PlanCode, &p.TrialProfile, &p.TokensTotal, &p.BaseQuota,
			&p.AddonCapacity, &p.AddonConsumed, &p.ConvertedAt); err != nil {
			rows.Close()
			return nil, err
		}
		p.PeriodStart = p.PeriodStart.UTC()
		p.TokensByBackend = map[string]int64{}
		idx[[2]string{p.TenantID, p.PeriodStart.Format(time.RFC3339Nano)}] = len(out)
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	brows, err := tx.Query(ctx, `SELECT tenant_id::text, period_start, backend, sum(tokens_in + tokens_out)
		FROM usage_events WHERE month = $1::date AND payer = 'tenant' GROUP BY 1, 2, 3`, month)
	if err != nil {
		return nil, err
	}
	defer brows.Close()
	for brows.Next() {
		var tenant, backend string
		var start time.Time
		var n int64
		if err := brows.Scan(&tenant, &start, &backend, &n); err != nil {
			return nil, err
		}
		if i, ok := idx[[2]string{tenant, start.UTC().Format(time.RFC3339Nano)}]; ok {
			out[i].TokensByBackend[backend] += n
		}
	}
	return out, brows.Err()
}

// TrialTenants returns the tenants with a trial period in the month.
func (TrialReportStore) TrialTenants(ctx context.Context, month time.Time) (map[string]bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT tenant_id::text FROM (`+latestTrialTotals+`) l`, month)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// SaveReport inserts the month's report once.
func (TrialReportStore) SaveReport(ctx context.Context, r domain.TrialReport) (bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return false, err
	}
	rows, err := json.Marshal(r.Rows)
	if err != nil {
		return false, err
	}
	th, err := json.Marshal(r.Thresholds)
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO trial_usage_reports (month, rows, thresholds, job_run_id)
		VALUES ($1::date, $2::jsonb, $3::jsonb, $4) ON CONFLICT (month) DO NOTHING`,
		r.Month+"-01", string(rows), string(th), r.JobRunID)
	return err == nil && tag.RowsAffected() == 1, err
}

// Report reads a month's report.
func (TrialReportStore) Report(ctx context.Context, month time.Time) (domain.TrialReport, error) {
	var r domain.TrialReport
	tx, err := txOf(ctx)
	if err != nil {
		return r, err
	}
	var m time.Time
	var rows, th string
	err = tx.QueryRow(ctx, `SELECT month, generated_at, rows::text, thresholds::text, job_run_id::text
		FROM trial_usage_reports WHERE month = $1::date`, month).Scan(&m, &r.GeneratedAt, &rows, &th, &r.JobRunID)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return r, domain.ErrReportMissing
	}
	if err != nil {
		return r, err
	}
	r.Month = m.Format("2006-01")
	if err := json.Unmarshal([]byte(rows), &r.Rows); err != nil {
		return r, err
	}
	return r, json.Unmarshal([]byte(th), &r.Thresholds)
}

// MaintenanceStore implements port.MaintenanceStore (sysPool).
type MaintenanceStore struct{}

var _ port.MaintenanceStore = MaintenanceStore{}

// EnsurePartitions calls usage_ensure_event_partitions (000001).
func (MaintenanceStore) EnsurePartitions(ctx context.Context, from time.Time, months int) (int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = tx.QueryRow(ctx, `SELECT public.usage_ensure_event_partitions($1::date, $2::int)`, from, months).Scan(&n)
	return n, err
}

// DropPartitionsBefore calls usage_drop_event_partitions (000005).
func (MaintenanceStore) DropPartitionsBefore(ctx context.Context, cutoff time.Time) (int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	// Dropping a partition locks usage_events ACCESS EXCLUSIVE; never queue
	// ingest behind it for long. A lock timeout fails the job, and the next
	// day's run retries.
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', '5s', true)`); err != nil {
		return 0, err
	}
	var n int
	err = tx.QueryRow(ctx, `SELECT public.usage_drop_event_partitions($1::date)`, cutoff).Scan(&n)
	return n, err
}

// DefaultPartitionRows counts rows that fell in usage_events_default.
func (MaintenanceStore) DefaultPartitionRows(ctx context.Context) (int64, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	var n int64
	err = tx.QueryRow(ctx, `SELECT count(*) FROM usage_events_default`).Scan(&n)
	return n, err
}

// PruneIdempotency deletes replay records older than retention.
func (MaintenanceStore) PruneIdempotency(ctx context.Context, retention time.Duration) (int64, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM idempotency_records WHERE created_at < now() - make_interval(secs => $1::float8)`,
		retention.Seconds())
	return tag.RowsAffected(), err
}

// PruneRenderApplies deletes finished apply rows older than retention. A
// `submitted` row is an apply still in flight (or one the worker will
// supersede) and is never deleted here.
func (MaintenanceStore) PruneRenderApplies(ctx context.Context, retention time.Duration) (int64, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM render_applies WHERE status <> 'submitted'
		AND submitted_at < now() - make_interval(secs => $1::float8)`, retention.Seconds())
	return tag.RowsAffected(), err
}

// staleMillis is StartRun's takeover age; nil (0) never takes over a
// running run.
func staleMillis(d time.Duration) *int64 {
	if d <= 0 {
		return nil
	}
	ms := d.Milliseconds()
	return &ms
}
