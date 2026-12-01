package valkey

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// APICounterKey is the ingress API counter of a month (§18.3, the ENT-D13 key
// schema quota:usage:{tenant_id}:{limit_key}:{YYYY-MM}).
func APICounterKey(tenantID string, month time.Time) string {
	return "quota:usage:" + tenantID + ":api_request_budget_monthly:" + month.UTC().Format("2006-01")
}

// APICountReader implements port.APICountSource with APICOUNT_SOURCE
// valkey_ent_d13 (§8.2, §18.3).
type APICountReader struct {
	client  Getter
	invalid Invalid
}

var _ port.APICountSource = (*APICountReader)(nil)

// NewAPICountReader returns a reader.
func NewAPICountReader(client Getter, invalid Invalid) *APICountReader {
	return &APICountReader{client: client, invalid: invalid}
}

// Read returns each tenant's counter for month. A missing key (no request
// yet) and a value that is not a non-negative integer (counted) are left out.
func (r *APICountReader) Read(ctx context.Context, tenants []string, month time.Time) (map[string]int64, error) {
	keys := make([]string, len(tenants))
	for i, t := range tenants {
		keys[i] = APICounterKey(t, month)
	}
	vals, err := mget(ctx, r.client, keys)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(tenants))
	for i, v := range vals {
		raw, ok := v.(string)
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || n < 0 {
			r.invalid.count("api_counter")
			continue
		}
		out[tenants[i]] = n
	}
	return out, nil
}
