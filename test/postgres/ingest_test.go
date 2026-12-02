//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

type noObs struct{}

func (noObs) Records(domain.Payer, int)                  {}
func (noObs) Tokens(domain.Payer, string, string, int64) {}
func (noObs) Duplicates(int)                             {}
func (noObs) PayerMissing(int)                           {}
func (noObs) Late(int)                                   {}
func (noObs) PurgedDropped(int)                          {}
func (noObs) QuotaEvent(string, domain.Resource)         {}

func ingestService(t *testing.T, d *db, at time.Time) *service.IngestService {
	t.Helper()
	v, err := eventbus.NewValidator()
	require.NoError(t, err)
	return service.NewIngestService(postgres.NewTxRunner(d.system), postgres.IngestStore{},
		eventbus.NewPublisher(v, "ingest", nil), eventbus.IDs{}, noObs{},
		service.IngestConfig{QuotaEvents: true, Now: func() time.Time { return at }})
}

func usage(tenant string, at time.Time, tokens int64, payer domain.Payer) domain.UsageRecord {
	return domain.UsageRecord{CallID: uuid.NewString(), TenantID: tenant, TokensIn: tokens, OccurredAt: domain.DBTime(at),
		ModelProfile: "standard", Backend: "claude", TaskClass: "chat", Payer: payer}
}

// knownLimit records an ENT-I1 read: version 1 and the token quota.
func knownLimit(t *testing.T, d *db, tenant string, quota int64) {
	t.Helper()
	require.NoError(t, exec(context.Background(), d.system, `INSERT INTO tenant_metering (tenant_id, entitlement_version, plan_code, effective_limits)
		VALUES ($1, 1, 'pro', jsonb_build_object('llm_token_quota_monthly', jsonb_build_object('value', $2::bigint)))
		ON CONFLICT (tenant_id) DO UPDATE SET entitlement_version = 1, effective_limits = EXCLUDED.effective_limits`, tenant, quota))
}

func counter(t *testing.T, d *db, tenant string, start time.Time) (used, platform, calls int64, state string) {
	t.Helper()
	require.NoError(t, queryRow(context.Background(), d.system, `SELECT used_tenant, used_platform, calls, state::text FROM usage_counters
		WHERE tenant_id = $1 AND period_start = $2 AND resource = 'llm_tokens'`, []any{tenant, start}, &used, &platform, &calls, &state))
	return
}

// §14.1 Ingest: the same call_id delivered 3 times counts once (USG-INV-3).
func TestIngest_DedupeAndPayerSplit(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	at := time.Now().UTC()
	svc := ingestService(t, d, at)
	tenant := newTenant()

	r := usage(tenant, at.Add(-time.Minute), 100, domain.PayerTenant)
	for i := 0; i < 3; i++ {
		_, err := svc.IngestBatch(ctx, []domain.UsageRecord{r})
		require.NoError(t, err)
	}
	_, err := svc.IngestBatch(ctx, []domain.UsageRecord{usage(tenant, at.Add(-time.Minute), 40, domain.PayerPlatform)})
	require.NoError(t, err)

	used, platform, calls, state := counter(t, d, tenant, domain.MonthStart(at))
	assert.Equal(t, int64(100), used)
	assert.Equal(t, int64(40), platform, "USG-INV-4")
	assert.Equal(t, int64(2), calls)
	assert.Equal(t, "none", state, "no ENT-I1 read yet: counted, not evaluated")
	assert.Equal(t, int64(2), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_events WHERE tenant_id = $1`, tenant))
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM tenant_metering WHERE tenant_id = $1`, tenant), "created on first usage")
}

