package domain

import (
	"strings"
	"time"
)

// AL-5 entry types this service writes (LLD §10.6).
const (
	AuditCrossTenantJobRan = "commercial.cross_tenant_job.ran"
	AuditUsageCorrected    = "commercial.usage.corrected"
)

// AL-5 source_event_type values: the business operation that produced the
// entry (entries are written directly, not from a consumed event).
const (
	AuditSourceJobRan         = "CrossTenantJobRan"
	AuditSourceUsageCorrected = "UsageCorrected"
)

// PlatformTenantID is the tenant of platform-wide audit entries
// (platform_tenant, …00b1).
const PlatformTenantID = "00000000-0000-0000-0000-0000000000b1"

// AuditEntry is one AL-5 entry, enqueued in the business transaction
// (platform-audit outbox mode, §10.6).
type AuditEntry struct {
	TenantID  string
	EntryType string
	Action    string
	// SourceEventType is AL-5's source_event_type (required, non-blank).
	SourceEventType string
	ActorUser       string // the operator's x-user-id; empty: the Commercial system actor (…00c1)
	TargetType      string
	TargetID        string
	OccurredAt      time.Time
	Metadata        map[string]any
	// KeyParts are the natural key of the audited change: one entry per key.
	KeyParts []string
}

// CorrectionNamespace is the UUID v5 namespace of UM-O4 correction ids:
// UUIDv5(RFC 9562 URL namespace, "urn:bcbp:commercial-usage-metering:usage-correction").
const CorrectionNamespace = "705b722d-9013-53ef-afe0-738551ea7f6a"

// CorrectionID is UM-O4's correction_id: UUIDv5 over the tenant and the
// request's Idempotency-Key, so a duplicate of the same request can never
// insert a second correction, even before its response is stored.
func CorrectionID(tenantID, idempotencyKey string) string {
	return uuidV5(CorrectionNamespace, strings.ToLower(tenantID)+"|"+idempotencyKey)
}

// Correction is one usage_corrections row (§4.2.9, §8.12).
type Correction struct {
	ID              string
	TenantID        string
	PeriodStart     time.Time
	Month           time.Time
	Resource        Resource
	Delta           int64
	Reason          string
	ShortfallRef    *string
	FindingID       *string
	OperatorID      string
	AppliedRevision *int
}
