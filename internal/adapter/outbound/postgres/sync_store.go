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

// SyncStore implements port.SyncStore for the worker, on the sysPool. It
// shares ingest's period and quota queries.
type SyncStore struct{ IngestStore }

var _ port.SyncStore = SyncStore{}

const nilTenant = "00000000-0000-0000-0000-000000000000"

// SyncRequests returns tenants whose request is at or before before.
func (SyncStore) SyncRequests(ctx context.Context, before time.Time, limit int) ([]string, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	return scanStrings(tx.Query(ctx, `SELECT tenant_id::text FROM tenant_metering
		WHERE sync_requested_at <= $1 ORDER BY sync_requested_at, tenant_id LIMIT $2`, before, limit))
}

// ClearSyncRequest clears a request made at or before upTo; a later one
// stays for the next pass.
func (SyncStore) ClearSyncRequest(ctx context.Context, tenantID string, upTo time.Time) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE tenant_metering SET sync_requested_at = NULL
		WHERE tenant_id = $1 AND sync_requested_at <= $2`, tenantID, upTo)
	return err
}

// DeferSyncRequest moves a pending request to until, never earlier.
func (SyncStore) DeferSyncRequest(ctx context.Context, tenantID string, until time.Time) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE tenant_metering SET sync_requested_at = greatest(sync_requested_at, $2)
		WHERE tenant_id = $1 AND sync_requested_at IS NOT NULL`, tenantID, domain.DBTime(until))
	return err
}

// RequestResync requests a sync for every tenant not offboarded whose row
// has not changed since before: every sync clears its request, which
// updates the row, so updated_at is the last sync at the latest (§8.4
// step 1).
func (SyncStore) RequestResync(ctx context.Context, before, now time.Time) (int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `UPDATE tenant_metering SET sync_requested_at = $2
		WHERE sync_requested_at IS NULL AND state <> 'offboarded' AND updated_at < $1`, before, domain.DBTime(now))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// LockTenantForSync locks the tenant row.
func (SyncStore) LockTenantForSync(ctx context.Context, tenantID string) (port.TenantSync, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return port.TenantSync{}, err
	}
	t := port.TenantSync{TenantID: tenantID}
	var state string
	err = tx.QueryRow(ctx, `SELECT state::text, entitlement_version FROM tenant_metering WHERE tenant_id = $1 FOR UPDATE`,
		tenantID).Scan(&state, &t.EntitlementVersion)
	if errors.Is(err, pgcommon.ErrNoRows) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	t.Exists, t.State = true, domain.MeteringState(state)
	return t, nil
}

// limitsJSON is the stored effective_limits object: the ENT-I1 limits this
// service reads, in ENT-I1's shape (§4.2.1, §18.1.1).
func limitsJSON(e domain.EffectiveLimits) ([]byte, error) {
	type val struct {
		Value        *int64 `json:"value"`
		AddonBalance *int64 `json:"addon_balance,omitempty"`
	}
	rps := e.APIRateRPS
	bal := e.AddonBalance
	tokens := val{Value: e.TokenQuota}
	if e.TokenQuota != nil {
		tokens.AddonBalance = &bal
	}
	return json.Marshal(map[string]val{
		"llm_token_quota_monthly":    tokens,
		"api_request_budget_monthly": {Value: e.APIBudget},
		"api_rate_limit_rps":         {Value: &rps},
	})
}

// JSON parameters are passed as text: the pool runs the simple protocol
// (PgBouncer mode), where a []byte is sent as bytea.