// §8.3 through the real store and publisher: one warning then one exceeded,
// each written to quota_event_log and outbox_events in the same transaction.
func TestIngest_QuotaEventsReachTheOutbox(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	at := time.Now().UTC()
	svc := ingestService(t, d, at)
	tenant := newTenant()
	knownLimit(t, d, tenant, 1000)

	for _, n := range []int64{800, 50, 200} {
		_, err := svc.IngestBatch(ctx, []domain.UsageRecord{usage(tenant, at.Add(-time.Minute), n, domain.PayerTenant)})
		require.NoError(t, err)
	}
	_, _, _, state := counter(t, d, tenant, domain.MonthStart(at))
	assert.Equal(t, "exceeded", state)
	assert.Equal(t, int64(2), queryInt(t, ctx, d.system, `SELECT count(*) FROM quota_event_log WHERE tenant_id = $1`, tenant),
		"the second warning offered at 100 % was dropped by the log key")

	var typ, payload, actor, tenantCol string
	var orderingKey *string
	require.NoError(t, queryRow(ctx, d.system, `SELECT event_type, payload::text, tenant_id, ordering_key FROM outbox_events
		WHERE event_type = 'TenantQuotaExceeded'`, nil, &typ, &payload, &tenantCol, &orderingKey))
	assert.Equal(t, tenant, tenantCol)
	require.NotNil(t, orderingKey)
	assert.Equal(t, tenant, *orderingKey, "ordered per tenant")
	var env struct {
		Source    string                       `json:"source"`
		Subject   string                       `json:"subject"`
		Actor     string                       `json:"actor"`
		UserAgent string                       `json:"user_agent"`
		Spec      string                       `json:"specversion"`
		Data      domain.QuotaThresholdPayload `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(payload), &env))
	_ = actor
	assert.Equal(t, domain.EventSource, env.Source)
	assert.Equal(t, tenant, env.Subject)
	assert.Equal(t, eventbus.SystemActor, env.Actor, "system-originated (§7.2.1)")
	assert.Equal(t, "commercial-usage-metering/ingest", env.UserAgent)
	assert.Equal(t, eventbus.SpecVersion, env.Spec)
	assert.Equal(t, int64(1000), env.Data.Limit)
	assert.Equal(t, int64(1050), env.Data.Used)
	assert.Equal(t, int64(2), queryInt(t, ctx, d.system, `SELECT count(*) FROM outbox_events`), "warning + exceeded")
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM outbox_events o
		JOIN quota_event_log l ON l.event_id = o.id WHERE l.event_type = 'TenantQuotaExceeded'`), "the log row names the envelope id")
}

// §9.4: a record for a closed period is stored late and moves no counter.
func TestIngest_LateRecord(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	at := time.Now().UTC()
	tenant := newTenant()
	start := domain.MonthStart(at)
	seedTenant(t, ctx, d, tenant, start)
	require.NoError(t, exec(ctx, d.system, `UPDATE usage_periods SET status = 'closed' WHERE tenant_id = $1`, tenant))

	res, err := ingestService(t, d, at).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, at.Add(-time.Minute), 10, domain.PayerTenant)})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Late)
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_events WHERE tenant_id = $1 AND late`, tenant))
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_counters WHERE tenant_id = $1`, tenant))
}

