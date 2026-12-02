package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
)

// The service's problem types (RFC 9457, platform-gincommon): one place for
// every business error code a client can receive, so the catalog in
// docs/errors.md and the LLD §5.5 table have one source. The type URI is
// {base}/usage/{name}; the code is the stable errorCode. Validation failures
// use the platform's own platform/validation-failed type (code
// VALIDATION_FAILED, field-level validationErrors), not a service type.
var (
	// 400
	probReasonRequired = problem.MustType("usage", "reason-required", "Reason required", http.StatusBadRequest, "REASON_REQUIRED")
	probBelowZero      = problem.MustType("usage", "correction-below-zero", "Correction below zero", http.StatusBadRequest, "CORRECTION_BELOW_ZERO")
	probInvalidMonth   = problem.MustType("usage", "invalid-month", "Invalid month", http.StatusBadRequest, "INVALID_MONTH")

	// 403
	probInsufficientRole = problem.MustType("usage", "insufficient-role", "Insufficient role", http.StatusForbidden, "INSUFFICIENT_ROLE")
	probTenantMismatch   = problem.MustType("usage", "tenant-mismatch", "Tenant mismatch", http.StatusForbidden, "TENANT_MISMATCH")
	probNotAdmitted      = problem.MustType("usage", "caller-not-admitted", "Caller not admitted", http.StatusForbidden, "CALLER_NOT_ADMITTED")

	// 404
	probPeriodNotFound = problem.MustType("usage", "period-not-found", "Period not found", http.StatusNotFound, "PERIOD_NOT_FOUND")
	probRunNotFound    = problem.MustType("usage", "run-not-found", "Run not found", http.StatusNotFound, "RUN_NOT_FOUND")
	probReportNotFound = problem.MustType("usage", "report-not-found", "Report not found", http.StatusNotFound, "REPORT_NOT_FOUND")
	probNotMetered     = problem.MustType("usage", "tenant-not-metered", "Tenant not metered", http.StatusNotFound, "TENANT_NOT_METERED")

	// 409
	probRunExists = problem.MustType("usage", "run-exists", "Run exists", http.StatusConflict, "RUN_EXISTS")
	probKeyReused = problem.MustType("usage", "idempotency-key-reused", "Idempotency key reused", http.StatusConflict, "IDEMPOTENCY_KEY_REUSED")

	// 503
	probIngestBehind  = problem.MustType("usage", "ingest-behind", "Ingest behind", http.StatusServiceUnavailable, "INGEST_BEHIND")
	probEntUnavail    = problem.MustType("usage", "entitlements-unavailable", "Entitlements unavailable", http.StatusServiceUnavailable, "ENTITLEMENTS_UNAVAILABLE")
	probSettleOff     = problem.MustType("usage", "settlement-disabled", "Settlement disabled", http.StatusServiceUnavailable, "SETTLEMENT_DISABLED")
	probDBUnavailable = problem.MustType("usage", "db-unavailable", "Database unavailable", http.StatusServiceUnavailable, "DB_UNAVAILABLE")
)
