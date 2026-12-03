package postgres

import (
	"context"
	"errors"
	"fmt"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// IngestStore implements port.IngestStore on the usage_system pool: ingest
// spans tenants (LLD §4.3). Every method runs in the transaction in ctx.
type IngestStore struct{}

var _ port.IngestStore = IngestStore{}

// PurgedTenants returns the tenants with a purge tombstone (§15.2).
func (IngestStore) PurgedTenants(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT tenant_id::text FROM purged_tenants WHERE tenant_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// EnsureTenants creates missing tenant_metering rows (first usage, §4.2.1).
func (IngestStore) EnsureTenants(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO tenant_metering (tenant_id)
		SELECT unnest($1::uuid[]) ORDER BY 1 ON CONFLICT (tenant_id) DO NOTHING`, ids)
	return err
}

// TenantContexts reads state, plan and token quota (the last ENT-I1 read;
// entitlement_version 0 means never read, so the limit is unknown).
func (IngestStore) TenantContexts(ctx context.Context, ids []string) (map[string]port.TenantContext, error) {
	out := map[string]port.TenantContext{}
	if len(ids) == 0 {
		return out, nil
	}
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT tenant_id::text, state::text, coalesce(plan_code, ''), is_trial,
			entitlement_version > 0,
			(effective_limits -> 'llm_token_quota_monthly' ->> 'value')::bigint
		FROM tenant_metering WHERE tenant_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, state string
		var tc port.TenantContext
		if err := rows.Scan(&id, &state, &tc.Plan.PlanCode, &tc.Plan.IsTrial, &tc.LimitKnown, &tc.TokenQuota); err != nil {
			return nil, err
		}
		tc.State = domain.MeteringState(state)
		out[id] = tc
	}
	return out, rows.Err()
}

// PeriodFor returns the period of tenantID containing at, creating the
// calendar-month period on demand (§8.1 step 1).
//
// A created period never overlaps another (UP-1): it ends where a later
// period of the same month starts (a conversion split, §8.8). It is open
// only if it has not ended; an ended one is created closing, for the
// period-close catch-up. Before an open period is created, an open period of
// the tenant that has ended is moved to closing: at a month boundary ingest
// can open the new month before the close job has run (§8.6 step 1).
func (IngestStore) PeriodFor(ctx context.Context, tenantID string, at, now time.Time) (port.PeriodRef, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return port.PeriodRef{}, err
	}
	ref, err := findPeriodShared(ctx, tx, tenantID, at)
	if err == nil || !errors.Is(err, pgcommon.ErrNoRows) {
		return ref, err
	}

	month := domain.MonthlyPeriodFor(at)
	end := month.End
	var nextStart *time.Time
	if err := tx.QueryRow(ctx, `SELECT min(period_start) FROM usage_periods
		WHERE tenant_id = $1 AND period_start > $2 AND period_start < $3`, tenantID, at, month.End).Scan(&nextStart); err != nil {
		return port.PeriodRef{}, err
	}
	if nextStart != nil {
		end = *nextStart
	}
	start := month.Start
	var prevEnd *time.Time
	if err := tx.QueryRow(ctx, `SELECT max(period_end) FROM usage_periods
		WHERE tenant_id = $1 AND period_end <= $2 AND period_end > $3`, tenantID, at, month.Start).Scan(&prevEnd); err != nil {
		return port.PeriodRef{}, err
	}
	if prevEnd != nil {
		start = *prevEnd
	}

	status := domain.PeriodOpen
	if !end.After(now) {
		status = domain.PeriodClosing
	} else if _, err := tx.Exec(ctx, `UPDATE usage_periods SET status = 'closing'
		WHERE tenant_id = $1 AND status = 'open' AND period_end <= $2`, tenantID, start); err != nil {
		return port.PeriodRef{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO usage_periods (tenant_id, period_start, period_end, month, kind, status)
		VALUES ($1, $2, $3, $4, 'monthly', $5) ON CONFLICT (tenant_id, period_start) DO NOTHING`,
		tenantID, start, end, month.Start, string(status)); err != nil {
		return port.PeriodRef{}, fmt.Errorf("create period: %w", err)
	}
	return findPeriodShared(ctx, tx, tenantID, at)
}

// findPeriodShared is findPeriod for the ingest path: it takes the period row
// FOR SHARE, so a close in flight (which holds it FOR UPDATE, close_store
// Snapshot) finishes first and ingest re-reads the committed status. Without
// it, ingest could read `closing`, store the record on time, and increment a
// counter after the close committed: the tokens would be in no period_totals
// revision and never marked late. Lock order stays period then counters on
// both sides. Concurrent ingests share the lock.
func findPeriodShared(ctx context.Context, tx pgcommon.Tx, tenantID string, at time.Time) (port.PeriodRef, error) {
	// Never wait unboundedly behind a close or another locker: after 5 s the
	// statement fails (55P03) and the batch is re-run (retryableBatchError)
	// instead of stalling the consumer. Transaction-local, so it also bounds
	// the counter updates that follow.
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', '5s', true)`); err != nil {
		return port.PeriodRef{}, err
	}
	return scanPeriod(tx.QueryRow(ctx, `SELECT period_start, period_end, kind::text, status::text FROM usage_periods
		WHERE tenant_id = $1 AND period_start <= $2 AND period_end > $2 FOR SHARE`, tenantID, at))
}