// §8.1 step 5: a purged tenant's record is dropped; no row is recreated.
func TestIngest_PurgedTenant(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	require.NoError(t, exec(ctx, d.system, `INSERT INTO purged_tenants (tenant_id) VALUES ($1)`, tenant))
	res, err := ingestService(t, d, time.Now()).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, time.Now().Add(-time.Minute), 10, domain.PayerTenant)})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Dropped)
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM tenant_metering WHERE tenant_id = $1`, tenant))
}

// §14.1 Ingest: concurrent batches for one tenant never lose an increment (§9.1).
func TestIngest_ConcurrentBatches(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	at := time.Now().UTC()
	svc := ingestService(t, d, at)
	tenant, other := newTenant(), newTenant()
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.IngestBatch(ctx, []domain.UsageRecord{
				usage(tenant, at.Add(-time.Minute), 7, domain.PayerTenant),
				usage(other, at.Add(-time.Minute), 3, domain.PayerTenant),
			})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	used, _, calls, _ := counter(t, d, tenant, domain.MonthStart(at))
	assert.Equal(t, int64(140), used)
	assert.Equal(t, int64(20), calls)
	used, _, _, _ = counter(t, d, other, domain.MonthStart(at))
	assert.Equal(t, int64(60), used)
}

// PeriodFor at a month boundary: the ended open period moves to closing and
// the new month opens (UP-1 stays true); an old month is created closing; a
// month with a conversion split gets its monthly part only up to the split.
func TestIngestStore_PeriodFor(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	store := postgres.IngestStore{}
	tx := postgres.NewTxRunner(d.system)
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	dec := nov.AddDate(0, 1, 0)
	nowDec := dec.Add(time.Minute)
	require.NoError(t, exec(ctx, d.system, `SELECT usage_ensure_event_partitions($1, 2)`, nov))

	var novRef, decRef, octRef port.PeriodRef
	require.NoError(t, tx.RunInTx(ctx, func(ctx context.Context) error {
		require.NoError(t, store.EnsureTenants(ctx, []string{tenant}))
		var err error
		if novRef, err = store.PeriodFor(ctx, tenant, nov.Add(time.Hour), nov.Add(2*time.Hour)); err != nil {
			return err
		}
		if decRef, err = store.PeriodFor(ctx, tenant, dec.Add(time.Second), nowDec); err != nil {
			return err
		}
		octRef, err = store.PeriodFor(ctx, tenant, nov.AddDate(0, -1, 3), nowDec)
		return err
	}))
	assert.Equal(t, domain.PeriodOpen, novRef.Status)
	assert.Equal(t, domain.PeriodOpen, decRef.Status)
	assert.Equal(t, domain.PeriodClosing, octRef.Status, "an ended month is created closing, for the catch-up")
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_periods WHERE tenant_id = $1 AND status = 'open'`, tenant))
	var novStatus string
	require.NoError(t, queryRow(ctx, d.system, `SELECT status::text FROM usage_periods WHERE tenant_id = $1 AND period_start = $2`, []any{tenant, nov}, &novStatus))
	assert.Equal(t, "closing", novStatus, "November ended: moved to closing when December opened")

	// A tenant whose month starts with a conversion split after the 10th.
	conv := newTenant()
	split := domain.ConversionSplit(nov.AddDate(0, 0, 10))
	require.NoError(t, exec(ctx, d.system, `INSERT INTO tenant_metering (tenant_id) VALUES ($1)`, conv))
	require.NoError(t, exec(ctx, d.system, `INSERT INTO usage_periods (tenant_id, period_start, period_end, month, kind, status)
		VALUES ($1, $2, $3, $4, 'conversion_split', 'open')`, conv, split.Start, split.End, nov))
	var before port.PeriodRef
	require.NoError(t, tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		before, err = store.PeriodFor(ctx, conv, nov.AddDate(0, 0, 2), nov.AddDate(0, 0, 20))
		return err
	}))
	assert.Equal(t, nov, before.Period.Start)
	assert.Equal(t, split.Start, before.Period.End, "the monthly part ends where the split starts")
	assert.Equal(t, domain.PeriodClosing, before.Status)
}

// A close in flight holds the period FOR UPDATE; ingest must wait for it and
// then see `closed`, store the record late and move no counter. Reading the
// period without a lock let ingest count into a period after its close
// committed, so the tokens were in no period_totals revision and no re-close.
func TestIngest_WaitsForCloseInFlight(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	at := time.Now().UTC()
	tenant := newTenant()
	start := domain.MonthStart(at)
	seedTenant(t, ctx, d, tenant, start)
	require.NoError(t, exec(ctx, d.system, `UPDATE usage_periods SET status = 'closing' WHERE tenant_id = $1`, tenant))

	locked := make(chan struct{})
	closerDone := make(chan error, 1)
	go func() {
		closerDone <- d.system.WithTx(ctx, pgcommon.TxOptions{}, func(ctx context.Context, tx pgcommon.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT 1 FROM usage_periods WHERE tenant_id = $1 FOR UPDATE`, tenant); err != nil {
				return err
			}
			close(locked)
			time.Sleep(700 * time.Millisecond) // the close computes its totals
			_, err := tx.Exec(ctx, `UPDATE usage_periods SET status = 'closed' WHERE tenant_id = $1`, tenant)
			return err
		})
	}()
	<-locked

	res, err := ingestService(t, d, at).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, at.Add(-time.Minute), 10, domain.PayerTenant)})
	require.NoError(t, err)
	require.NoError(t, <-closerDone)
	assert.Equal(t, 1, res.Late, "the record is late once the close committed")
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_events WHERE tenant_id = $1 AND late`, tenant))
	assert.Zero(t, queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_counters WHERE tenant_id = $1`, tenant),
		"no counter moves in a closed period")
}
