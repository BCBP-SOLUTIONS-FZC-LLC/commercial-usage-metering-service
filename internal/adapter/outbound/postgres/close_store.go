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

// CloseStore implements port.CloseStore and port.SettlementStore. The close
// jobs run it on the sysPool; UM-I2 runs its settlement and snapshot
// methods on the app pool with the tenant bound (RLS admits that tenant).
type CloseStore struct {
	// LateWindow is LATE_RECORD_REVISION_WINDOW: a snapshot counts only the
	// late records ingested before period_end + LateWindow. Later ones are
	// beyond the window, left to reconciliation (§9.4), so an operator
	// correction's re-close of an old period does not fold them in. Zero:
	// no bound.
	LateWindow time.Duration
}

var (
	_ port.CloseStore      = CloseStore{}
	_ port.SettlementStore = CloseStore{}
)

// MarkClosing is §8.6 step 1.
func (CloseStore) MarkClosing(ctx context.Context, now time.Time, runID string) (int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	a, err := tx.Exec(ctx, `UPDATE usage_periods SET status = 'closing', close_run_id = $2
		WHERE status = 'open' AND period_end <= $1`, now, runID)
	if err != nil {
		return 0, err
	}
	b, err := tx.Exec(ctx, `UPDATE usage_periods SET close_run_id = $1 WHERE status = 'closing' AND close_run_id IS NULL`, runID)
	if err != nil {
		return 0, err
	}
	return int(a.RowsAffected() + b.RowsAffected()), nil
}

// ClosingPeriods returns closing periods ended at or before before.
func (CloseStore) ClosingPeriods(ctx context.Context, before time.Time, after port.PeriodKey, limit int) ([]port.PeriodKey, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	if after.TenantID == "" {
		after.TenantID = nilTenant
	}
	return scanKeys(tx.Query(ctx, `SELECT tenant_id::text, period_start FROM usage_periods
		WHERE status = 'closing' AND period_end <= $1 AND (tenant_id, period_start) > ($2::uuid, $3::timestamptz)
		ORDER BY tenant_id, period_start LIMIT $4`, before, after.TenantID, after.PeriodStart, limit))
}

func scanKeys(rows pgcommon.Rows, err error) ([]port.PeriodKey, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.PeriodKey
	for rows.Next() {
		var k port.PeriodKey
		if err := rows.Scan(&k.TenantID, &k.PeriodStart); err != nil {
			return nil, err
		}
		k.PeriodStart = k.PeriodStart.UTC()
		out = append(out, k)
	}
	return out, rows.Err()
}

// LockTenant takes pg_advisory_xact_lock(hashtext('usage:' || tenant)), so a
// close, a UM-I2 settlement and a re-close of one tenant never compute N from
// the same S (§9.1).
func (CloseStore) LockTenant(ctx context.Context, tenantID string) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('usage:' || $1::text))`, tenantID)
	return err
}

// storedLimits decodes tenant_metering.effective_limits (limitsJSON's shape).
func storedLimits(tenantID string, version int64, raw []byte, tier *string, trial *string, plan string) (domain.EffectiveLimits, error) {
	e := domain.EffectiveLimits{TenantID: tenantID, Version: version, State: domain.EntitlementActive, PlanCode: plan, TrialProfile: trial}
	if tier != nil {
		e.ModelTier = *tier
	}
	if raw == nil {
		return e, nil
	}
	var w map[string]struct {
		Value        *int64 `json:"value"`
		AddonBalance *int64 `json:"addon_balance"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return e, fmt.Errorf("effective_limits: %w", err)
	}
	t := w["llm_token_quota_monthly"]
	e.TokenQuota = t.Value
	if t.AddonBalance != nil {
		e.AddonBalance = *t.AddonBalance
	}
	e.APIBudget = w["api_request_budget_monthly"].Value
	if r := w["api_rate_limit_rps"].Value; r != nil {
		e.APIRateRPS = *r
	}
	return e, nil
}