func findPeriod(ctx context.Context, tx pgcommon.Tx, tenantID string, at time.Time) (port.PeriodRef, error) {
	return scanPeriod(tx.QueryRow(ctx, `SELECT period_start, period_end, kind::text, status::text FROM usage_periods
		WHERE tenant_id = $1 AND period_start <= $2 AND period_end > $2`, tenantID, at))
}

func scanPeriod(row pgcommon.Row) (port.PeriodRef, error) {
	var ref port.PeriodRef
	var kind, status string
	if err := row.Scan(&ref.Period.Start, &ref.Period.End, &kind, &status); err != nil {
		return port.PeriodRef{}, err
	}
	ref.Period.Start, ref.Period.End = ref.Period.Start.UTC(), ref.Period.End.UTC()
	ref.Period.Kind, ref.Status = domain.PeriodKind(kind), domain.PeriodStatus(status)
	return ref, nil
}

// InsertEvents inserts rows, insert-or-nothing on (month, call_id) (UE-1),
// and returns the call ids actually inserted.
func (IngestStore) InsertEvents(ctx context.Context, rows []port.EventRow) (map[string]bool, error) {
	out := map[string]bool{}
	if len(rows) == 0 {
		return out, nil
	}
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	n := len(rows)
	var (
		months, starts, occurred  = make([]time.Time, n), make([]time.Time, n), make([]time.Time, n)
		calls, tenants, payers    = make([]string, n), make([]string, n), make([]string, n)
		tasks, profiles, backends = make([]string, n), make([]string, n), make([]string, n)
		caps, corrs, residencies  = make([]*string, n), make([]*string, n), make([]*string, n)
		tokensIn, tokensOut       = make([]int64, n), make([]int64, n)
		late                      = make([]bool, n)
	)
	for i, row := range rows {
		r := row.Record
		months[i], starts[i], occurred[i] = domain.MonthStart(r.OccurredAt), row.PeriodStart, r.OccurredAt
		calls[i], tenants[i], payers[i] = r.CallID, r.TenantID, string(r.Payer)
		tasks[i], profiles[i], backends[i] = r.TaskClass, r.ModelProfile, r.Backend
		caps[i], corrs[i], residencies[i] = r.Capability, r.CorrelationID, r.Residency
		tokensIn[i], tokensOut[i], late[i] = r.TokensIn, r.TokensOut, row.Late
	}
	res, err := tx.Query(ctx, `INSERT INTO usage_events (month, call_id, tenant_id, period_start, payer, task_class,
			model_profile, backend, capability, correlation_id, residency, tokens_in, tokens_out, occurred_at, late)
		SELECT * FROM unnest($1::date[], $2::uuid[], $3::uuid[], $4::timestamptz[], $5::usage_payer[], $6::text[],
			$7::text[], $8::text[], $9::text[], $10::text[], $11::text[], $12::bigint[], $13::bigint[], $14::timestamptz[], $15::bool[])
		ON CONFLICT (month, call_id) DO NOTHING
		RETURNING call_id::text`,
		months, calls, tenants, starts, payers, tasks, profiles, backends, caps, corrs, residencies, tokensIn, tokensOut, occurred, late)
	if err != nil {
		return nil, err
	}
	defer res.Close()
	for res.Next() {
		var id string
		if err := res.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, res.Err()
}

// AddToCounters adds each delta with a row-level increment, in the caller's
// key order, so concurrent batches never lose an increment (§9.1).
func (IngestStore) AddToCounters(ctx context.Context, deltas []port.CounterDelta) ([]port.CounterRow, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]port.CounterRow, 0, len(deltas))
	for _, d := range deltas {
		row := port.CounterRow{Key: d.Key}
		var state string
		var cause *string
		err := tx.QueryRow(ctx, `INSERT INTO usage_counters (tenant_id, period_start, resource, used_tenant, used_platform, calls)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (tenant_id, period_start, resource) DO UPDATE SET
				used_tenant   = usage_counters.used_tenant + EXCLUDED.used_tenant,
				used_platform = usage_counters.used_platform + EXCLUDED.used_platform,
				calls         = usage_counters.calls + EXCLUDED.calls
			RETURNING used_tenant, state::text, evaluated, evaluated_limit, restore_pending, restore_cause`,
			d.Key.TenantID, d.Key.PeriodStart, string(d.Key.Resource), d.TenantTokens, d.PlatformTokens, d.Calls).
			Scan(&row.UsedTenant, &state, &row.State.Evaluated, &row.State.EvaluatedLimit, &row.State.RestorePending, &cause)
		if err != nil {
			return nil, err
		}
		row.State.State = domain.QuotaState(state)
		if cause != nil {
			row.State.RestoreCause = domain.RestoreCause(*cause)
		}
		out = append(out, row)
	}
	return out, nil
}

