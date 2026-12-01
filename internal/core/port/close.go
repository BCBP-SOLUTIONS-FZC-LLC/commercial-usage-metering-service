package port

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

type tenantKey struct{}

// WithTenant records the tenant a request acts for. The app pool binds it as
// app.tenant_id when a transaction opens, so RLS admits only its rows
// (LLD §4.3). The nil UUID is never bound.
func WithTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantKey{}, tenantID)
}

// TenantFrom returns the tenant WithTenant recorded.
func TenantFrom(ctx context.Context) (string, bool) {
	t, ok := ctx.Value(tenantKey{}).(string)
	return t, ok && t != ""
}

// PeriodKey names one tenant period.
type PeriodKey struct {
	TenantID    string
	PeriodStart time.Time
}

// Settlement is one addon_settlements row (§4.2.6).
type Settlement struct {
	TenantID    string
	PeriodStart time.Time
	Seq         int
	Kind        domain.SettlementKind
	RequestID   string
	Tokens      int64
}

// CloseSnapshot is a period and what closing it reads, taken under the
// tenant lock (§8.6 step 3, §9.1).
type CloseSnapshot struct {
	Found     bool
	Period    domain.Period
	Status    domain.PeriodStatus
	Revision  int // close_revision; 0 = never closed
	RunID     *string
	Inputs    domain.CloseInputs
	NextSeq   int
	ReadAt    *time.Time // tenant_metering.entitlements_read_at
	LastTotal *int64     // latest period_totals.tokens_total (re-close)
}

// CloseStore is the database as the close jobs see it (sysPool; §8.6, §9.4).
// Methods run in the transaction ctx carries.
type CloseStore interface {
	// MarkClosing moves every open period that has ended to closing, and
	// claims closing periods no run has claimed yet, for runID (§8.6 step 1).
	MarkClosing(ctx context.Context, now time.Time, runID string) (int, error)
	// ClosingPeriods returns closing periods ended at or before before,
	// after the given key, in key order.
	ClosingPeriods(ctx context.Context, before time.Time, after PeriodKey, limit int) ([]PeriodKey, error)
	// LockTenant takes the tenant's transaction advisory lock (§9.1).
	LockTenant(ctx context.Context, tenantID string) error
	// Snapshot reads a period and its close inputs, locking the period and
	// its counters.
	Snapshot(ctx context.Context, key PeriodKey) (CloseSnapshot, error)
	// SaveTotals inserts the period_totals revision, marks the corrections it
	// includes and moves the period to closed at that revision.
	SaveTotals(ctx context.Context, t domain.PeriodTotals) error
	// InsertSettlement writes a pending settlement (before the call, §4.2.6).
	InsertSettlement(ctx context.Context, s Settlement) error
	// ArmWindowReset makes the period's exceeded counters restorable with
	// window_reset (§8.6 step 6).
	ArmWindowReset(ctx context.Context, key PeriodKey) error
	// SetFinalSample raises a period's API counter to the final sample.
	SetFinalSample(ctx context.Context, key PeriodKey, sample int64, at time.Time) error
	// ActiveTenants returns active tenants after the given id, for the
	// new-month render (§8.6 step 5).
	ActiveTenants(ctx context.Context, after string, limit int) ([]string, error)
	// RequestSyncAll asks the worker to sync every active tenant.
	RequestSyncAll(ctx context.Context, at time.Time) (int, error)
	// RecloseCandidates returns closed periods ended after since whose late
	// records or corrections are not in the latest revision (§9.4).
	RecloseCandidates(ctx context.Context, since time.Time, limit int) ([]PeriodKey, error)
	// HasUnclosedEnded reports a period of the tenant that ended at or
	// before now and is not closed (UM-I2 waits for its close, B-42).
	HasUnclosedEnded(ctx context.Context, tenantID string, now time.Time) (bool, error)
	// LateBeyondWindow counts late tenant records of periods that ended at or
	// before since and are not in a revision (§9.4).
	LateBeyondWindow(ctx context.Context, since time.Time, lookback time.Duration) (int64, error)
}

// SettlementStore runs ENT-I3 bookkeeping (§4.2.6, §8.6 step 4).
type SettlementStore interface {
	// PendingSettlements returns pending settlements, oldest first; of one
	// tenant when tenantID is set.
	PendingSettlements(ctx context.Context, tenantID string, limit int) ([]Settlement, error)
	// RecordSettlement stores a 201 (recorded).
	RecordSettlement(ctx context.Context, s Settlement, r domain.DrawdownResult) error
	// FailSettlement stores a failed attempt: final for a non-retryable 4xx.
	FailSettlement(ctx context.Context, s Settlement, cause string, final bool) error
}

// IngestProgress records and reads the feed consumers' lag (B-31).
type IngestProgress interface {
	RecordProgress(ctx context.Context, consumer string, lag time.Duration, at time.Time) error
	// IngestLag is the largest lag of the consumers that polled since
	// staleAfter; with none, ok is false (ingest is not consuming).
	IngestLag(ctx context.Context, staleAfter time.Time) (lag time.Duration, ok bool, err error)
}

// QueueWatermark reports whether gateway-usage-q is drained: no visible
// and no in-flight messages (§8.6 step 2).
type QueueWatermark interface {
	Drained(ctx context.Context) (bool, error)
}

// IdempotencyStore keeps the responses of mutating internal routes for 24 h
// (§5.1).
type IdempotencyStore interface {
	// Lookup returns a stored response for key.
	Lookup(ctx context.Context, key string) (hash []byte, status int, body []byte, found bool, err error)
	// Save stores a response; a concurrent save of the same key keeps the first.
	Save(ctx context.Context, key string, hash []byte, status int, body []byte) error
}
