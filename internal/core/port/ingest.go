package port

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// TxRunner runs fn in one database transaction; the adapters it hands the
// context to (repositories, the event publisher) join that transaction.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// IDGenerator returns new event ids (UUID v7, LLD §7.2.1).
type IDGenerator interface {
	NewEventID() string
}

// EventPublisher enqueues a produced event in the transaction carried by ctx
// (transactional outbox, LLD §7.4). The event's id is the envelope id.
type EventPublisher interface {
	Enqueue(ctx context.Context, id string, ev domain.Event) error
}

// TenantContext is what ingest needs about a tenant (LLD §8.1, §8.3).
type TenantContext struct {
	State domain.MeteringState
	Plan  domain.PlanInfo
	// LimitKnown is false until ENT-I1 has been read once: without a limit,
	// usage is counted but not evaluated (USG-INV-2).
	LimitKnown bool
	TokenQuota *int64 // ENT-I1 llm_token_quota_monthly.value; nil = unlimited
}

// PeriodRef is the period a record is counted in.
type PeriodRef struct {
	Period domain.Period
	Status domain.PeriodStatus
}

// EventRow is one usage_events row to insert.
type EventRow struct {
	Record      domain.UsageRecord
	PeriodStart time.Time
	Late        bool
}

// CounterKey identifies a counter (LLD §4.2.4).
type CounterKey struct {
	TenantID    string
	PeriodStart time.Time
	Resource    domain.Resource
}

// CounterDelta is what one batch adds to a counter.
type CounterDelta struct {
	Key            CounterKey
	TenantTokens   int64
	PlatformTokens int64
	Calls          int64
}

// CounterRow is a counter after an update.
type CounterRow struct {
	Key        CounterKey
	UsedTenant int64
	State      domain.CounterState
}

// IngestStore is the usage database as ingest sees it (sysPool). Every
// method runs in the transaction carried by ctx.
type IngestStore interface {
	// PurgedTenants returns the tenants among ids with a purge tombstone (§15.2).
	PurgedTenants(ctx context.Context, ids []string) (map[string]bool, error)
	// EnsureTenants creates tenant_metering rows that do not exist (§4.2.1).
	EnsureTenants(ctx context.Context, ids []string) error
	// TenantContexts reads state, plan and token quota for each tenant.
	TenantContexts(ctx context.Context, ids []string) (map[string]TenantContext, error)
	// PeriodFor returns the period of tenantID that contains at, creating the
	// calendar-month period on demand (§8.1 step 1).
	PeriodFor(ctx context.Context, tenantID string, at time.Time, now time.Time) (PeriodRef, error)
	// InsertEvents inserts rows, ignoring (month, call_id) duplicates (UE-1),
	// and returns the call ids actually inserted.
	InsertEvents(ctx context.Context, rows []EventRow) (map[string]bool, error)
	// AddToCounters applies deltas in key order (§9.1) and returns the
	// counters afterwards.
	AddToCounters(ctx context.Context, deltas []CounterDelta) ([]CounterRow, error)
	QuotaStore
}

// QuotaStore is what the §8.3 evaluation writes, shared by ingest, the API
// sampler and the worker's re-evaluation. Every method runs in the
// transaction carried by ctx.
type QuotaStore interface {
	// CoveredAddonTokens is Sc: Σ tokens_covered of the period's recorded
	// settlements (§8.5).
	CoveredAddonTokens(ctx context.Context, tenantID string, periodStart time.Time) (int64, error)
	// SaveCounterState stores the evaluation result.
	SaveCounterState(ctx context.Context, key CounterKey, s domain.CounterState) error
	// LogQuotaEvent inserts into quota_event_log and reports whether the row
	// is new (USG-EVT-1): only new rows are enqueued.
	LogQuotaEvent(ctx context.Context, key CounterKey, ev domain.QuotaEvent, eventID string) (bool, error)
}
