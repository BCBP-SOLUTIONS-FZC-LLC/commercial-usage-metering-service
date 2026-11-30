package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// EntitlementsClient is this service's view of Entitlements (LLD §18.1).
//
// Errors are classified with the domain sentinels, so callers decide without
// knowing HTTP:
//   - domain.ErrTenantUnknown: ENT-I1 404 NOT_FOUND; render nothing.
//   - domain.ErrEntitlementsUnavailable: 5xx, timeout, transport, an
//     unexpected 3xx; for ENT-I3 also 409/408/429, a 4xx outside the contract
//     and a 201 that cannot be trusted. Retry later; for ENT-I3 with the same
//     request id (USG-INV-8).
//   - domain.ErrEntitlementsRejected: ENT-I1 any other 4xx; ENT-I3 400, 401,
//     403, 404, 405. Never retried.
//   - domain.ErrInvalidEntitlements: ENT-I1 200 that breaks the contract.
//
// One call is one attempt; retry and backoff belong to the caller.
type EntitlementsClient interface {
	// EffectiveLimits reads ENT-I1 for a tenant.
	EffectiveLimits(ctx context.Context, tenantID string) (domain.EffectiveLimits, error)
	// RecordDrawdown reports add-on consumption through ENT-I3. A replayed
	// request id returns the drawdown already recorded.
	RecordDrawdown(ctx context.Context, d domain.Drawdown) (domain.DrawdownResult, error)
}
