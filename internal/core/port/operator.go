package port

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// AuditEnqueuer writes an AL-5 entry into pending_audit_entries in the
// transaction ctx carries (LLD §10.6). An invalid entry is logged and
// skipped by the library; only the database can fail the call.
type AuditEnqueuer interface {
	Enqueue(ctx context.Context, e domain.AuditEntry) error
}

// MonthPeriod is one period of a month with its closed totals (UM-O1).
type MonthPeriod struct {
	Period   domain.Period
	Status   domain.PeriodStatus
	Counters []CounterRow
	Totals   []TotalsRow
}

// TotalsRow is one period_totals revision as UM-O1 shows it.
type TotalsRow struct {
	Revision         int       `json:"revision"`
	TokensTotal      int64     `json:"tokens_total"`
	TokensPlatform   int64     `json:"tokens_platform"`
	APIRequestsTotal int64     `json:"api_requests_total"`
	AddonConsumed    int64     `json:"addon_consumed"`
	AddonCapacity    int64     `json:"addon_capacity"`
	CorrectionsTotal int64     `json:"corrections_total"`
	IngestComplete   bool      `json:"ingest_complete"`
	ClosedAt         time.Time `json:"closed_at"`
	Limits           []byte    `json:"-"`
}

// SettlementRow is one addon_settlements row as UM-O1 shows it.
type SettlementRow struct {
	PeriodStart    time.Time  `json:"period_start"`
	Seq            int        `json:"seq"`
	Kind           string     `json:"kind"`
	RequestID      string     `json:"request_id"`
	TokensReported int64      `json:"tokens_reported"`
	TokensCovered  *int64     `json:"tokens_covered"`
	Status         string     `json:"status"`
	Attempts       int        `json:"attempts"`
	LastError      *string    `json:"last_error"`
	RecordedAt     *time.Time `json:"recorded_at"`
}

// DriftRow is a target whose acknowledged version lags (UM-O1, UM-O7).
type DriftRow struct {
	TenantID       string     `json:"tenant_id"`
	Target         string     `json:"target"`
	DesiredVersion int64      `json:"desired_version"`
	AckedVersion   *int64     `json:"acked_version"`
	DesiredAt      time.Time  `json:"desired_at"`
	Frozen         bool       `json:"frozen"`
	Attempts       int        `json:"attempts"`
	LastError      *string    `json:"last_error"`
	MismatchSince  *time.Time `json:"mismatch_since"`
}

// MonthView is UM-O1's data for one tenant and month.
type MonthView struct {
	Periods     []MonthPeriod
	Settlements []SettlementRow
	Corrections []domain.Correction
	Sync        []DriftRow
}

// QueryStore reads the views (UM-T1, UM-I1, UM-O1, UM-O7) and writes
// corrections (UM-O4). Methods run in the transaction ctx carries.
type QueryStore interface {
	// ViewInputs reads the open period's view inputs; found is false when
	// the tenant has no period containing now (404 TENANT_NOT_METERED).
	ViewInputs(ctx context.Context, tenantID string, now time.Time) (domain.UsageViewInputs, bool, error)
	// MonthView reads every period of a calendar month with its counters,
	// revisions, settlements and corrections, and the tenant's sync state.
	MonthView(ctx context.Context, tenantID string, month time.Time) (MonthView, error)
	// SyncDrift returns targets whose acked version lags the desired one.
	SyncDrift(ctx context.Context, limit int) ([]DriftRow, error)
	// PeriodsOfMonth returns the tenant's periods starting in a month.
	PeriodsOfMonth(ctx context.Context, tenantID string, month time.Time) ([]Period, error)
	// Correction returns the tenant's correction with id, or nil.
	Correction(ctx context.Context, tenantID, id string) (*domain.Correction, error)
	// InsertCorrection appends a usage_corrections row. inserted is false
	// when a row with c.ID already exists for the tenant; applied is then
	// that row's applied_revision.
	InsertCorrection(ctx context.Context, c domain.Correction) (inserted bool, applied *int, err error)
}