// Snapshot reads a period and every close input, locking the period and its
// counters so no increment lands between reading and closing. S counts every
// settlement, failed ones too: a failed amount was reported and waits for the
// operator's re-drive with its own request_id (§20.4), so it is never
// reported again under a new one (USG-INV-8, B-44).
func (cs CloseStore) Snapshot(ctx context.Context, key port.PeriodKey) (port.CloseSnapshot, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return port.CloseSnapshot{}, err
	}
	var s port.CloseSnapshot
	var kind, status string
	err = tx.QueryRow(ctx, `SELECT period_start, period_end, kind::text, status::text, close_revision, close_run_id::text
		FROM usage_periods WHERE tenant_id = $1 AND period_start = $2 FOR UPDATE`, key.TenantID, key.PeriodStart).
		Scan(&s.Period.Start, &s.Period.End, &kind, &status, &s.Revision, &s.RunID)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	s.Found = true
	s.Period.Start, s.Period.End, s.Period.Kind = s.Period.Start.UTC(), s.Period.End.UTC(), domain.PeriodKind(kind)
	s.Status = domain.PeriodStatus(status)
	in := &s.Inputs
	in.TenantID, in.Period = key.TenantID, s.Period

	rows, err := tx.Query(ctx, `SELECT resource::text, used_tenant, used_platform FROM usage_counters
		WHERE tenant_id = $1 AND period_start = $2 ORDER BY resource FOR UPDATE`, key.TenantID, key.PeriodStart)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var res string
		var used, platform int64
		if err := rows.Scan(&res, &used, &platform); err != nil {
			rows.Close()
			return s, err
		}
		if domain.Resource(res) == domain.ResourceAPIRequests {
			in.APIRequests = used
		} else {
			in.UsedTenant, in.UsedPlatform = used, platform
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(tokens_in + tokens_out), 0) FROM usage_events
		WHERE tenant_id = $1 AND period_start = $2 AND late AND payer = 'tenant'
		  AND ($4::float8 = 0 OR ingested_at < $3::timestamptz + make_interval(secs => $4::float8))`,
		key.TenantID, key.PeriodStart, s.Period.End, cs.LateWindow.Seconds()).
		Scan(&in.LateTokens); err != nil {
		return s, err
	}
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(delta) FILTER (WHERE resource = 'llm_tokens'), 0),
			coalesce(sum(delta) FILTER (WHERE resource = 'api_requests'), 0)
		FROM usage_corrections WHERE tenant_id = $1 AND period_start = $2`, key.TenantID, key.PeriodStart).
		Scan(&in.Corrections, &in.APICorrections); err != nil {
		return s, err
	}
	var version int64
	var limits []byte
	var plan, tier, trial, lastTrial *string
	var convertedAt *time.Time
	var currentTrial bool
	err = tx.QueryRow(ctx, `SELECT entitlement_version, effective_limits::text, plan_code, is_trial, trial_profile, model_tier,
			entitlements_read_at, converted_at, last_trial_profile
		FROM tenant_metering WHERE tenant_id = $1`, key.TenantID).
		Scan(&version, &limits, &plan, &currentTrial, &trial, &tier, &s.ReadAt, &convertedAt, &lastTrial)
	if err != nil && !errors.Is(err, pgcommon.ErrNoRows) {
		return s, err
	}
	// B-63: the conversion moment fixes whether this period was trial.
	if in.IsTrial = domain.PeriodIsTrial(s.Period, convertedAt, currentTrial); in.IsTrial {
		in.TrialProfile = trial
		if in.TrialProfile == nil {
			in.TrialProfile = lastTrial
		}
	}
	if plan != nil {
		in.PlanCode = *plan
	}
	if version > 0 {
		if in.Limits, err = storedLimits(key.TenantID, version, limits, tier, trial, in.PlanCode); err != nil {
			return s, err
		}
		in.LimitKnown = true
	}
	if err := tx.QueryRow(ctx, `SELECT
			coalesce(sum(tokens_reported), 0),
			coalesce(sum(tokens_covered) FILTER (WHERE status = 'recorded'), 0),
			coalesce(sum(tokens_reported) FILTER (WHERE kind = 'pack_expiry'), 0),
			coalesce(max(seq), 0)
		FROM addon_settlements WHERE tenant_id = $1 AND period_start = $2`, key.TenantID, key.PeriodStart).
		Scan(&in.S, &in.Sc, &in.SettledMid, &s.NextSeq); err != nil {
		return s, err
	}
	s.NextSeq++
	var total, lastLate int64
	var base *int64
	var lastLimits []byte
	err = tx.QueryRow(ctx, `SELECT tokens_total, base_token_quota, addon_capacity, limits::text, late_tokens FROM period_totals
		WHERE tenant_id = $1 AND period_start = $2 ORDER BY revision DESC LIMIT 1`, key.TenantID, key.PeriodStart).
		Scan(&total, &base, &in.CapacityAtClose, &lastLimits, &lastLate)
	switch {
	case errors.Is(err, pgcommon.ErrNoRows):
	case err != nil:
		return s, err
	default:
		var l domain.ClosedLimits
		if err := json.Unmarshal(lastLimits, &l); err != nil {
			return s, fmt.Errorf("period_totals.limits: %w", err)
		}
		s.LastTotal, in.BaseAtClose, in.LimitsAtClose = &total, base, &l
		// B-62: raw rows only ever leave usage_events when a partition is
		// dropped, and the late window freezes the sum, so a smaller sum
		// means the rows are gone: keep what the last revision included.
		in.LateTokens = max(in.LateTokens, lastLate)
	}
	return s, nil
}