// SaveEffectiveLimits stores the ENT-I1 read; a lower version never
// overwrites a higher one (TM-1).
func (SyncStore) SaveEffectiveLimits(ctx context.Context, e domain.EffectiveLimits) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	limits, err := limitsJSON(e)
	if err != nil {
		return err
	}
	var tier *string
	if e.ModelTier != "" {
		tier = &e.ModelTier
	}
	var plan *string
	if e.PlanCode != "" {
		plan = &e.PlanCode
	}
	_, err = tx.Exec(ctx, `UPDATE tenant_metering SET entitlement_version = $2, plan_code = $3, is_trial = $4,
			trial_profile = $5, last_trial_profile = coalesce($5, last_trial_profile), model_tier = $6, effective_limits = $7::jsonb, addon_balance = $8,
			entitlements_read_at = now()
		WHERE tenant_id = $1 AND entitlement_version <= $2`,
		e.TenantID, e.Version, plan, e.TrialProfile != nil, e.TrialProfile, tier, string(limits), e.AddonBalance)
	return err
}

// OpenPeriod returns the period containing now, created like ingest does.
func (s SyncStore) OpenPeriod(ctx context.Context, tenantID string, now time.Time) (port.Period, error) {
	ref, err := s.PeriodFor(ctx, tenantID, now, now)
	if err != nil {
		return port.Period{}, err
	}
	return port.Period(ref), nil
}

