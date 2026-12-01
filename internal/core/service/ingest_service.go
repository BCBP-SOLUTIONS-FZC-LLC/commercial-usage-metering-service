package service

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// IngestObserver records ingest metrics (LLD §11.2). All methods may be no-ops.
type IngestObserver interface {
	Records(payer domain.Payer, n int)
	Tokens(payer domain.Payer, taskClass, plan string, tokens int64)
	Duplicates(n int)
	PayerMissing(n int)
	Late(n int)
	PurgedDropped(n int)
	QuotaEvent(eventType string, resource domain.Resource)
}

// IngestConfig configures the ingest service (LLD §12).
type IngestConfig struct {
	WarningPct  int  // QUOTA_WARNING_PCT
	QuotaEvents bool // FEATURE_QUOTA_EVENTS
	Now         func() time.Time
}

// IngestService counts usage records (LLD §8.1).
type IngestService struct {
	tx    port.TxRunner
	store port.IngestStore
	pub   port.EventPublisher
	ids   port.IDGenerator
	obs   IngestObserver
	cfg   IngestConfig
}

// NewIngestService wires the service.
func NewIngestService(tx port.TxRunner, store port.IngestStore, pub port.EventPublisher, ids port.IDGenerator, obs IngestObserver, cfg IngestConfig) *IngestService {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.WarningPct <= 0 || cfg.WarningPct >= 100 { // the same 1..99 rule as EvaluateAt
		cfg.WarningPct = domain.DefaultWarningPct
	}
	return &IngestService{tx: tx, store: store, pub: pub, ids: ids, obs: obs, cfg: cfg}
}

// IngestResult summarises one batch.
type IngestResult struct {
	Inserted, Duplicates, Late, Dropped, Events int
}

// IngestBatch counts one batch of validated records in one transaction
// (LLD §8.1, §21): insert-or-nothing per (month, call_id) (USG-INV-3), the
// counters of the rows actually inserted in key order (§9.1), the quota
// evaluation of the touched counters (§8.3), and their events in the same
// transaction (§7.4). On error nothing is committed and the caller leaves the
// messages for redelivery.
func (s *IngestService) IngestBatch(ctx context.Context, records []domain.UsageRecord) (IngestResult, error) {
	var res IngestResult
	if len(records) == 0 {
		return res, nil
	}
	var obs []func()
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		res, obs = IngestResult{}, nil // a retried transaction starts over
		return s.ingest(ctx, records, &res, &obs)
	})
	if err != nil {
		return IngestResult{}, err
	}
	for _, o := range obs { // metrics only for what was committed
		o()
	}
	return res, nil
}

func (s *IngestService) ingest(ctx context.Context, records []domain.UsageRecord, res *IngestResult, obs *[]func()) error {
	now := s.cfg.Now()
	tenants := uniqueTenants(records)

	purged, err := s.store.PurgedTenants(ctx, tenants)
	if err != nil {
		return fmt.Errorf("purged tenants: %w", err)
	}
	var live []string
	for _, t := range tenants {
		if !purged[t] {
			live = append(live, t)
		}
	}
	if err := s.store.EnsureTenants(ctx, live); err != nil {
		return fmt.Errorf("ensure tenants: %w", err)
	}
	tenantCtx, err := s.store.TenantContexts(ctx, live)
	if err != nil {
		return fmt.Errorf("tenant contexts: %w", err)
	}

	// Attribute each record to the period that contains it (§8.1 step 1).
	// Resolve periods in (tenant, time) order so concurrent batches take the
	// usage_periods row locks in the same order (§9.1).
	byTenant := append([]domain.UsageRecord(nil), records...)
	sort.SliceStable(byTenant, func(i, j int) bool {
		if byTenant[i].TenantID != byTenant[j].TenantID {
			return byTenant[i].TenantID < byTenant[j].TenantID
		}
		return byTenant[i].OccurredAt.Before(byTenant[j].OccurredAt)
	})
	periods := map[string][]port.PeriodRef{}
	rows := make([]port.EventRow, 0, len(byTenant))
	for _, r := range byTenant {
		if purged[r.TenantID] {
			res.Dropped++ // a purged tenant's record is dropped (§8.1 step 5)
			continue
		}
		ref, err := s.periodFor(ctx, periods, r.TenantID, r.OccurredAt, now)
		if err != nil {
			return err
		}
		rows = append(rows, port.EventRow{Record: r, PeriodStart: ref.Period.Start, Late: ref.Status == domain.PeriodClosed}) // only a closed period is late (§8.1 step 3, §9.4); closing still counts
	}

	inserted, err := s.store.InsertEvents(ctx, rows)
	if err != nil {
		return fmt.Errorf("insert usage events: %w", err)
	}

	deltas := map[port.CounterKey]*port.CounterDelta{}
	periodOf := map[port.CounterKey]domain.Period{}
	seen := map[string]bool{}
	for _, row := range rows {
		r := row.Record
		if !inserted[r.CallID] || seen[r.CallID] {
			res.Duplicates++ // counted once (USG-INV-3)
			continue
		}
		seen[r.CallID] = true
		res.Inserted++
		plan := tenantCtx[r.TenantID].Plan.PlanCode
		payer, taskClass, tokens, missing := r.Payer, r.TaskClass, r.Tokens(), r.PayerMissing
		*obs = append(*obs, func() {
			s.obs.Records(payer, 1)
			s.obs.Tokens(payer, taskClass, plan, tokens)
			if missing {
				s.obs.PayerMissing(1)
			}
		})
		if row.Late {
			res.Late++ // a closed period's counters never move (§9.4)
			continue
		}
		key := port.CounterKey{TenantID: r.TenantID, PeriodStart: row.PeriodStart, Resource: domain.ResourceLLMTokens}
		d := deltas[key]
		if d == nil {
			d = &port.CounterDelta{Key: key}
			deltas[key] = d
			for _, p := range periods[r.TenantID] {
				if p.Period.Start.Equal(row.PeriodStart) {
					periodOf[key] = p.Period
				}
			}
		}
		d.Calls++
		if r.Payer == domain.PayerPlatform {
			d.PlatformTokens += r.Tokens() // never counted against the tenant (USG-INV-4)
		} else {
			d.TenantTokens += r.Tokens()
		}
	}
	dup, late, dropped := res.Duplicates, res.Late, res.Dropped
	*obs = append(*obs, func() {
		s.obs.Duplicates(dup)
		s.obs.Late(late)
		s.obs.PurgedDropped(dropped)
	})
	if len(deltas) == 0 {
		return nil
	}

	ordered := make([]port.CounterDelta, 0, len(deltas))
	for _, d := range deltas {
		ordered = append(ordered, *d)
	}
	sortDeltas(ordered)
	counters, err := s.store.AddToCounters(ctx, ordered)
	if err != nil {
		return fmt.Errorf("update counters: %w", err)
	}
	for _, c := range counters {
		if err := s.evaluate(ctx, c, tenantCtx[c.Key.TenantID], periodOf[c.Key], res, obs); err != nil {
			return err
		}
	}
	return nil
}

