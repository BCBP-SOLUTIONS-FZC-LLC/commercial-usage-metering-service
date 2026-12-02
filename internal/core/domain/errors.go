package domain

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// Entitlements call outcomes (LLD §8.4 step 2, §18.1). Callers branch on these
// with errors.Is; the adapter wraps them with the HTTP detail.
var (
	// ErrTenantUnknown: ENT-I1 answered 404 NOT_FOUND. The tenant is unknown
	// to Entitlements or not computed yet: render nothing, keep what exists.
	ErrTenantUnknown = errors.New("entitlements: tenant unknown")

	// ErrEntitlementsUnavailable: 5xx, timeout, transport, an unexpected 3xx;
	// for ENT-I3 also 409/408/429, a 4xx outside the contract, and an
	// untrustworthy 201. Retry later, with the same request id for ENT-I3
	// (USG-INV-6, USG-INV-8).
	ErrEntitlementsUnavailable = errors.New("entitlements: unavailable")

	// ErrEntitlementsRejected: ENT-I1 any 4xx but 404 NOT_FOUND; ENT-I3 400,
	// 401, 403, 404, 405. A defect in this service's call or its admission;
	// never retried. An ENT-I3 settlement becomes failed (§4.2.6).
	ErrEntitlementsRejected = errors.New("entitlements: request rejected")

	// ErrInvalidEntitlements: ENT-I1 answered 200 with a body that breaks the
	// contract (for example a null api_rate_limit_rps, CD-2). Nothing is
	// rendered from it.
	ErrInvalidEntitlements = errors.New("entitlements: invalid effective set")
)

// ErrInvalidTransition is returned for a period status change the state
// machine does not allow (UP-3).
var ErrInvalidTransition = errors.New("period: invalid status transition")

// UM-I2 outcomes (LLD §5.4, §8.7).
var (
	// ErrTenantNotMetered: no tenant_metering row; Entitlements expires the
	// pack (nothing to settle), 404 TENANT_NOT_METERED.
	ErrTenantNotMetered = errors.New("usage: tenant not metered")
	// ErrIngestBehind: ingest lag above SETTLEMENT_MAX_INGEST_LAG, 503
	// INGEST_BEHIND; Entitlements keeps the pack and retries next run.
	ErrIngestBehind = errors.New("usage: ingest behind")
	// ErrSettlementDisabled: FEATURE_ADDON_DRAWDOWN is off; 503, so
	// Entitlements keeps the pack instead of expiring it unsettled (B-33).
	ErrSettlementDisabled = errors.New("usage: add-on drawdown disabled")
)

// Operator and query outcomes (LLD §5.5, §17).
var (
	ErrReasonRequired      = errors.New("usage: reason required")
	ErrCorrectionBelowZero = errors.New("usage: correction would take a total below zero")
	ErrPeriodNotFound      = errors.New("usage: period not found")
	ErrInvalidMonth        = errors.New("usage: invalid month")
	ErrInvalidCorrection   = errors.New("usage: invalid correction")
	// ErrDBUnavailable wraps a database connection failure: 503
	// DB_UNAVAILABLE (§5.5), so the caller retries.
	ErrDBUnavailable = errors.New("usage: database unavailable")
)

// ReasonMaxRunes bounds an operator's free-text reason (UM-O2, UM-O4, UM-O5).
// It goes into the AL-5 entry's metadata, which Audit Log caps at 8 KiB; an
// entry over the cap is dropped client-side (platform-audit PA-INV-1), so the
// change would commit with no audit record. 1000 runes is at most 4 KB.
const ReasonMaxRunes = 1000

// ReasonTooLong reports a reason that would not fit the audit metadata, or
// that holds a NUL (Postgres text and the audit entry both refuse it).
func ReasonTooLong(reason string) bool {
	return utf8.RuneCountInString(reason) > ReasonMaxRunes || strings.ContainsRune(reason, 0)
}
