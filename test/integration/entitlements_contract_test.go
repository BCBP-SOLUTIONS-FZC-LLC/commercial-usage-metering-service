//go:build integration

// Package integration holds cross-layer tests against real services.
//
// entitlements_contract_test.go is the ENT-I1 / ENT-I3 contract test of LLD
// §18.7: this service's client against a real Entitlements with its migrated
// database, seeded directly. It runs when these are set, and skips otherwise:
//
//	ENTITLEMENTS_CONTRACT_URL    a running Entitlements, e.g. http://localhost:18090
//	ENTITLEMENTS_CONTRACT_DB     its database as a superuser, for seeding
//	ENTITLEMENTS_CONTRACT_TOKEN  x-service-token for a dev (no mesh) instance
//
// Locally: start Entitlements' docker compose stack from its origin/main (see
// .claude/CLAUDE.md, "Contract test"), then make test-integration.
package integration

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/entitlementsclient"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

type contract struct {
	client *entitlementsclient.Client
	db     *pgcommon.Pool
	seen   *outcomes
}

type outcomes struct {
	mu   sync.Mutex
	list []string
}

func (o *outcomes) add(route, outcome string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.list = append(o.list, route+"/"+outcome)
}

func newContract(t *testing.T) *contract {
	t.Helper()
	url, dsn := os.Getenv("ENTITLEMENTS_CONTRACT_URL"), os.Getenv("ENTITLEMENTS_CONTRACT_DB")
	if url == "" || dsn == "" {
		t.Skip("ENTITLEMENTS_CONTRACT_URL and ENTITLEMENTS_CONTRACT_DB not set: no live Entitlements to test the contract against")
	}
	seen := &outcomes{}
	c, err := entitlementsclient.New(entitlementsclient.Config{
		BaseURL:      url,
		Timeout:      10 * time.Second,
		ServiceToken: os.Getenv("ENTITLEMENTS_CONTRACT_TOKEN"),
		Observe:      seen.add,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgcommon.NewPool(ctx, pgcommon.Config{DSN: dsn, PoolName: "contract"})
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return &contract{client: c, db: pool, seen: seen}
}

func (c *contract) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	require.NoError(t, pgcommon.RunInTx(context.Background(), c.db, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	}))
}

func (c *contract) count(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, pgcommon.RunInTx(context.Background(), c.db, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, sql, args...).Scan(&n)
	}))
	return n
}

// seedSnapshot writes the effective set Entitlements serves on ENT-I1.
func (c *contract) seedSnapshot(t *testing.T, tenant string, version int64, limits string) {
	t.Helper()
	c.exec(t, `INSERT INTO entitlement_snapshots (tenant_id, version, plan, state, model_tier, limits, cause)
		VALUES ($1, $2, 'pro', 'active', 'standard', $3::jsonb, 'manual_recompute')`, tenant, version, limits)
}

// seedPack writes an active add-on pack (the ENT-I3 drawdown source).
func (c *contract) seedPack(t *testing.T, tenant string, tokens int64) {
	t.Helper()
	c.exec(t, `INSERT INTO quota_addons (tenant_id, limit_key, total_tokens, remaining_tokens, granted_by, reason, status)
		VALUES ($1, 'llm_token_quota_monthly', $2, $2, $3, 'contract test', 'active')`, tenant, tokens, uuid.NewString())
}

const proLimits = `{
  "llm_token_quota_monthly": {"value": 6000000, "addon_balance": 1000000},
  "api_request_budget_monthly": {"value": 100000},
  "api_rate_limit_rps": {"value": 20},
  "tender_limit": {"value": null},
  "workflow_template_limit": {"value": 10}
}`

// ENT-I1 §18.1.1: unknown tenant is 404 NOT_FOUND → ErrTenantUnknown.
func TestContract_ENTI1_UnknownTenant(t *testing.T) {
	c := newContract(t)
	_, err := c.client.EffectiveLimits(context.Background(), uuid.NewString())
	assert.ErrorIs(t, err, domain.ErrTenantUnknown)
	assert.Equal(t, []string{"ent_i1/not_found"}, c.seen.list)
}

// ENT-I1: the as-built body decodes to what this service reads, incl. addon_balance (EN-4).
func TestContract_ENTI1_EffectiveSet(t *testing.T) {
	c := newContract(t)
	tenant := uuid.NewString()
	c.seedSnapshot(t, tenant, 7, proLimits)

	l, err := c.client.EffectiveLimits(context.Background(), tenant)
	require.NoError(t, err)
	assert.Equal(t, int64(7), l.Version)
	assert.Equal(t, domain.EntitlementActive, l.State)
	assert.Equal(t, "pro", l.PlanCode)
	assert.Equal(t, "standard", l.ModelTier)
	assert.Equal(t, int64(6_000_000), *l.TokenQuota)
	assert.Equal(t, int64(1_000_000), l.AddonBalance)
	assert.Equal(t, int64(100_000), *l.APIBudget)
	assert.Equal(t, int64(20), l.APIRateRPS)
}

// ENT-I3 §18.1.2: a drawdown is recorded once per request_id, also under
// concurrent replays, and answers the covered amount.
func TestContract_ENTI3_DrawdownIdempotent(t *testing.T) {
	c := newContract(t)
	tenant := uuid.NewString()
	c.seedSnapshot(t, tenant, 1, proLimits)
	c.seedPack(t, tenant, 1_000_000)
	start := domain.MonthStart(time.Now())
	d := domain.Drawdown{
		TenantID: tenant, PeriodStart: start, Tokens: 400_000,
		RequestID: domain.SettlementRequestID(tenant, start, domain.SettlementPeriodClose, 1),
	}

	first, err := c.client.RecordDrawdown(context.Background(), d)
	require.NoError(t, err)
	assert.Equal(t, int64(400_000), first.TokensCovered)

	// Two concurrent replays with the same id: both answer the recorded drawdown.
	var wg sync.WaitGroup
	results := make([]domain.DrawdownResult, 2)
	errs := make([]error, 2)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = c.client.RecordDrawdown(context.Background(), d)
		}(i)
	}
	wg.Wait()
	for i := range results {
		require.NoError(t, errs[i])
		assert.Equal(t, first.DrawdownID, results[i].DrawdownID, "replay %d returns the same drawdown", i)
	}
	assert.Equal(t, int64(600_000), c.count(t,
		`SELECT remaining_tokens FROM quota_addons WHERE tenant_id = $1`, tenant), "the pack is drawn once")
}

// ENT-I3: a draw beyond the remaining balance is a shortfall, not an error;
// the response carries the covered amount (ENT-D9), which the ceiling adds back (Sc).
func TestContract_ENTI3_ShortfallAnswersCovered(t *testing.T) {
	c := newContract(t)
	tenant := uuid.NewString()
	c.seedSnapshot(t, tenant, 1, proLimits)
	c.seedPack(t, tenant, 250_000)
	start := domain.MonthStart(time.Now())
	res, err := c.client.RecordDrawdown(context.Background(), domain.Drawdown{
		TenantID: tenant, PeriodStart: start, Tokens: 400_000,
		RequestID: domain.SettlementRequestID(tenant, start, domain.SettlementPeriodClose, 1),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(250_000), res.TokensCovered)
}
