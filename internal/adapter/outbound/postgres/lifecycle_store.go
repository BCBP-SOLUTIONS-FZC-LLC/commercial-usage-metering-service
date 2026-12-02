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

// LifecycleStore implements port.LifecycleStore on the sysPool (the
// consumers run in the inbox transaction, which usage_system owns).
type LifecycleStore struct{}

var _ port.LifecycleStore = LifecycleStore{}

// IsPurged reports a purge tombstone (§15.2).
func (LifecycleStore) IsPurged(ctx context.Context, tenantID string) (bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return false, err
	}
	var purged bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM purged_tenants WHERE tenant_id = $1)`, tenantID).Scan(&purged)
	return purged, err
}

// RequestSync creates the tenant row if needed and sets sync_requested_at
// to the later of the pending request and at, so a sync already running
// (it clears only requests made before it started) cannot swallow this one.
// minVersion > 0 skips a tenant whose stored entitlement_version is already
// ≥ it (§7.3.2).
func (LifecycleStore) RequestSync(ctx context.Context, tenantID string, minVersion int64, at time.Time) (bool, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO tenant_metering (tenant_id, sync_requested_at) VALUES ($1, $3)
		ON CONFLICT (tenant_id) DO UPDATE SET sync_requested_at = greatest(tenant_metering.sync_requested_at, EXCLUDED.sync_requested_at)
		WHERE $2::bigint = 0 OR tenant_metering.entitlement_version < $2::bigint`, tenantID, minVersion, domain.DBTime(at))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// LockTenant creates the tenant row if needed and locks it.
func (LifecycleStore) LockTenant(ctx context.Context, tenantID string) (domain.MeteringState, *time.Time, error) {
	tx, err := txOf(ctx)
	if err != nil {
		return "", nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO tenant_metering (tenant_id) VALUES ($1) ON CONFLICT (tenant_id) DO NOTHING`, tenantID); err != nil {
		return "", nil, err
	}
	var state string
	var last *time.Time
	if err := tx.QueryRow(ctx, `SELECT state::text, last_lifecycle_time FROM tenant_metering WHERE tenant_id = $1 FOR UPDATE`,
		tenantID).Scan(&state, &last); err != nil {
		return "", nil, err
	}
	return domain.MeteringState(state), last, nil
}

// SetLifecycle stores the state and the event time, and freezes the tenant's
// limit_sync_state rows unless it is active (§8.9).
func (LifecycleStore) SetLifecycle(ctx context.Context, tenantID string, state domain.MeteringState, at time.Time) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE tenant_metering SET state = $2, last_lifecycle_time = $3 WHERE tenant_id = $1`,
		tenantID, string(state), at); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE limit_sync_state SET frozen = $2 WHERE tenant_id = $1 AND frozen <> $2`,
		tenantID, state != domain.MeteringActive)
	return err
}

// SplitAtConversion records converted_at and, with reset, splits the period
// at the conversion moment (§8.8): the calendar-month period containing it
// ends there and moves to closing (the close job closes it, with its
// drawdown), and a conversion_split period runs to the next 1st. Exceeded
// counters of the ended part become restorable (window_reset). A repeat, or a
// moment inside a period already closed, changes nothing more.
func (LifecycleStore) SplitAtConversion(ctx context.Context, tenantID string, at, now time.Time, reset bool) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE tenant_metering SET converted_at = $2 WHERE tenant_id = $1`, tenantID, at); err != nil {
		return err
	}
	if !reset {
		return nil
	}
	ref, err := findPeriodForUpdate(ctx, tx, tenantID, at)
	switch {
	case errors.Is(err, pgcommon.ErrNoRows):
	case err != nil:
		return err
	case ref.Period.Start.Equal(at), ref.Status == domain.PeriodClosed, ref.Period.Kind != domain.PeriodMonthly:
		return nil // already split, or too late to split
	default:
		if _, err := tx.Exec(ctx, `UPDATE usage_periods SET period_end = $3, status = 'closing'
			WHERE tenant_id = $1 AND period_start = $2`, tenantID, ref.Period.Start, at); err != nil {
			return fmt.Errorf("end the trial part: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE usage_counters SET restore_pending = true, restore_cause = $3
			WHERE tenant_id = $1 AND period_start = $2 AND state = 'exceeded'`,
			tenantID, ref.Period.Start, string(domain.RestoreWindowReset)); err != nil {
			return err
		}
	}
	split := domain.ConversionSplit(at)
	status := domain.PeriodOpen
	if !split.End.After(now) {
		status = domain.PeriodClosing
	} else if _, err := tx.Exec(ctx, `UPDATE usage_periods SET status = 'closing'
		WHERE tenant_id = $1 AND status = 'open' AND period_end <= $2`, tenantID, split.Start); err != nil {
		// UP-1: an ended month still open (the close has not run) would
		// block the new open period, as in ingest's PeriodFor (B-10).
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO usage_periods (tenant_id, period_start, period_end, month, kind, status)
		SELECT $1, $2, $3, $4, 'conversion_split', $5
		WHERE NOT EXISTS (SELECT 1 FROM usage_periods WHERE tenant_id = $1 AND tstzrange(period_start, period_end) && tstzrange($2, $3))`,
		tenantID, split.Start, split.End, domain.MonthStart(at), string(status))
	return err
}

func findPeriodForUpdate(ctx context.Context, tx pgcommon.Tx, tenantID string, at time.Time) (port.PeriodRef, error) {
	var ref port.PeriodRef
	var kind, status string
	err := tx.QueryRow(ctx, `SELECT period_start, period_end, kind::text, status::text FROM usage_periods
		WHERE tenant_id = $1 AND period_start <= $2 AND period_end > $2 FOR UPDATE`, tenantID, at).
		Scan(&ref.Period.Start, &ref.Period.End, &kind, &status)
	if err != nil {
		return port.PeriodRef{}, err
	}
	ref.Period.Start, ref.Period.End = ref.Period.Start.UTC(), ref.Period.End.UTC()
	ref.Period.Kind, ref.Status = domain.PeriodKind(kind), domain.PeriodStatus(status)
	return ref, nil
}

// Purge deletes the tenant's metering data in one transaction and writes the
// tombstone (§15.2). period_totals, addon_settlements and usage_corrections
// are financial records and stay. Rows of rendered targets that may have
// reached an enforcement point stay until the worker removed them; the
// others go. A tenant already purged is left alone.
func (LifecycleStore) Purge(ctx context.Context, tenantID string) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO purged_tenants (tenant_id) VALUES ($1) ON CONFLICT DO NOTHING`, tenantID)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	for _, q := range []string{
		`DELETE FROM usage_events WHERE tenant_id = $1`,
		`DELETE FROM quota_event_log WHERE tenant_id = $1`,
		`DELETE FROM usage_counters WHERE tenant_id = $1`,
		`DELETE FROM usage_periods WHERE tenant_id = $1`,
		`DELETE FROM limit_sync_state WHERE tenant_id = $1
			AND (target = 'gateway_tokens' OR (applied_apply_id IS NULL AND acked_hash IS NULL))`,
		`DELETE FROM tenant_metering WHERE tenant_id = $1`,
	} {
		if _, err := tx.Exec(ctx, q, tenantID); err != nil {
			return fmt.Errorf("purge: %w", err)
		}
	}
	return nil
}
