package postgres

import (
	"context"
	"errors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// QueryStore implements port.QueryStore. The tenant views and corrections
// run on the app pool with the tenant bound (RLS); SyncDrift on the sysPool.
type QueryStore struct{}

var _ port.QueryStore = QueryStore{}

// ViewInputs reads the open period's view inputs (UM-T1, UM-I1).
func (QueryStore) ViewInputs(ctx context.Context, tenantID string, now time.Time) (domain.UsageViewInputs, bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return domain.UsageViewInputs{}, false, err
	}
	in := domain.UsageViewInputs{TenantID: tenantID}
	ref, err := findPeriod(ctx, tx, tenantID, now)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return in, false, nil
	}
	if err != nil {
		return in, false, err
	}
	in.Period = ref.Period

	var version int64
	var limits []byte
	var plan, tier, trial *string
	err = tx.QueryRow(ctx, `SELECT entitlement_version, effective_limits::text, plan_code, trial_profile, model_tier
		FROM tenant_metering WHERE tenant_id = $1`, tenantID).Scan(&version, &limits, &plan, &trial, &tier)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return in, false, nil
	}
	if err != nil {
		return in, false, err
	}
	planCode := ""
	if plan != nil {
		planCode = *plan
	}
	if in.Limits, err = storedLimits(tenantID, version, limits, tier, trial, planCode); err != nil {
		return in, false, err
	}
	in.LimitKnown = version > 0

	rows, err := tx.Query(ctx, `SELECT resource::text, used_tenant, last_sampled_at FROM usage_counters
		WHERE tenant_id = $1 AND period_start = $2`, tenantID, ref.Period.Start)
	if err != nil {
		return in, false, err
	}
	for rows.Next() {
		var res string
		var used int64
		var sampled *time.Time
		if err := rows.Scan(&res, &used, &sampled); err != nil {
			rows.Close()
			return in, false, err
		}
		if domain.Resource(res) == domain.ResourceAPIRequests {
			in.UsedAPI, in.APISampledAt = used, sampled
		} else {
			in.UsedTokens = used
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return in, false, err
	}
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(tokens_reported), 0), coalesce(sum(tokens_covered) FILTER (WHERE status = 'recorded'), 0)
		FROM addon_settlements WHERE tenant_id = $1 AND period_start = $2`, tenantID, ref.Period.Start).Scan(&in.S, &in.Sc); err != nil {
		return in, false, err
	}
	err = tx.QueryRow(ctx, `SELECT
			(SELECT acked_version FROM limit_sync_state WHERE tenant_id = $1 AND target = 'gateway_tokens'),
			(SELECT acked_version FROM limit_sync_state WHERE tenant_id = $1 AND target = 'ingress_api')`, tenantID).
		Scan(&in.TokensAcked, &in.APIAcked)
	return in, true, err
}

// PeriodsOfMonth returns the tenant's periods whose month is month.
func (QueryStore) PeriodsOfMonth(ctx context.Context, tenantID string, month time.Time) ([]port.Period, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT period_start, period_end, kind::text, status::text FROM usage_periods
		WHERE tenant_id = $1 AND month = $2::date ORDER BY period_start`, tenantID, month)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.Period
	for rows.Next() {
		var p port.Period
		var kind, status string
		if err := rows.Scan(&p.Period.Start, &p.Period.End, &kind, &status); err != nil {
			return nil, err
		}
		p.Period.Start, p.Period.End = p.Period.Start.UTC(), p.Period.End.UTC()
		p.Period.Kind, p.Status = domain.PeriodKind(kind), domain.PeriodStatus(status)
		out = append(out, p)
	}
	return out, rows.Err()
}

