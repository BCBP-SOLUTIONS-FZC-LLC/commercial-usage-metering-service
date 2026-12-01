package unit

import (
	"context"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// memStore is an in-memory port.IngestStore with the same semantics as the
// SQL (insert-or-nothing events, additive counters, logged events once).
type memStore struct {
	purged   map[string]bool
	tenants  map[string]port.TenantContext
	periods  map[string][]port.PeriodRef
	events   map[string]bool // month|call_id
	counters map[port.CounterKey]*port.CounterRow
	log      map[string]bool
	covered  int64
	failOn   string
}

func newMemStore() *memStore {
	return &memStore{purged: map[string]bool{}, tenants: map[string]port.TenantContext{}, periods: map[string][]port.PeriodRef{},
		events: map[string]bool{}, counters: map[port.CounterKey]*port.CounterRow{}, log: map[string]bool{}}
}

func (m *memStore) fail(op string) error {
	if m.failOn == op {
		return errors.New("boom: " + op)
	}
	return nil
}

func (m *memStore) PurgedTenants(_ context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, id := range ids {
		if m.purged[id] {
			out[id] = true
		}
	}
	return out, m.fail("purged")
}

func (m *memStore) EnsureTenants(_ context.Context, ids []string) error {
	for _, id := range ids {
		if _, ok := m.tenants[id]; !ok {
			m.tenants[id] = port.TenantContext{State: domain.MeteringActive}
		}
	}
	return m.fail("ensure")
}

func (m *memStore) TenantContexts(_ context.Context, ids []string) (map[string]port.TenantContext, error) {
	out := map[string]port.TenantContext{}
	for _, id := range ids {
		out[id] = m.tenants[id]
	}
	return out, m.fail("contexts")
}

func (m *memStore) PeriodFor(_ context.Context, tenant string, at, _ time.Time) (port.PeriodRef, error) {
	for _, p := range m.periods[tenant] {
		if p.Period.Contains(at) {
			return p, nil
		}
	}
	p := port.PeriodRef{Period: domain.MonthlyPeriodFor(at), Status: domain.PeriodOpen}
	m.periods[tenant] = append(m.periods[tenant], p)
	return p, m.fail("period")
}

func (m *memStore) InsertEvents(_ context.Context, rows []port.EventRow) (map[string]bool, error) {
	out := map[string]bool{}
	for _, r := range rows {
		k := domain.MonthStart(r.Record.OccurredAt).String() + "|" + r.Record.CallID
		if !m.events[k] {
			m.events[k] = true
			out[r.Record.CallID] = true
		}
	}
	return out, m.fail("insert")
}

func (m *memStore) AddToCounters(_ context.Context, deltas []port.CounterDelta) ([]port.CounterRow, error) {
	if !sort.SliceIsSorted(deltas, func(i, j int) bool { return deltas[i].Key.TenantID < deltas[j].Key.TenantID }) {
		return nil, errors.New("deltas not in key order (§9.1)")
	}
	var out []port.CounterRow
	for _, d := range deltas {
		c := m.counters[d.Key]
		if c == nil {
			c = &port.CounterRow{Key: d.Key, State: domain.CounterState{State: domain.QuotaNone}}
			m.counters[d.Key] = c
		}
		c.UsedTenant += d.TenantTokens
		out = append(out, *c)
	}
	return out, m.fail("counters")
}

func (m *memStore) CoveredAddonTokens(context.Context, string, time.Time) (int64, error) {
	return m.covered, nil
}

func (m *memStore) SaveCounterState(_ context.Context, key port.CounterKey, s domain.CounterState) error {
	m.counters[key].State = s
	return m.fail("save")
}

func (m *memStore) LogQuotaEvent(_ context.Context, key port.CounterKey, ev domain.QuotaEvent, _ string) (bool, error) {
	k := key.TenantID + key.PeriodStart.String() + string(ev.Type) + string(rune(ev.Limit))
	if m.log[k] {
		return false, nil
	}
	m.log[k] = true
	return true, nil
}

type txOnce struct{ runs int }

func (t *txOnce) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	t.runs++
	return fn(ctx)
}

type pubRec struct{ events []domain.Event }

func (p *pubRec) Enqueue(_ context.Context, _ string, ev domain.Event) error {
	p.events = append(p.events, ev)
	return nil
}

type seqIDs struct{ n int }

func (s *seqIDs) NewEventID() string { s.n++; return string(rune('a' + s.n)) }

type obsRec struct{ records, duplicates, payerMissing, late, dropped, events int }

func (o *obsRec) Records(_ domain.Payer, n int)              { o.records += n }
func (o *obsRec) Tokens(domain.Payer, string, string, int64) {}
func (o *obsRec) Duplicates(n int)                           { o.duplicates += n }
func (o *obsRec) PayerMissing(n int)                         { o.payerMissing += n }
func (o *obsRec) Late(n int)                                 { o.late += n }
func (o *obsRec) PurgedDropped(n int)                        { o.dropped += n }
func (o *obsRec) QuotaEvent(string, domain.Resource)         { o.events++ }

