package valkey

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// CeilingKey is the ENT-D13 ceiling key Entitlements writes
// (commercial-entitlements valkey/cache.go quotaCeilingKey).
func CeilingKey(tenantID string) string {
	return "quota:tenant:" + tenantID + ":llm_token_quota_monthly"
}

// CeilingReader implements port.TokenCeilingReader (§8.4.1).
type CeilingReader struct {
	client   Getter
	sentinel string // CEILING_UNLIMITED_SENTINEL
	invalid  Invalid
}

var _ port.TokenCeilingReader = (*CeilingReader)(nil)

// NewCeilingReader returns a reader. sentinel is the value Entitlements
// writes for an unlimited quota (UM-OQ-14).
func NewCeilingReader(client Getter, sentinel string, invalid Invalid) *CeilingReader {
	return &CeilingReader{client: client, sentinel: sentinel, invalid: invalid}
}

// Read returns each tenant's ceiling: an integer, the unlimited sentinel, or
// missing (§8.4.1 step 2). Any other value is left out, so it is not
// compared, and counted.
func (r *CeilingReader) Read(ctx context.Context, tenants []string) (map[string]domain.ObservedCeiling, error) {
	keys := make([]string, len(tenants))
	for i, t := range tenants {
		keys[i] = CeilingKey(t)
	}
	vals, err := mget(ctx, r.client, keys)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.ObservedCeiling, len(tenants))
	for i, v := range vals {
		raw, present := v.(string)
		o, err := domain.ParseCeiling(raw, present, r.sentinel)
		if err != nil {
			r.invalid.count("ceiling")
			continue
		}
		out[tenants[i]] = o
	}
	return out, nil
}