// MonthView reads UM-O1's data.
func (s QueryStore) MonthView(ctx context.Context, tenantID string, month time.Time) (port.MonthView, error) {
	var v port.MonthView
	tx, err := txOf(ctx)
	if err != nil {
		return v, err
	}
	periods, err := s.PeriodsOfMonth(ctx, tenantID, month)
	if err != nil {
		return v, err
	}
	for _, p := range periods {
		mp := port.MonthPeriod{Period: p.Period, Status: p.Status}
		if mp.Counters, err = (SyncStore{}).Counters(ctx, tenantID, p.Period.Start); err != nil {
			return v, err
		}
		rows, err := tx.Query(ctx, `SELECT revision, tokens_total, tokens_platform, api_requests_total, addon_consumed, addon_capacity,
				corrections_total, ingest_complete, closed_at, limits::text
			FROM period_totals WHERE tenant_id = $1 AND period_start = $2 ORDER BY revision`, tenantID, p.Period.Start)
		if err != nil {
			return v, err
		}
		for rows.Next() {
			var t port.TotalsRow
			if err := rows.Scan(&t.Revision, &t.TokensTotal, &t.TokensPlatform, &t.APIRequestsTotal, &t.AddonConsumed,
				&t.AddonCapacity, &t.CorrectionsTotal, &t.IngestComplete, &t.ClosedAt, &t.Limits); err != nil {
				rows.Close()
				return v, err
			}
			mp.Totals = append(mp.Totals, t)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return v, err
		}
		v.Periods = append(v.Periods, mp)
	}
	srows, err := tx.Query(ctx, `SELECT s.period_start, s.seq, s.kind, s.request_id::text, s.tokens_reported, s.tokens_covered, s.status,
			s.attempts, s.last_error, s.recorded_at
		FROM addon_settlements s JOIN usage_periods p ON p.tenant_id = s.tenant_id AND p.period_start = s.period_start
		WHERE s.tenant_id = $1 AND p.month = $2::date ORDER BY s.period_start, s.seq`, tenantID, month)
	if err != nil {
		return v, err
	}
	for srows.Next() {
		var r port.SettlementRow
		if err := srows.Scan(&r.PeriodStart, &r.Seq, &r.Kind, &r.RequestID, &r.TokensReported, &r.TokensCovered, &r.Status,
			&r.Attempts, &r.LastError, &r.RecordedAt); err != nil {
			srows.Close()
			return v, err
		}
		v.Settlements = append(v.Settlements, r)
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return v, err
	}
	crows, err := tx.Query(ctx, `SELECT correction_id::text, period_start, resource::text, delta, reason, shortfall_ref::text,
			reconciliation_finding_id::text, operator_id::text, applied_revision
		FROM usage_corrections c WHERE tenant_id = $1
		  AND EXISTS (SELECT 1 FROM usage_periods p WHERE p.tenant_id = c.tenant_id AND p.period_start = c.period_start AND p.month = $2::date)
		ORDER BY created_at`, tenantID, month)
	if err != nil {
		return v, err
	}
	for crows.Next() {
		c := domain.Correction{TenantID: tenantID, Month: month}
		var res string
		if err := crows.Scan(&c.ID, &c.PeriodStart, &res, &c.Delta, &c.Reason, &c.ShortfallRef, &c.FindingID, &c.OperatorID, &c.AppliedRevision); err != nil {
			crows.Close()
			return v, err
		}
		c.Resource = domain.Resource(res)
		v.Corrections = append(v.Corrections, c)
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return v, err
	}
	v.Sync, err = scanDrift(tx.Query(ctx, driftSelect+` WHERE s.tenant_id = $1 ORDER BY s.target`, tenantID))
	return v, err
}

const driftSelect = `SELECT s.tenant_id::text, s.target::text, s.desired_version, s.acked_version, s.desired_at, s.frozen,
	s.attempts, s.last_error, s.mismatch_since FROM limit_sync_state s`

func scanDrift(rows pgcommon.Rows, err error) ([]port.DriftRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.DriftRow
	for rows.Next() {
		var d port.DriftRow
		if err := rows.Scan(&d.TenantID, &d.Target, &d.DesiredVersion, &d.AckedVersion, &d.DesiredAt, &d.Frozen,
			&d.Attempts, &d.LastError, &d.MismatchSince); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SyncDrift returns rows whose acknowledged version lags, worst first.
func (QueryStore) SyncDrift(ctx context.Context, limit int) ([]port.DriftRow, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	return scanDrift(tx.Query(ctx, driftSelect+`
		WHERE s.desired_version > coalesce(s.acked_version, 0) OR s.mismatch_since IS NOT NULL
		ORDER BY s.desired_version - coalesce(s.acked_version, 0) DESC, s.desired_at LIMIT $1`, limit))
}

// Correction reads one correction of the tenant.
func (QueryStore) Correction(ctx context.Context, tenantID, id string) (*domain.Correction, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	c := domain.Correction{ID: id, TenantID: tenantID}
	var res string
	err = tx.QueryRow(ctx, `SELECT period_start, resource::text, delta, applied_revision FROM usage_corrections
		WHERE correction_id = $1 AND tenant_id = $2`, id, tenantID).Scan(&c.PeriodStart, &res, &c.Delta, &c.AppliedRevision)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.Resource = domain.Resource(res)
	return &c, nil
}

// InsertCorrection appends a correction, or reports the existing row with
// the same id (a duplicate request).
func (QueryStore) InsertCorrection(ctx context.Context, c domain.Correction) (bool, *int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return false, nil, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO usage_corrections (correction_id, tenant_id, period_start, resource, delta, reason,
			shortfall_ref, reconciliation_finding_id, operator_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (correction_id) DO NOTHING`,
		c.ID, c.TenantID, c.PeriodStart, string(c.Resource), c.Delta, c.Reason, c.ShortfallRef, c.FindingID, c.OperatorID)
	if err != nil || tag.RowsAffected() == 1 {
		return err == nil, nil, err
	}
	var applied *int
	err = tx.QueryRow(ctx, `SELECT applied_revision FROM usage_corrections WHERE correction_id = $1 AND tenant_id = $2`,
		c.ID, c.TenantID).Scan(&applied)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return false, nil, domain.ErrInvalidCorrection // the id exists under another tenant
	}
	return false, applied, err
}