// CoveredAddonTokens is Sc for the period (§8.5): recorded settlements only.
func (IngestStore) CoveredAddonTokens(ctx context.Context, tenantID string, periodStart time.Time) (int64, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return 0, err
	}
	var sc int64
	err = tx.QueryRow(ctx, `SELECT coalesce(sum(tokens_covered), 0) FROM addon_settlements
		WHERE tenant_id = $1 AND period_start = $2 AND status = 'recorded'`, tenantID, periodStart).Scan(&sc)
	return sc, err
}

// SaveCounterState stores an evaluation result.
func (IngestStore) SaveCounterState(ctx context.Context, key port.CounterKey, s domain.CounterState) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	var cause *string
	if s.RestoreCause != "" {
		c := string(s.RestoreCause)
		cause = &c
	}
	_, err = tx.Exec(ctx, `UPDATE usage_counters SET state = $4, evaluated = $5, evaluated_limit = $6,
			restore_pending = $7, restore_cause = $8
		WHERE tenant_id = $1 AND period_start = $2 AND resource = $3`,
		key.TenantID, key.PeriodStart, string(key.Resource), string(s.State), s.Evaluated, s.EvaluatedLimit, s.RestorePending, cause)
	return err
}

// restoredCount is the current episode of a (tenant $1, period $2, resource $3):
// how many TenantQuotaRestored events are logged for it.
const restoredCount = `(SELECT count(*) FROM quota_event_log
		WHERE tenant_id = $1 AND period_start = $2 AND resource = $3 AND event_type = 'TenantQuotaRestored')`

// LogQuotaEvent inserts into quota_event_log; the key makes it at most once
// per limit (USG-EVT-1). It reports whether the row is new.
func (IngestStore) LogQuotaEvent(ctx context.Context, key port.CounterKey, ev domain.QuotaEvent, eventID string) (bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return false, err
	}
	// The episode is the number of restores logged so far: a Warning or Exceeded
	// is once per limit value within an episode (USG-EVT-1), and a restore starts
	// the next one. The counter row is locked by the caller's update, which
	// serialises this with CompleteRestore.
	tag, err := tx.Exec(ctx, `INSERT INTO quota_event_log (tenant_id, period_start, resource, event_type, limit_value, used, event_id, episode)
		VALUES ($1, $2, $3, $4, $5, $6, $7, `+restoredCount+`) ON CONFLICT DO NOTHING`,
		key.TenantID, key.PeriodStart, string(key.Resource), string(ev.Type), ev.Limit, ev.Used, eventID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
