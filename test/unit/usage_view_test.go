package unit

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// UM-T1 (§5.4) on the §8.5 worked example: V = 6M with Bal = 1M; then
// after a mid-period settlement of S = 250k with Sc = 250k covered.
func TestBuildUsageView(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	lag := 14 * time.Second
	in := domain.UsageViewInputs{
		TenantID: "t", Period: domain.Period{Start: start, End: start.AddDate(0, 1, 0), Kind: domain.PeriodMonthly},
		Limits: domain.EffectiveLimits{Version: 43, TokenQuota: i64(6_000_000), AddonBalance: 1_000_000,
			APIBudget: i64(2_500_000), APIRateRPS: 50, ModelTier: "standard"},
		LimitKnown: true, UsedTokens: 5_400_000, UsedAPI: 812_004, TokensAcked: i64(43), APIAcked: i64(42),
		IngestLag: &lag, Now: start.AddDate(0, 0, 29),
	}
	v := domain.BuildUsageView(in)
	tok := v.Resources.LLMTokens
	assert.Equal(t, int64(6_000_000), *tok.Limit)
	assert.Equal(t, int64(600_000), *tok.Remaining)
	assert.Equal(t, "warning", tok.Status, "≥ 80 % with the default share")
	assert.Equal(t, domain.PlanQuota{Limit: 5_000_000, Used: 5_000_000}, *tok.PlanQuota)
	assert.Equal(t, domain.AddonUsage{Capacity: 1_000_000, Used: 400_000, BalanceRemaining: 600_000}, *tok.Addon,
		"§5.4 example: balance_remaining = C − A")
	assert.True(t, tok.Activation.Active)
	api := v.Resources.APIRequests
	assert.Equal(t, "ok", api.Status)
	assert.Equal(t, int64(1_687_996), *api.Remaining)
	assert.False(t, api.Activation.Active, "acked 42 < 43")
	assert.Equal(t, int64(14), *v.Freshness.IngestLagSeconds)
	assert.Equal(t, "standard", v.ModelTier)

	// After a settlement: Entitlements' value fell by the covered amount and
	// the ceiling adds it back (limit = V + Sc); capacity = Bal + S.
	in.Limits.TokenQuota, in.Limits.AddonBalance, in.S, in.Sc = i64(5_750_000), 750_000, 250_000, 250_000
	in.UsedTokens = 6_100_000
	tok = domain.BuildUsageView(in).Resources.LLMTokens
	assert.Equal(t, int64(6_000_000), *tok.Limit)
	assert.Equal(t, int64(0), *tok.Remaining)
	assert.Equal(t, "exceeded", tok.Status)
	assert.Equal(t, int64(1_000_000), tok.Addon.Capacity)
	assert.Equal(t, int64(1_000_000), tok.Addon.Used, "capped at capacity")
	assert.Zero(t, tok.Addon.BalanceRemaining)

	in.UsedTokens, in.WarningPct = 3_000_000, 50
	assert.Equal(t, "warning", domain.BuildUsageView(in).Resources.LLMTokens.Status, "QUOTA_WARNING_PCT honoured")
	in.UsedTokens = 1
	assert.Equal(t, "ok", domain.BuildUsageView(in).Resources.LLMTokens.Status)

	// Unlimited, and no ENT-I1 read yet.
	in.Limits.TokenQuota = nil
	tok = domain.BuildUsageView(in).Resources.LLMTokens
	assert.True(t, tok.Unlimited)
	assert.Equal(t, "unlimited", tok.Status)
	assert.Nil(t, tok.PlanQuota)
	in.Limits.TokenQuota, in.LimitKnown, in.TokensAcked, in.IngestLag = i64(10), false, nil, nil
	v = domain.BuildUsageView(in)
	assert.Nil(t, v.Resources.LLMTokens.Limit, "unknown limits shown as unlimited")
	assert.Nil(t, v.Resources.APIRequests.Limit)
	assert.False(t, v.Resources.LLMTokens.Activation.Active)
	assert.Nil(t, v.Freshness.IngestLagSeconds)
}

func TestCorrectionID(t *testing.T) {
	tenant := uuid.NewString()
	id := domain.CorrectionID(tenant, "k1")
	u, err := uuid.Parse(id)
	require.NoError(t, err)
	assert.Equal(t, uuid.Version(5), u.Version())
	assert.Equal(t, id, domain.CorrectionID(tenant, "k1"), "deterministic")
	assert.NotEqual(t, id, domain.CorrectionID(tenant, "k2"))
	assert.NotEqual(t, id, domain.CorrectionID(uuid.NewString(), "k1"), "per tenant")
	want := uuid.NewSHA1(uuid.MustParse(domain.CorrectionNamespace), []byte(tenant+"|k1")).String()
	assert.Equal(t, want, id)
	assert.Equal(t, domain.CorrectionNamespace,
		uuid.NewSHA1(uuid.NameSpaceURL, []byte("urn:bcbp:commercial-usage-metering:usage-correction")).String())
}

func TestParseMonth(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	m, err := service.ParseMonth("", now)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), m)
	m, err = service.ParseMonth("2026-10", now)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), m)
	for _, bad := range []string{"2027-01", "2026-1", "x"} {
		_, err = service.ParseMonth(bad, now)
		assert.ErrorIs(t, err, domain.ErrInvalidMonth, bad)
	}
}