// SaveTotals inserts the revision, marks the corrections it includes, and
// closes the period at that revision (PT-1: insert-only).
func (CloseStore) SaveTotals(ctx context.Context, t domain.PeriodTotals) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	limits, err := json.Marshal(t.Limits)
	if err != nil {
		return err
	}
	var plan *string
	if t.PlanCode != "" {
		plan = &t.PlanCode
	}
	if _, err := tx.Exec(ctx, `INSERT INTO period_totals (tenant_id, period_start, revision, period_end, kind, plan_code, is_trial,
			tokens_total, tokens_platform, api_requests_total, base_token_quota, addon_capacity, addon_consumed, addon_settled_mid,
			limits, entitlement_version, corrections_total, ingest_complete, close_run_id, late_tokens, trial_profile)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::jsonb, $16, $17, $18, $19, $20, $21)`,
		t.TenantID, t.Period.Start, t.Revision, t.Period.End, string(t.Period.Kind), plan, t.IsTrial,
		t.TokensTotal, t.TokensPlatform, t.APIRequestsTotal, t.BaseTokenQuota, t.AddonCapacity, t.AddonConsumed, t.AddonSettledMid,
		string(limits), t.EntitlementVersion, t.CorrectionsTotal, t.IngestComplete, t.RunID, max(0, t.LateTokens), t.TrialProfile); err != nil {
		return fmt.Errorf("insert period_totals: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE usage_corrections SET applied_revision = $3
		WHERE tenant_id = $1 AND period_start = $2 AND applied_revision IS NULL`, t.TenantID, t.Period.Start, t.Revision); err != nil {
		return err
	}
	// closed_at is the database clock, as usage_events.ingested_at is.
	_, err = tx.Exec(ctx, `UPDATE usage_periods SET status = 'closed', close_revision = $3, closed_at = now(), close_run_id = $4
		WHERE tenant_id = $1 AND period_start = $2`, t.TenantID, t.Period.Start, t.Revision, t.RunID)
	return err
}

// InsertSettlement writes a pending settlement.
func (CloseStore) InsertSettlement(ctx context.Context, s port.Settlement) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO addon_settlements (tenant_id, period_start, seq, kind, request_id, tokens_reported)
		VALUES ($1, $2, $3, $4, $5, $6)`, s.TenantID, s.PeriodStart, s.Seq, string(s.Kind), s.RequestID, s.Tokens)
	return err
}

// ArmWindowReset is §8.6 step 6's precondition.
func (CloseStore) ArmWindowReset(ctx context.Context, key port.PeriodKey) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE usage_counters SET restore_pending = true, restore_cause = 'window_reset'
		WHERE tenant_id = $1 AND period_start = $2 AND state = 'exceeded'`, key.TenantID, key.PeriodStart)
	return err
}

// SetFinalSample raises the period's API counter (never lowers it, §8.2).
func (CloseStore) SetFinalSample(ctx context.Context, key port.PeriodKey, sample int64, at time.Time) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO usage_counters (tenant_id, period_start, resource, used_tenant, last_sampled_at)
		VALUES ($1, $2, 'api_requests', $3, $4)
		ON CONFLICT (tenant_id, period_start, resource) DO UPDATE SET
			used_tenant = greatest(usage_counters.used_tenant, EXCLUDED.used_tenant), last_sampled_at = EXCLUDED.last_sampled_at`,
		key.TenantID, key.PeriodStart, sample, domain.DBTime(at))
	return err
}

// ActiveTenants returns active tenants after after.
func (CloseStore) ActiveTenants(ctx context.Context, after string, limit int) ([]string, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	if after == "" {
		after = nilTenant
	}
	return scanStrings(tx.Query(ctx, `SELECT tenant_id::text FROM tenant_metering
		WHERE state = 'active' AND tenant_id > $1::uuid ORDER BY tenant_id LIMIT $2`, after, limit))
}

