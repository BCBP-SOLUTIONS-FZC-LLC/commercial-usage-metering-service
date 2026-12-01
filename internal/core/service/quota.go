package service

import (
	"context"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// quotaEvaluator applies §8.3 to one counter and enqueues the events it
// offers, in the caller's transaction. Ingest, the API sampler and the
// worker's re-evaluation after an ENT-I1 read share it.
type quotaEvaluator struct {
	store   port.QuotaStore
	pub     port.EventPublisher
	ids     port.IDGenerator
	warnPct int
	events  bool // FEATURE_QUOTA_EVENTS
}

// evaluated is one enqueued event, for metrics after the commit.
type evaluated struct {
	Type     string
	Resource domain.Resource
}

// evaluate stores the new counter state and enqueues the new events. limit
// nil is unlimited.
func (q quotaEvaluator) evaluate(ctx context.Context, key port.CounterKey, prev domain.CounterState, used int64,
	limit *int64, p domain.Period, plan domain.PlanInfo) ([]evaluated, error) {
	ev := domain.EvaluateAt(prev, used, limit, q.warnPct)
	if err := q.store.SaveCounterState(ctx, key, ev.Counter); err != nil {
		return nil, fmt.Errorf("save counter state: %w", err)
	}
	if !q.events {
		return nil, nil
	}
	var out []evaluated
	for _, qe := range ev.Events {
		id := q.ids.NewEventID()
		isNew, err := q.store.LogQuotaEvent(ctx, key, qe, id)
		if err != nil {
			return nil, fmt.Errorf("log quota event: %w", err)
		}
		if !isNew {
			continue // already emitted for this limit (USG-EVT-1)
		}
		event := domain.QuotaThresholdEvent(key.TenantID, key.Resource, qe, q.warnPct, p, plan)
		if err := q.pub.Enqueue(ctx, id, event); err != nil {
			return nil, fmt.Errorf("enqueue %s: %w", event.Type, err)
		}
		out = append(out, evaluated{event.Type, key.Resource})
	}
	return out, nil
}

// tokenLimit is the §8.5 limit L = V + Sc for a counter's period; nil when
// V is unlimited.
func tokenLimit(ctx context.Context, store port.QuotaStore, quota *int64, key port.CounterKey) (*int64, error) {
	if quota == nil {
		return nil, nil
	}
	covered, err := store.CoveredAddonTokens(ctx, key.TenantID, key.PeriodStart)
	if err != nil {
		return nil, fmt.Errorf("covered add-on tokens: %w", err)
	}
	l := *quota + covered
	return &l, nil
}

func warnPctOrDefault(pct int) int {
	if pct <= 0 || pct >= 100 { // the same 1..99 rule as EvaluateAt
		return domain.DefaultWarningPct
	}
	return pct
}