// evaluate applies §8.3 to a token counter after this batch.
func (s *IngestService) evaluate(ctx context.Context, c port.CounterRow, tc port.TenantContext, p domain.Period, res *IngestResult, obs *[]func()) error {
	// No limit known yet (USG-INV-2), or offboarded: counted, not evaluated.
	if !tc.LimitKnown || tc.State == domain.MeteringOffboarded {
		return nil
	}
	var limit *int64
	if tc.TokenQuota != nil {
		covered, err := s.store.CoveredAddonTokens(ctx, c.Key.TenantID, c.Key.PeriodStart)
		if err != nil {
			return fmt.Errorf("covered add-on tokens: %w", err)
		}
		l := *tc.TokenQuota + covered // L = V + Sc (§8.5)
		limit = &l
	}
	ev := domain.EvaluateAt(c.State, c.UsedTenant, limit, s.cfg.WarningPct)
	if err := s.store.SaveCounterState(ctx, c.Key, ev.Counter); err != nil {
		return fmt.Errorf("save counter state: %w", err)
	}
	if !s.cfg.QuotaEvents {
		return nil
	}
	for _, qe := range ev.Events {
		id := s.ids.NewEventID()
		isNew, err := s.store.LogQuotaEvent(ctx, c.Key, qe, id)
		if err != nil {
			return fmt.Errorf("log quota event: %w", err)
		}
		if !isNew {
			continue // already emitted for this limit (USG-EVT-1)
		}
		event := domain.QuotaThresholdEvent(c.Key.TenantID, c.Key.Resource, qe, s.cfg.WarningPct, p, tc.Plan)
		if err := s.pub.Enqueue(ctx, id, event); err != nil {
			return fmt.Errorf("enqueue %s: %w", event.Type, err)
		}
		res.Events++
		typ, resource := event.Type, c.Key.Resource
		*obs = append(*obs, func() { s.obs.QuotaEvent(typ, resource) })
	}
	return nil
}

func (s *IngestService) periodFor(ctx context.Context, cache map[string][]port.PeriodRef, tenant string, at, now time.Time) (port.PeriodRef, error) {
	for _, p := range cache[tenant] {
		if p.Period.Contains(at) {
			return p, nil
		}
	}
	ref, err := s.store.PeriodFor(ctx, tenant, at, now)
	if err != nil {
		return port.PeriodRef{}, fmt.Errorf("period for %s at %s: %w", tenant, at.Format(time.RFC3339), err)
	}
	cache[tenant] = append(cache[tenant], ref)
	return ref, nil
}

func uniqueTenants(records []domain.UsageRecord) []string {
	set := map[string]bool{}
	var out []string
	for _, r := range records {
		if !set[r.TenantID] {
			set[r.TenantID] = true
			out = append(out, r.TenantID)
		}
	}
	sort.Strings(out)
	return out
}

// sortDeltas orders counter updates by (tenant, period_start, resource), so
// concurrent batches lock rows in the same order (§9.1).
func sortDeltas(d []port.CounterDelta) {
	sort.Slice(d, func(i, j int) bool {
		a, b := d[i].Key, d[j].Key
		if a.TenantID != b.TenantID {
			return a.TenantID < b.TenantID
		}
		if !a.PeriodStart.Equal(b.PeriodStart) {
			return a.PeriodStart.Before(b.PeriodStart)
		}
		return a.Resource < b.Resource
	})
}