var now = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

const tA = "aaaaaaaa-0000-4000-8000-000000000001"
const tB = "bbbbbbbb-0000-4000-8000-000000000002"

func rec(tenant, call string, tokens int64, payer domain.Payer) domain.UsageRecord {
	return domain.UsageRecord{CallID: call, TenantID: tenant, TokensIn: tokens / 2, TokensOut: tokens - tokens/2,
		OccurredAt: now.Add(-time.Minute), ModelProfile: "standard", Backend: "claude", TaskClass: "chat", Payer: payer}
}

type harness struct {
	store *memStore
	pub   *pubRec
	obs   *obsRec
	tx    *txOnce
	svc   *service.IngestService
}

func newHarness(events bool) harness {
	h := harness{store: newMemStore(), pub: &pubRec{}, obs: &obsRec{}, tx: &txOnce{}}
	h.svc = service.NewIngestService(h.tx, h.store, h.pub, &seqIDs{}, h.obs,
		service.IngestConfig{QuotaEvents: events, Now: func() time.Time { return now }})
	return h
}

func (h harness) withLimit(tenant string, quota *int64) {
	h.store.tenants[tenant] = port.TenantContext{State: domain.MeteringActive, LimitKnown: true, TokenQuota: quota,
		Plan: domain.PlanInfo{PlanCode: "pro"}}
}

// §14.1 Ingest: the same call_id delivered 3 times counts once (USG-INV-3, UE-1).
func TestIngest_SameCallCountsOnce(t *testing.T) {
	h := newHarness(true)
	r := rec(tA, "c1", 100, domain.PayerTenant)
	for i := 0; i < 3; i++ {
		_, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{r})
		require.NoError(t, err)
	}
	key := port.CounterKey{TenantID: tA, PeriodStart: domain.MonthStart(now), Resource: domain.ResourceLLMTokens}
	assert.Equal(t, int64(100), h.store.counters[key].UsedTenant)
	assert.Equal(t, 1, h.obs.records)
	assert.Equal(t, 2, h.obs.duplicates)

	res, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, "c2", 5, domain.PayerTenant), rec(tA, "c2", 5, domain.PayerTenant)})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Inserted, "a duplicate inside one batch counts once")
	assert.Equal(t, 1, res.Duplicates)
}

// §14.1 Ingest: payer=platform adds to used_platform only (USG-INV-4).
func TestIngest_PlatformPayerNeverCountsAgainstTenant(t *testing.T) {
	h := newHarness(true)
	h.withLimit(tA, lim(1000))
	_, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, "p1", 5000, domain.PayerPlatform)})
	require.NoError(t, err)
	key := port.CounterKey{TenantID: tA, PeriodStart: domain.MonthStart(now), Resource: domain.ResourceLLMTokens}
	assert.Zero(t, h.store.counters[key].UsedTenant)
	assert.Empty(t, h.pub.events, "platform usage raises no quota event")
}

// §14.1 Ingest: a missing payer is metered as tenant and counted.
func TestIngest_PayerMissingCounted(t *testing.T) {
	h := newHarness(true)
	r := rec(tA, "m1", 10, domain.PayerTenant)
	r.PayerMissing = true
	_, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{r})
	require.NoError(t, err)
	assert.Equal(t, 1, h.obs.payerMissing)
}

// §14.1 Ingest: a record dated in a closed period is late; counters untouched (§9.4).
func TestIngest_LateRecordLeavesCountersAlone(t *testing.T) {
	h := newHarness(true)
	h.store.periods[tA] = []port.PeriodRef{{Period: domain.MonthlyPeriodFor(now), Status: domain.PeriodClosed}}
	res, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, "l1", 10, domain.PayerTenant)})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Late)
	assert.Empty(t, h.store.counters)
	assert.Equal(t, 1, h.obs.late)
}

// §8.1 step 3, §8.6 step 2: a closing period still counts; only closed is late.
func TestIngest_ClosingPeriodStillCounts(t *testing.T) {
	h := newHarness(true)
	h.store.periods[tA] = []port.PeriodRef{{Period: domain.MonthlyPeriodFor(now), Status: domain.PeriodClosing}}
	res, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, "c1", 10, domain.PayerTenant)})
	require.NoError(t, err)
	assert.Equal(t, 0, res.Late)
	assert.Equal(t, 1, res.Inserted)
	assert.NotEmpty(t, h.store.counters)
}

// §8.1 step 5: a purged tenant's record is dropped and counted.
func TestIngest_PurgedTenantDropped(t *testing.T) {
	h := newHarness(true)
	h.store.purged[tB] = true
	res, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tB, "x", 10, domain.PayerTenant), rec(tA, "y", 10, domain.PayerTenant)})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Dropped)
	assert.Equal(t, 1, res.Inserted)
	_, created := h.store.tenants[tB]
	assert.False(t, created, "no metering row is recreated for a purged tenant")
}

