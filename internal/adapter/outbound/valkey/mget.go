// Package valkey reads the rate-limit Valkey (LLD §8.2, §8.4.1, §18.3): the
// ENT-D13 token ceilings Entitlements writes and the API request counters
// the ingress writes.
//
// It is read-only by construction: its client interface has only MGET, and
// the ACL user it runs as holds only +get +mget (§18.3). It never writes,
// refreshes or deletes either key (USG-INV-12). Key names appear only in
// ceiling_reader.go and apicount_reader.go (the guard hook and CI check it).
package valkey

import (
	"context"
	"fmt"

	"github.com/redis/go-redis/v9"
)

// Getter is the only part of a Valkey client this package uses.
type Getter interface {
	MGet(ctx context.Context, keys ...string) *redis.SliceCmd
}

// maxKeys bounds one MGET (§8.4.1 step 2).
const maxKeys = 500

// mget reads keys in chunks of maxKeys; a nil entry is a missing key.
func mget(ctx context.Context, c Getter, keys []string) ([]any, error) {
	out := make([]any, 0, len(keys))
	for start := 0; start < len(keys); start += maxKeys {
		end := min(start+maxKeys, len(keys))
		vals, err := c.MGet(ctx, keys[start:end]...).Result()
		if err != nil {
			return nil, fmt.Errorf("rate-limit valkey MGET: %w", err)
		}
		if len(vals) != end-start {
			return nil, fmt.Errorf("rate-limit valkey MGET: %d values for %d keys", len(vals), end-start)
		}
		out = append(out, vals...)
	}
	return out, nil
}

// Invalid counts a value that is neither what the key should hold nor
// missing; such a value is never compared or applied.
type Invalid func(kind string)

func (f Invalid) count(kind string) {
	if f != nil {
		f(kind)
	}
}