// RequestSyncAll requests a sync of every tenant not offboarded.
func (CloseStore) RequestSyncAll(ctx context.Context, at time.Time) (int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `UPDATE tenant_metering SET sync_requested_at = greatest(sync_requested_at, $1)
		WHERE state <> 'offboarded'`, domain.DBTime(at))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// notInRevision: the period's current total (used + late + corrections,
// never below 0) differs from its latest revision's. Exact, so a late record
// committed during a re-close is caught by the next run.
const notInRevision = `(SELECT t.tokens_total FROM period_totals t
		WHERE t.tenant_id = p.tenant_id AND t.period_start = p.period_start ORDER BY t.revision DESC LIMIT 1)
	<> greatest(0,
		coalesce((SELECT u.used_tenant FROM usage_counters u
			WHERE u.tenant_id = p.tenant_id AND u.period_start = p.period_start AND u.resource = 'llm_tokens'), 0)
		+ coalesce((SELECT sum(e.tokens_in + e.tokens_out) FROM usage_events e
			WHERE e.tenant_id = p.tenant_id AND e.period_start = p.period_start AND e.late AND e.payer = 'tenant'), 0)
		+ coalesce((SELECT sum(k.delta) FROM usage_corrections k
			WHERE k.tenant_id = p.tenant_id AND k.period_start = p.period_start AND k.resource = 'llm_tokens'), 0))`

// RecloseCandidates returns closed periods, ended after since, whose total
// moved since their latest revision (late records, corrections).
func (CloseStore) RecloseCandidates(ctx context.Context, since time.Time, limit int) ([]port.PeriodKey, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	return scanKeys(tx.Query(ctx, `SELECT p.tenant_id::text, p.period_start FROM usage_periods p
		WHERE p.status = 'closed' AND p.period_end > $1 AND `+notInRevision+`
		ORDER BY p.tenant_id, p.period_start LIMIT $2`, since, limit))
}

// LateBeyondWindow counts late tenant records left out for good (§9.4): of
// periods outside the window, ingested after the last revision and after
// the look-back (the database clock, as ingested_at): the previous daily run,
// so each is counted once.
func (CloseStore) LateBeyondWindow(ctx context.Context, since time.Time, lookback time.Duration) (int64, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	var n int64
	err = tx.QueryRow(ctx, `SELECT count(*) FROM usage_periods p JOIN usage_events e
		ON e.tenant_id = p.tenant_id AND e.period_start = p.period_start
		WHERE p.status = 'closed' AND p.period_end <= $1 AND e.late AND e.ingested_at > p.closed_at
		  AND e.ingested_at > now() - make_interval(secs => $2)`, since, lookback.Seconds()).Scan(&n)
	return n, err
}