// §8.3 through ingest: 80 % warns once, 100 % exceeds; events only when newly logged.
func TestIngest_QuotaEventsOnceEach(t *testing.T) {
	h := newHarness(true)
	h.withLimit(tA, lim(1000))
	batch := func(call string, n int64) {
		_, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, call, n, domain.PayerTenant)})
		require.NoError(t, err)
	}
	batch("a", 790)
	assert.Empty(t, h.pub.events)
	batch("b", 10) // 800 = 80 %
	require.Len(t, h.pub.events, 1)
	assert.Equal(t, domain.EventTypeQuotaWarning, h.pub.events[0].Type)
	p := h.pub.events[0].Payload.(domain.QuotaThresholdPayload)
	assert.Equal(t, int64(800), p.Used)
	assert.Equal(t, int64(1000), p.Limit)
	assert.Equal(t, 80, p.ThresholdPct)
	assert.Equal(t, "pro", p.PlanCode)
	assert.Equal(t, domain.MonthlyPeriodFor(now).End, p.PeriodEnd)
	batch("c", 50) // 850: nothing
	assert.Len(t, h.pub.events, 1)
	batch("d", 150) // 1000: exceeded; the warning for 1000 is already logged
	require.Len(t, h.pub.events, 2)
	assert.Equal(t, domain.EventTypeQuotaExceeded, h.pub.events[1].Type)
	assert.Equal(t, 100, h.pub.events[1].Payload.(domain.QuotaThresholdPayload).ThresholdPct)
	assert.Equal(t, 2, h.obs.events)
}

// The ingest limit is L = V + Sc (§8.5): covered add-on tokens add headroom.
func TestIngest_LimitIncludesCoveredAddonTokens(t *testing.T) {
	h := newHarness(true)
	h.withLimit(tA, lim(1000))
	h.store.covered = 500
	_, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, "a", 1100, domain.PayerTenant)})
	require.NoError(t, err)
	require.Len(t, h.pub.events, 0, "1100 of 1500 is below 80 %")
}

// USG-INV-2: no limit known yet → counted, not evaluated; offboarded → no events;
// unlimited → no events.
func TestIngest_NoEvaluationWithoutAUsableLimit(t *testing.T) {
	for name, tc := range map[string]port.TenantContext{
		"limit unknown": {State: domain.MeteringActive},
		"offboarded":    {State: domain.MeteringOffboarded, LimitKnown: true, TokenQuota: lim(10)},
		"unlimited":     {State: domain.MeteringActive, LimitKnown: true},
	} {
		h := newHarness(true)
		h.store.tenants[tA] = tc
		res, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, "a", 5000, domain.PayerTenant)})
		require.NoError(t, err, name)
		assert.Equal(t, 1, res.Inserted, name)
		assert.Empty(t, h.pub.events, name)
	}
}

// FEATURE_QUOTA_EVENTS=false: states move, nothing is logged or enqueued.
func TestIngest_QuotaEventsFeatureOff(t *testing.T) {
	h := newHarness(false)
	h.withLimit(tA, lim(100))
	_, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, "a", 500, domain.PayerTenant)})
	require.NoError(t, err)
	assert.Empty(t, h.pub.events)
	assert.Empty(t, h.store.log)
	key := port.CounterKey{TenantID: tA, PeriodStart: domain.MonthStart(now), Resource: domain.ResourceLLMTokens}
	assert.Equal(t, domain.QuotaExceeded, h.store.counters[key].State.State)
}

// A failed transaction reports an error and no metrics (nothing committed).
func TestIngest_FailureObservesNothing(t *testing.T) {
	for _, op := range []string{"purged", "ensure", "contexts", "period", "insert", "counters", "save"} {
		h := newHarness(true)
		h.withLimit(tA, lim(100))
		h.store.failOn = op
		_, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, "a", 500, domain.PayerTenant)})
		assert.Error(t, err, op)
		assert.Zero(t, h.obs.records, op)
	}
}

func TestIngest_EmptyBatch(t *testing.T) {
	h := newHarness(true)
	res, err := h.svc.IngestBatch(context.Background(), nil)
	require.NoError(t, err)
	assert.Zero(t, res)
	assert.Zero(t, h.tx.runs, "no transaction for nothing")
}

// QUOTA_WARNING_PCT outside 1..99 falls back to 80, as EvaluateAt does, so a
// Warning never carries threshold_pct 100 or above (LLD §7.2.2).
func TestIngest_WarningPctOutOfRangeFallsBack(t *testing.T) {
	for _, pct := range []int{100, 150, -5} {
		h := newHarness(true)
		h.svc = service.NewIngestService(h.tx, h.store, h.pub, &seqIDs{}, h.obs,
			service.IngestConfig{QuotaEvents: true, WarningPct: pct, Now: func() time.Time { return now }})
		h.withLimit(tA, lim(1000))
		_, err := h.svc.IngestBatch(context.Background(), []domain.UsageRecord{rec(tA, "w", 800, domain.PayerTenant)})
		require.NoError(t, err)
		require.Len(t, h.pub.events, 1, pct)
		assert.Equal(t, 80, h.pub.events[0].Payload.(domain.QuotaThresholdPayload).ThresholdPct, pct)
	}
}
