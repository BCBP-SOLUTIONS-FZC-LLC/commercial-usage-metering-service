package port

import (
	"context"
	"errors"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// LifecycleStore is the database as the consumers of entitlement-usage-q,
// tenant-usage-q and membership-usage-q see it (LLD §7.3.2, §7.3.3, §8.8,
// §8.9, §15.2). It runs on the sysPool, in the inbox transaction carried by
// ctx.
type LifecycleStore interface {
	// IsPurged reports a purge tombstone (§15.2): events for such a tenant
	// are ignored, so nothing is re-metered.
	IsPurged(ctx context.Context, tenantID string) (bool, error)
	// RequestSync creates the tenant row if needed and asks the worker for an
	// ENT-I1 read, unless one is pending already. minVersion > 0 skips the
	// request when the stored entitlement_version is already ≥ minVersion
	// (§7.3.2). It reports whether a request was made.
	RequestSync(ctx context.Context, tenantID string, minVersion int64, at time.Time) (bool, error)
	// LockTenant creates the tenant row if needed and locks it; it returns
	// the state and the last lifecycle time applied (§7.3.3).
	LockTenant(ctx context.Context, tenantID string) (domain.MeteringState, *time.Time, error)
	// SetLifecycle stores the state and the event time. Suspended freezes the
	// tenant's limit_sync_state rows; any other state unfreezes them (§8.9).
	SetLifecycle(ctx context.Context, tenantID string, state domain.MeteringState, at time.Time) error
	// SplitAtConversion records converted_at and, with
	// FEATURE_CONVERSION_RESET, ends the open calendar-month period at it and
	// opens the conversion_split period (§8.8). Exceeded counters of the ended
	// part become restorable with cause window_reset.
	SplitAtConversion(ctx context.Context, tenantID string, at, now time.Time, reset bool) error
	// Purge deletes the tenant's metering data and writes the tombstone
	// (§15.2). Rows of rendered targets stay until the worker has removed
	// the tenant from them.
	Purge(ctx context.Context, tenantID string) error
}

// TenantSync is a tenant as the worker's sync reads it.
type TenantSync struct {
	TenantID           string
	Exists             bool
	State              domain.MeteringState
	EntitlementVersion int64
}

// SyncRow is one limit_sync_state row (§4.2.7).
type SyncRow struct {
	TenantID       string
	Target         domain.RenderTarget
	DesiredVersion int64
	Desired        domain.DesiredValue
	DesiredHash    []byte
	DesiredAt      time.Time
	AckedVersion   *int64
	AckedHash      []byte
	AckedAt        *time.Time
	Observed       *domain.ObservedCeiling // gateway_tokens only
	ObservedAt     *time.Time
	MismatchSince  *time.Time
	Frozen         bool
	Attempts       int
}

// Acked reports whether the target confirmed the desired value.
func (r SyncRow) Acked() bool {
	return r.AckedHash != nil && string(r.AckedHash) == string(r.DesiredHash)
}

// RestoreCandidate is a counter waiting for its restore (§8.4 step 6).
type RestoreCandidate struct {
	Key        CounterKey
	Cause      domain.RestoreCause
	Conversion bool // the counter's period ended at converted_at (§8.8)
	// ResetAt is the window reset's moment for a window_reset restore: the
	// counter's period_end (the 1st, or converted_at, §8.6, §8.8).
	ResetAt     *time.Time
	Current     Period // the tenant's open period now
	CurrentUsed int64  // used_tenant of the open period's counter for the resource
	// CurrentSampledAt is the open period's API counter's last sample (§8.2).
	CurrentSampledAt *time.Time
	Target           SyncRow
	EntVersion       int64
	// TenantFrozen holds the restore: the tenant is not active, or a sync is
	// pending, so the target may still hold a value from before the cause.
	TenantFrozen bool
}

// Period is a period with its status, as the worker reads it.
type Period struct {
	Period domain.Period
	Status domain.PeriodStatus
}

// SampleTenant is a tenant with a finite API budget (§8.2).
type SampleTenant struct {
	TenantID string
	Budget   int64
	Plan     domain.PlanInfo
}

// SyncStore is the database as the worker sees it (sysPool). Methods that
// take ctx run in the transaction it carries; the worker opens one per unit
// of work.
type SyncStore interface {
	QuotaStore

	// SyncRequests returns up to limit tenants whose request is older than
	// before, oldest first.
	SyncRequests(ctx context.Context, before time.Time, limit int) ([]string, error)
	// ClearSyncRequest clears a request made at or before upTo.
	ClearSyncRequest(ctx context.Context, tenantID string, upTo time.Time) error
	// DeferSyncRequest moves a pending request to until (backoff), so a
	// failing tenant does not hold a slot among the oldest requests.
	DeferSyncRequest(ctx context.Context, tenantID string, until time.Time) error
	// RequestResync asks for a sync of every tenant not offboarded whose
	// desired state is older than before or that has none yet (§8.4 step 1).
	RequestResync(ctx context.Context, before, now time.Time) (int, error)

	// LockTenantForSync locks and returns the tenant row.
	LockTenantForSync(ctx context.Context, tenantID string) (TenantSync, error)
	// SaveEffectiveLimits stores the ENT-I1 read (§4.2.1).
	SaveEffectiveLimits(ctx context.Context, e domain.EffectiveLimits) error
	// OpenPeriod returns the tenant's period containing now, created on
	// demand like ingest does.
	OpenPeriod(ctx context.Context, tenantID string, now time.Time) (Period, error)
	// SaveDesired upserts a target's desired value. A value from a lower
	// version than the stored one is not written (USG-INV-7).
	SaveDesired(ctx context.Context, tenantID string, version int64, d domain.DesiredValue, frozen bool, now time.Time) error
	// Counters returns the tenant's counters of one period.
	Counters(ctx context.Context, tenantID string, periodStart time.Time) ([]CounterRow, error)

	// PendingRenders returns up to limit rows of a rendered target whose
	// desired value is not acknowledged, not frozen, of tenants still active.
	PendingRenders(ctx context.Context, target domain.RenderTarget, limit int) ([]SyncRow, error)
	// StartApply records a render_applies row and links the rows to it.
	StartApply(ctx context.Context, applyID string, target domain.RenderTarget, rows []SyncRow) error
	// SetApplyRevision stores the configuration API's revision.
	SetApplyRevision(ctx context.Context, applyID, revision string) error
	// AckApply acknowledges the rows still holding the hash that was sent.
	AckApply(ctx context.Context, applyID string, rows []SyncRow, now time.Time) error
	// FailApply records a failed apply and counts an attempt on its rows.
	FailApply(ctx context.Context, applyID string, rows []SyncRow, cause string) error
	// SupersedeOpenApplies marks every submitted apply superseded (leader
	// start: their rows are sent again).
	SupersedeOpenApplies(ctx context.Context) (int, error)

	// CeilingRows returns gateway_tokens rows to check: of tenants (all of
	// them when tenants is nil) or, with unmatchedOnly, those not matched.
	// Frozen rows and tenants not active are left out (§8.4.1 step 5).
	CeilingRows(ctx context.Context, tenants []string, unmatchedOnly bool, limit int) ([]SyncRow, error)
	// SaveCeilingCheck stores a read-back: matched sets acked and clears
	// mismatch_since; otherwise observed and mismatch_since are set.
	SaveCeilingCheck(ctx context.Context, row SyncRow, observed domain.ObservedCeiling, matched bool, now time.Time) error

	// RestoreCandidates returns counters with restore_pending.
	RestoreCandidates(ctx context.Context, now time.Time, limit int) ([]RestoreCandidate, error)
	// CompleteRestore logs TenantQuotaRestored (quota_event_log) and clears
	// restore_pending. limit nil (unlimited) is logged as 0, which can never
	// be a restore's limit. It reports whether the log row is new.
	CompleteRestore(ctx context.Context, c RestoreCandidate, limit *int64, eventID string) (bool, error)

	// RemovalRows returns rows of rendered targets whose tenant is
	// offboarded or purged (§8.9, §15.2).
	RemovalRows(ctx context.Context, limit int) ([]SyncRow, error)
	// DeleteSyncRow deletes one limit_sync_state row.
	DeleteSyncRow(ctx context.Context, tenantID string, target domain.RenderTarget) error
	// DropCheckRows deletes gateway_tokens rows of offboarded tenants: the
	// read-back stops (§8.9).
	DropCheckRows(ctx context.Context) (int, error)

	// SampleTenants returns active tenants with a finite API budget.
	SampleTenants(ctx context.Context, after string, limit int) ([]SampleTenant, error)
	// SetAPISample raises the API counter of a period to sample (never
	// lowers it, §8.2 step 2) and returns the counter afterwards.
	SetAPISample(ctx context.Context, key CounterKey, sample int64, now time.Time) (CounterRow, bool, error)

	// Gauges reads the values of the worker's gauges (§11.2).
	// overdueAfter is PERIOD_OVERDUE_AFTER (periods_overdue, §8.6).
	Gauges(ctx context.Context, now time.Time, overdueAfter time.Duration) (SyncGauges, error)
}

// SyncGauges are the worker's gauge values (§11.2).
type SyncGauges struct {
	VersionDrift      map[domain.RenderTarget]int64
	CeilingMismatch   map[domain.MismatchKind]int
	MissingMaxAge     time.Duration
	RestoresHeld      map[domain.Resource]int
	PendingSyncs      int
	OldestSyncRequest time.Duration
	PeriodsOverdue    int // not closed PERIOD_OVERDUE_AFTER after their end (§8.6)
	// DefaultPartitionRows counts usage_events rows in the default partition
	// (UE-3, UsageMeteringPartitionMissing).
	DefaultPartitionRows int64
	// SettlementsFailed counts addon_settlements rows in failed, and
	// SettlementPendingMaxAge is the age of the oldest pending one
	// (UsageMeteringAddonSettlementFailed, §11.3, §20.4).
	SettlementsFailed       int
	SettlementPendingMaxAge time.Duration
}

// ErrTargetNotConfigured is returned by a LimitRenderer for a target with no
// configuration API yet (the Gateway allow-list until UM-OQ-11 is agreed).
// The worker leaves that target's rows pending: drift is reported, nothing
// fails.
var ErrTargetNotConfigured = errors.New("no configuration API for this target")

// LimitRenderer writes limits to an enforcement point's configuration API
// (§18.2). Apply and Remove return the revision; Status reports whether it
// is active on every replica (A-1).
type LimitRenderer interface {
	// Configured reports whether target has a configuration API.
	Configured(target domain.RenderTarget) bool
	Apply(ctx context.Context, target domain.RenderTarget, idempotencyKey string, entries []domain.DesiredValueFor) (string, error)
	Remove(ctx context.Context, target domain.RenderTarget, tenantID string) (string, error)
	Status(ctx context.Context, target domain.RenderTarget, revision string) (bool, error)
}

// TokenCeilingReader reads the ENT-D13 token ceilings back, read-only
// (§8.4.1, §18.3). A tenant absent from the result was not read.
type TokenCeilingReader interface {
	Read(ctx context.Context, tenants []string) (map[string]domain.ObservedCeiling, error)
}

// APICountSource reads the ingress API counters of a month (§8.2, §18.3).
// A tenant absent from the result has no counter yet.
type APICountSource interface {
	Read(ctx context.Context, tenants []string, month time.Time) (map[string]int64, error)
}