// HasUnclosedEnded reports an ended period that is not closed yet.
func (CloseStore) HasUnclosedEnded(ctx context.Context, tenantID string, now time.Time) (bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return false, err
	}
	var ok bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM usage_periods
		WHERE tenant_id = $1 AND status <> 'closed' AND period_end <= $2)`, tenantID, now).Scan(&ok)
	return ok, err
}

// PendingSettlements returns pending settlements, oldest first.
func (CloseStore) PendingSettlements(ctx context.Context, tenantID string, limit int) ([]port.Settlement, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	var tenant *string
	if tenantID != "" {
		tenant = &tenantID
	}
	rows, err := tx.Query(ctx, `SELECT tenant_id::text, period_start, seq, kind, request_id::text, tokens_reported
		FROM addon_settlements WHERE status = 'pending' AND ($1::uuid IS NULL OR tenant_id = $1::uuid)
		ORDER BY created_at, request_id LIMIT $2`, tenant, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.Settlement
	for rows.Next() {
		var s port.Settlement
		var kind string
		if err := rows.Scan(&s.TenantID, &s.PeriodStart, &s.Seq, &kind, &s.RequestID, &s.Tokens); err != nil {
			return nil, err
		}
		s.Kind, s.PeriodStart = domain.SettlementKind(kind), s.PeriodStart.UTC()
		out = append(out, s)
	}
	return out, rows.Err()
}

// RecordSettlement stores ENT-I3's 201.
func (CloseStore) RecordSettlement(ctx context.Context, s port.Settlement, r domain.DrawdownResult) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	resp, err := json.Marshal(map[string]any{"drawdown_id": r.DrawdownID, "tokens_consumed": r.TokensCovered, "recorded_at": r.RecordedAt})
	if err != nil {
		return err
	}
	// 'failed' is accepted too: an operator may have marked the row failed
	// while the call was in flight. Entitlements recorded the drawdown, so the
	// row must say so, or tokens_covered stays unset and the expected ceiling
	// (V + Sc) is understated.
	tag, err := tx.Exec(ctx, `UPDATE addon_settlements SET status = 'recorded', tokens_covered = $2, response = $3::jsonb,
			recorded_at = now(), attempts = attempts + 1, last_error = NULL
		WHERE request_id = $1 AND status IN ('pending', 'failed')`, s.RequestID, r.TokensCovered, string(resp))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		// Already recorded (a retry that raced): fine. Anything else is a lost update.
		var status string
		if err := tx.QueryRow(ctx, `SELECT status::text FROM addon_settlements WHERE request_id = $1`, s.RequestID).Scan(&status); err != nil {
			return fmt.Errorf("settlement %s not found to record: %w", s.RequestID, err)
		}
		if status != "recorded" {
			return fmt.Errorf("settlement %s is %s, not recordable", s.RequestID, status)
		}
		return nil
	}
	// A recorded drawdown changes what Entitlements publishes (V and the
	// ceiling V + Sc): ask the worker to re-read ENT-I1 now instead of waiting
	// for the event or the next resync, so the expected ceiling is not stale.
	_, err = tx.Exec(ctx, `UPDATE tenant_metering SET sync_requested_at = greatest(coalesce(sync_requested_at, '-infinity'), now())
		WHERE tenant_id = $1`, s.TenantID)
	return err
}

// FailSettlement counts a failed attempt; final makes it failed.
func (CloseStore) FailSettlement(ctx context.Context, s port.Settlement, cause string, final bool) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE addon_settlements SET attempts = attempts + 1, last_error = $2,
			status = CASE WHEN $3 THEN 'failed' ELSE status END
		WHERE request_id = $1 AND status = 'pending'`, s.RequestID, cause, final)
	return err
}

// IngestProgressStore implements port.IngestProgress (B-31).
type IngestProgressStore struct{}

var _ port.IngestProgress = IngestProgressStore{}

// RecordProgress upserts one consumer's lag.
func (IngestProgressStore) RecordProgress(ctx context.Context, consumer string, lag time.Duration, at time.Time) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO ingest_progress (consumer, polled_at, lag_seconds) VALUES ($1, $2, $3)
		ON CONFLICT (consumer) DO UPDATE SET polled_at = EXCLUDED.polled_at, lag_seconds = EXCLUDED.lag_seconds`,
		consumer, domain.DBTime(at), max(0, lag.Seconds()))
	return err
}

// IngestLag is the largest recent lag.
func (IngestProgressStore) IngestLag(ctx context.Context, staleAfter time.Time) (time.Duration, bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, false, err
	}
	var lag *float64
	if err := tx.QueryRow(ctx, `SELECT max(lag_seconds) FROM ingest_progress WHERE polled_at >= $1`, staleAfter).Scan(&lag); err != nil {
		return 0, false, err
	}
	if lag == nil {
		return 0, false, nil
	}
	return time.Duration(*lag * float64(time.Second)), true, nil
}

// IdempotencyStore implements port.IdempotencyStore (§5.1).
type IdempotencyStore struct{}

var _ port.IdempotencyStore = IdempotencyStore{}

// Lookup returns a response stored in the last 24 h.
func (IdempotencyStore) Lookup(ctx context.Context, key string) ([]byte, int, []byte, bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, 0, nil, false, err
	}
	var hash []byte
	var status int
	var body string
	err = tx.QueryRow(ctx, `SELECT request_hash, status_code, response::text FROM idempotency_records
		WHERE key = $1 AND created_at > now() - interval '24 hours'`, key).Scan(&hash, &status, &body)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return nil, 0, nil, false, nil
	}
	if err != nil {
		return nil, 0, nil, false, err
	}
	return hash, status, []byte(body), true, nil
}

// Save stores a response; the first save of a key wins.
func (IdempotencyStore) Save(ctx context.Context, key string, hash []byte, status int, body []byte) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO idempotency_records (key, request_hash, status_code, response) VALUES ($1, $2, $3, $4::jsonb)
		ON CONFLICT (key) DO NOTHING`, key, hash, status, string(body))
	return err
}