// SaveDesired upserts a target's desired value (§8.4 step 3). A lower
// version is not written (USG-INV-7). An unchanged value keeps its
// desired_at, attempts and error, and a target that already holds it is
// acknowledged at the new version, so drift only measures values not yet
// confirmed.
func (SyncStore) SaveDesired(ctx context.Context, tenantID string, version int64, d domain.DesiredValue, frozen bool, now time.Time) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO limit_sync_state (tenant_id, target, desired_version, desired_value, desired_hash, desired_at, frozen)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7)
		ON CONFLICT (tenant_id, target) DO UPDATE SET
			desired_version = EXCLUDED.desired_version,
			desired_value   = EXCLUDED.desired_value,
			desired_hash    = EXCLUDED.desired_hash,
			desired_at      = CASE WHEN limit_sync_state.desired_hash = EXCLUDED.desired_hash
			                       THEN limit_sync_state.desired_at ELSE EXCLUDED.desired_at END,
			attempts        = CASE WHEN limit_sync_state.desired_hash = EXCLUDED.desired_hash
			                       THEN limit_sync_state.attempts ELSE 0 END,
			last_error      = CASE WHEN limit_sync_state.desired_hash = EXCLUDED.desired_hash
			                       THEN limit_sync_state.last_error END,
			acked_version   = CASE WHEN limit_sync_state.acked_hash = EXCLUDED.desired_hash
			                       THEN EXCLUDED.desired_version ELSE limit_sync_state.acked_version END,
			frozen          = EXCLUDED.frozen
		WHERE limit_sync_state.desired_version <= EXCLUDED.desired_version`,
		tenantID, string(d.Target), version, string(d.JSON()), d.Hash(), domain.DBTime(now), frozen)
	return err
}

// Counters returns the tenant's counters of one period.
func (SyncStore) Counters(ctx context.Context, tenantID string, periodStart time.Time) ([]port.CounterRow, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT resource::text, used_tenant, state::text, evaluated, evaluated_limit, restore_pending, restore_cause
		FROM usage_counters WHERE tenant_id = $1 AND period_start = $2 ORDER BY resource`, tenantID, periodStart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.CounterRow
	for rows.Next() {
		r := port.CounterRow{Key: port.CounterKey{TenantID: tenantID, PeriodStart: periodStart}}
		var resource, state string
		var cause *string
		if err := rows.Scan(&resource, &r.UsedTenant, &state, &r.State.Evaluated, &r.State.EvaluatedLimit, &r.State.RestorePending, &cause); err != nil {
			return nil, err
		}
		r.Key.Resource, r.State.State = domain.Resource(resource), domain.QuotaState(state)
		if cause != nil {
			r.State.RestoreCause = domain.RestoreCause(*cause)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const syncCols = `s.tenant_id::text, s.target::text, s.desired_version, s.desired_value, s.desired_hash, s.desired_at,
	s.acked_version, s.acked_hash, s.acked_at, s.observed_value, s.observed_at, s.mismatch_since, s.frozen, s.attempts`

func scanSyncRows(rows pgcommon.Rows, err error) ([]port.SyncRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.SyncRow
	for rows.Next() {
		var r port.SyncRow
		var target string
		var desired, observed []byte
		if err := rows.Scan(&r.TenantID, &target, &r.DesiredVersion, &desired, &r.DesiredHash, &r.DesiredAt,
			&r.AckedVersion, &r.AckedHash, &r.AckedAt, &observed, &r.ObservedAt, &r.MismatchSince, &r.Frozen, &r.Attempts); err != nil {
			return nil, err
		}
		r.Target = domain.RenderTarget(target)
		if r.Desired, err = domain.ParseDesiredValue(r.Target, desired); err != nil {
			return nil, err
		}
		if observed != nil {
			o, err := parseObserved(observed)
			if err != nil {
				return nil, err
			}
			r.Observed = &o
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func parseObserved(raw []byte) (domain.ObservedCeiling, error) {
	var w struct {
		Missing bool   `json:"missing"`
		Limit   *int64 `json:"limit"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return domain.ObservedCeiling{}, fmt.Errorf("observed_value: %w", err)
	}
	switch {
	case w.Missing:
		return domain.ObservedCeiling{Missing: true}, nil
	case w.Limit == nil:
		return domain.ObservedCeiling{Unlimited: true}, nil
	}
	return domain.ObservedCeiling{Value: *w.Limit}, nil
}

// PendingRenders returns unacknowledged, unfrozen rows of a rendered target
// for active tenants, oldest first (§8.4 step 4).
func (SyncStore) PendingRenders(ctx context.Context, target domain.RenderTarget, limit int) ([]port.SyncRow, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	return scanSyncRows(tx.Query(ctx, `SELECT `+syncCols+` FROM limit_sync_state s
		JOIN tenant_metering t ON t.tenant_id = s.tenant_id
		WHERE s.target = $1 AND NOT s.frozen AND t.state = 'active' AND s.acked_hash IS DISTINCT FROM s.desired_hash
		ORDER BY s.desired_at, s.tenant_id LIMIT $2`, string(target), limit))
}

func tenantsAndHashes(rows []port.SyncRow) ([]string, [][]byte) {
	ids, hashes := make([]string, len(rows)), make([][]byte, len(rows))
	for i, r := range rows {
		ids[i], hashes[i] = r.TenantID, r.DesiredHash
	}
	return ids, hashes
}

// StartApply records the apply and links its rows to it.
func (SyncStore) StartApply(ctx context.Context, applyID string, target domain.RenderTarget, rows []port.SyncRow) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO render_applies (apply_id, target, tenant_count, status) VALUES ($1, $2, $3, 'submitted')`,
		applyID, string(target), len(rows)); err != nil {
		return err
	}
	ids, _ := tenantsAndHashes(rows)
	_, err = tx.Exec(ctx, `UPDATE limit_sync_state SET applied_apply_id = $1 WHERE target = $2 AND tenant_id = ANY($3::uuid[])`,
		applyID, string(target), ids)
	return err
}

// SetApplyRevision stores the configuration API's revision.
func (SyncStore) SetApplyRevision(ctx context.Context, applyID, revision string) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE render_applies SET remote_revision = $2 WHERE apply_id = $1`, applyID, revision)
	return err
}

// AckApply acknowledges the apply and the rows that still hold the hash that
// was sent; a row whose desired value changed since stays pending.
func (SyncStore) AckApply(ctx context.Context, applyID string, rows []port.SyncRow, now time.Time) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	now = domain.DBTime(now)
	if _, err := tx.Exec(ctx, `UPDATE render_applies SET status = 'acknowledged', acknowledged_at = $2 WHERE apply_id = $1`,
		applyID, now); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	ids, hashes := tenantsAndHashes(rows)
	_, err = tx.Exec(ctx, `UPDATE limit_sync_state s SET acked_version = s.desired_version, acked_hash = s.desired_hash,
			acked_at = $3, attempts = 0, last_error = NULL
		FROM unnest($1::uuid[], $2::bytea[]) AS sent(tenant_id, hash)
		WHERE s.target = $4 AND s.tenant_id = sent.tenant_id AND s.desired_hash = sent.hash`,
		ids, hashes, now, string(rows[0].Target))
	return err
}

// FailApply records the failure and counts an attempt on the rows still
// holding the hash that was sent.
func (SyncStore) FailApply(ctx context.Context, applyID string, rows []port.SyncRow, cause string) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE render_applies SET status = 'failed', error = $2 WHERE apply_id = $1`, applyID, cause); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	ids, hashes := tenantsAndHashes(rows)
	_, err = tx.Exec(ctx, `UPDATE limit_sync_state s SET attempts = s.attempts + 1, last_error = $3
		FROM unnest($1::uuid[], $2::bytea[]) AS sent(tenant_id, hash)
		WHERE s.target = $4 AND s.tenant_id = sent.tenant_id AND s.desired_hash = sent.hash`,
		ids, hashes, cause, string(rows[0].Target))
	return err
}

// SupersedeOpenApplies marks every submitted apply superseded.
func (SyncStore) SupersedeOpenApplies(ctx context.Context) (int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `UPDATE render_applies SET status = 'superseded' WHERE status = 'submitted'`)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// CeilingRows returns gateway_tokens rows to read back (§8.4.1 step 1).
// Frozen rows (suspended) and tenants not active are not checked (step 5).
func (SyncStore) CeilingRows(ctx context.Context, tenants []string, unmatchedOnly bool, limit int) ([]port.SyncRow, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	return scanSyncRows(tx.Query(ctx, `SELECT `+syncCols+` FROM limit_sync_state s
		JOIN tenant_metering t ON t.tenant_id = s.tenant_id
		WHERE s.target = 'gateway_tokens' AND NOT s.frozen AND t.state = 'active'
		  AND ($1::uuid[] IS NULL OR s.tenant_id = ANY($1::uuid[]))
		  AND (NOT $2 OR s.acked_hash IS DISTINCT FROM s.desired_hash OR s.mismatch_since IS NOT NULL)
		ORDER BY s.observed_at NULLS FIRST, s.tenant_id LIMIT $3`, tenants, unmatchedOnly, limit))
}

// SaveCeilingCheck stores a read-back. A match acknowledges the desired
// value it was compared with (unless that changed meanwhile) and clears
// mismatch_since; a difference keeps the first time it was seen. Nothing is
// written outside this row (USG-INV-12).
func (SyncStore) SaveCeilingCheck(ctx context.Context, row port.SyncRow, observed domain.ObservedCeiling, matched bool, now time.Time) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	now = domain.DBTime(now)
	if matched {
		_, err = tx.Exec(ctx, `UPDATE limit_sync_state SET acked_version = desired_version, acked_hash = desired_hash,
				acked_at = $3, observed_value = $4::jsonb, observed_at = $3, mismatch_since = NULL
			WHERE tenant_id = $1 AND target = 'gateway_tokens' AND desired_hash = $2`,
			row.TenantID, row.DesiredHash, now, string(observed.JSON()))
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE limit_sync_state SET observed_value = $2::jsonb, observed_at = $3,
			mismatch_since = coalesce(mismatch_since, $3)
		WHERE tenant_id = $1 AND target = 'gateway_tokens'`, row.TenantID, string(observed.JSON()), now)
	return err
}

// RestoreCandidates returns restorable counters with what their restore
// depends on (§8.4 step 6): the resource's target row, the tenant's open
// period and its used.
func (SyncStore) RestoreCandidates(ctx context.Context, now time.Time, limit int) ([]port.RestoreCandidate, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT c.tenant_id::text, c.period_start, c.resource::text, coalesce(c.restore_cause, ''),
			c.restore_cause = 'window_reset' AND p.kind = 'monthly' AND t.converted_at IS NOT NULL AND p.period_end = t.converted_at,
			t.state <> 'active' OR t.sync_requested_at IS NOT NULL,
			CASE WHEN c.restore_cause = 'window_reset' THEN p.period_end END
		FROM usage_counters c
		JOIN usage_periods p ON p.tenant_id = c.tenant_id AND p.period_start = c.period_start
		JOIN tenant_metering t ON t.tenant_id = c.tenant_id
		WHERE c.restore_pending
		ORDER BY c.updated_at, c.tenant_id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	var out []port.RestoreCandidate
	for rows.Next() {
		var c port.RestoreCandidate
		var resource, cause string
		if err := rows.Scan(&c.Key.TenantID, &c.Key.PeriodStart, &resource, &cause, &c.Conversion, &c.TenantFrozen, &c.ResetAt); err != nil {
			rows.Close()
			return nil, err
		}
		c.Key.Resource, c.Cause = domain.Resource(resource), domain.RestoreCause(cause)
		if c.Cause == "" {
			c.Cause = domain.RestoreLimitRaised
		}
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		c := &out[i]
		target, err := scanSyncRows(tx.Query(ctx, `SELECT `+syncCols+` FROM limit_sync_state s
			WHERE s.tenant_id = $1 AND s.target = $2`, c.Key.TenantID, string(domain.TargetFor(c.Key.Resource))))
		if err != nil {
			return nil, err
		}
		if len(target) == 0 {
			c.TenantFrozen = true // nothing to admit against yet: held
		} else {
			c.Target = target[0]
			if c.Target.AckedVersion != nil {
				c.EntVersion = *c.Target.AckedVersion
			}
		}
		ref, err := findPeriod(ctx, tx, c.Key.TenantID, now)
		switch {
		case errors.Is(err, pgcommon.ErrNoRows):
			c.Current = port.Period{Period: domain.MonthlyPeriodFor(now), Status: domain.PeriodOpen}
		case err != nil:
			return nil, err
		default:
			c.Current = port.Period(ref)
			if err := tx.QueryRow(ctx, `SELECT coalesce(max(used_tenant), 0), max(last_sampled_at) FROM usage_counters
				WHERE tenant_id = $1 AND period_start = $2 AND resource = $3`,
				c.Key.TenantID, ref.Period.Start, string(c.Key.Resource)).Scan(&c.CurrentUsed, &c.CurrentSampledAt); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// CompleteRestore clears restore_pending and logs the restore. A counter no
// longer pending (re-evaluated meanwhile) reports false, and nothing is
// enqueued. Each restore opens a new episode of quota_event_log (migration
// 000008), so a limit that returns to an earlier value restores again.
func (SyncStore) CompleteRestore(ctx context.Context, c port.RestoreCandidate, limit *int64, eventID string) (bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `UPDATE usage_counters SET restore_pending = false, restore_cause = NULL
		WHERE tenant_id = $1 AND period_start = $2 AND resource = $3 AND restore_pending`,
		c.Key.TenantID, c.Key.PeriodStart, string(c.Key.Resource))
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	var logged int64 // 0 stands for unlimited: a restore's limit is always above used ≥ 0
	if limit != nil {
		logged = *limit
	}
	tag, err = tx.Exec(ctx, `INSERT INTO quota_event_log (tenant_id, period_start, resource, event_type, limit_value, used, cause, event_id, episode)
		VALUES ($1, $2, $3, 'TenantQuotaRestored', $4, $5, $6, $7, `+restoredCount+`) ON CONFLICT DO NOTHING`,
		c.Key.TenantID, c.Key.PeriodStart, string(c.Key.Resource), logged, c.CurrentUsed, string(c.Cause), eventID)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() != 1 {
		// The episode is the count of restores, and the counter row is locked, so a
		// second Restored cannot collide. If one does, fail the transaction: clearing
		// restore_pending without an event would leave the AI team's runs suspended.
		return false, fmt.Errorf("restore already logged for the episode (tenant %s, %s)", c.Key.TenantID, c.Key.Resource)
	}
	return true, nil
}

// RemovalRows returns rendered-target rows of offboarded or purged tenants.
func (SyncStore) RemovalRows(ctx context.Context, limit int) ([]port.SyncRow, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	return scanSyncRows(tx.Query(ctx, `SELECT `+syncCols+` FROM limit_sync_state s
		LEFT JOIN tenant_metering t ON t.tenant_id = s.tenant_id
		WHERE s.target <> 'gateway_tokens' AND (t.tenant_id IS NULL OR t.state = 'offboarded')
		ORDER BY s.tenant_id, s.target LIMIT $1`, limit))
}

// DeleteSyncRow deletes one row.
func (SyncStore) DeleteSyncRow(ctx context.Context, tenantID string, target domain.RenderTarget) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM limit_sync_state WHERE tenant_id = $1 AND target = $2`, tenantID, string(target))
	return err
}

// DropCheckRows deletes the read-back rows of offboarded or vanished
// tenants (§8.9: the read-back stops).
func (SyncStore) DropCheckRows(ctx context.Context) (int, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM limit_sync_state s WHERE s.target = 'gateway_tokens'
		AND NOT EXISTS (SELECT 1 FROM tenant_metering t WHERE t.tenant_id = s.tenant_id AND t.state <> 'offboarded')`)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// SampleTenants returns active tenants with a finite API budget, by id after
// after.
func (SyncStore) SampleTenants(ctx context.Context, after string, limit int) ([]port.SampleTenant, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	if after == "" {
		after = nilTenant
	}
	rows, err := tx.Query(ctx, `SELECT tenant_id::text, (effective_limits -> 'api_request_budget_monthly' ->> 'value')::bigint,
			coalesce(plan_code, ''), is_trial
		FROM tenant_metering
		WHERE state = 'active' AND tenant_id > $1::uuid
		  AND effective_limits -> 'api_request_budget_monthly' ->> 'value' IS NOT NULL
		ORDER BY tenant_id LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.SampleTenant
	for rows.Next() {
		var t port.SampleTenant
		if err := rows.Scan(&t.TenantID, &t.Budget, &t.Plan.PlanCode, &t.Plan.IsTrial); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetAPISample raises the API counter to sample, never lowering it (§8.2
// step 2). It reports whether the sample was below the stored value (a reset
// or a lost key, logged by the caller, never applied).
func (SyncStore) SetAPISample(ctx context.Context, key port.CounterKey, sample int64, now time.Time) (port.CounterRow, bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return port.CounterRow{}, false, err
	}
	row := port.CounterRow{Key: key}
	var state string
	var cause *string
	err = tx.QueryRow(ctx, `INSERT INTO usage_counters (tenant_id, period_start, resource, used_tenant, last_sampled_at)
		VALUES ($1, $2, 'api_requests', $3, $4)
		ON CONFLICT (tenant_id, period_start, resource) DO UPDATE SET
			used_tenant = greatest(usage_counters.used_tenant, EXCLUDED.used_tenant),
			last_sampled_at = EXCLUDED.last_sampled_at
		RETURNING used_tenant, state::text, evaluated, evaluated_limit, restore_pending, restore_cause`,
		key.TenantID, key.PeriodStart, sample, domain.DBTime(now)).
		Scan(&row.UsedTenant, &state, &row.State.Evaluated, &row.State.EvaluatedLimit, &row.State.RestorePending, &cause)
	if err != nil {
		return port.CounterRow{}, false, err
	}
	row.State.State = domain.QuotaState(state)
	if cause != nil {
		row.State.RestoreCause = domain.RestoreCause(*cause)
	}
	return row, sample < row.UsedTenant, nil
}

// Gauges reads the worker's gauge values (§11.2).
func (SyncStore) Gauges(ctx context.Context, now time.Time, overdueAfter time.Duration) (port.SyncGauges, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return port.SyncGauges{}, err
	}
	g := port.SyncGauges{
		VersionDrift:    map[domain.RenderTarget]int64{},
		CeilingMismatch: map[domain.MismatchKind]int{},
		RestoresHeld:    map[domain.Resource]int{},
	}
	for _, t := range []domain.RenderTarget{domain.TargetGatewayTokens, domain.TargetGatewayModelTier, domain.TargetIngressAPI} {
		g.VersionDrift[t] = 0
	}
	for _, k := range domain.MismatchKinds {
		g.CeilingMismatch[k] = 0
	}
	g.RestoresHeld[domain.ResourceLLMTokens], g.RestoresHeld[domain.ResourceAPIRequests] = 0, 0

	rows, err := tx.Query(ctx, `SELECT target::text, max(desired_version - coalesce(acked_version, 0))
		FROM limit_sync_state WHERE NOT frozen GROUP BY target`)
	if err != nil {
		return g, err
	}
	for rows.Next() {
		var t string
		var d int64
		if err := rows.Scan(&t, &d); err != nil {
			rows.Close()
			return g, err
		}
		g.VersionDrift[domain.RenderTarget(t)] = d
	}
	rows.Close()

	mm, err := scanSyncRows(tx.Query(ctx, `SELECT `+syncCols+` FROM limit_sync_state s
		JOIN tenant_metering t ON t.tenant_id = s.tenant_id
		WHERE s.target = 'gateway_tokens' AND s.mismatch_since IS NOT NULL AND NOT s.frozen AND t.state = 'active'`))
	if err != nil {
		return g, err
	}
	for _, r := range mm {
		if r.Observed == nil {
			continue
		}
		kind := domain.CompareCeiling(r.Desired.Limit, *r.Observed)
		if kind == domain.CeilingMatch {
			continue
		}
		g.CeilingMismatch[kind]++
		if kind == domain.CeilingMissing && r.MismatchSince != nil {
			if age := now.Sub(*r.MismatchSince); age > g.MissingMaxAge {
				g.MissingMaxAge = age
			}
		}
	}

	rows, err = tx.Query(ctx, `SELECT resource::text, count(*) FROM usage_counters WHERE restore_pending GROUP BY resource`)
	if err != nil {
		return g, err
	}
	for rows.Next() {
		var r string
		var n int
		if err := rows.Scan(&r, &n); err != nil {
			rows.Close()
			return g, err
		}
		g.RestoresHeld[domain.Resource(r)] = n
	}
	rows.Close()

	var oldest *time.Time
	if err := tx.QueryRow(ctx, `SELECT count(*), min(sync_requested_at) FROM tenant_metering WHERE sync_requested_at IS NOT NULL`).
		Scan(&g.PendingSyncs, &oldest); err != nil {
		return g, err
	}
	if oldest != nil {
		g.OldestSyncRequest = now.Sub(*oldest)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM usage_periods
		WHERE status <> 'closed' AND period_end <= $1`, now.Add(-overdueAfter)).Scan(&g.PeriodsOverdue); err != nil {
		return g, err
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM usage_events_default`).Scan(&g.DefaultPartitionRows); err != nil {
		return g, err
	}
	var oldestPending *time.Time
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status = 'failed'), min(created_at) FILTER (WHERE status = 'pending')
		FROM addon_settlements WHERE status <> 'recorded'`).Scan(&g.SettlementsFailed, &oldestPending); err != nil {
		return g, err
	}
	if oldestPending != nil {
		g.SettlementPendingMaxAge = max(0, now.Sub(*oldestPending))
	}
	return g, nil
}

func scanStrings(rows pgcommon.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
