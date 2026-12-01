package unit

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

var nov = domain.MonthlyPeriodFor(time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC))

func proLimits(v, bal int64) domain.EffectiveLimits {
	return domain.EffectiveLimits{TenantID: tA, Version: 44, TokenQuota: &v, AddonBalance: bal, APIBudget: i64(2_500_000),
		APIRateRPS: 50, ModelTier: "standard", PlanCode: "pro"}
}

// §8.5 worked example, at close without a mid-period settlement: N = A.
func TestComputeClose_WorkedExample(t *testing.T) {
	in := domain.CloseInputs{TenantID: tA, Period: nov, Revision: 1, UsedTenant: 5_400_000, UsedPlatform: 120_440,
		APIRequests: 1_934_110, Limits: proLimits(6_000_000, 1_000_000), LimitKnown: true, PlanCode: "pro",
		DrawdownEnabled: true, IngestComplete: true, RunID: "run"}
	tot, err := domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Equal(t, int64(5_400_000), tot.TokensTotal)
	assert.Equal(t, int64(400_000), tot.Unsettled, "N = A")
	assert.Equal(t, int64(400_000), tot.AddonConsumed)
	assert.Equal(t, int64(1_000_000), tot.AddonCapacity)
	assert.Equal(t, int64(5_000_000), *tot.BaseTokenQuota)
	assert.Equal(t, int64(6_000_000), *tot.Limits.LLMTokenQuotaMonthly, "L = V + Sc")
	assert.Equal(t, int64(5_000_000), *tot.Limits.BaseTokenQuota)
	assert.Equal(t, int64(50), *tot.Limits.APIRateLimitRPS)
	assert.Equal(t, int64(44), tot.EntitlementVersion)

	// The same period after the mid-period pack-expiry settlement of 400,000
	// (Bal 600,000 → 0 after the forfeit): nothing left, consumed 400,000.
	in.Limits, in.S, in.Sc, in.SettledMid = proLimits(5_000_000, 0), 400_000, 400_000, 400_000
	tot, err = domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Zero(t, tot.Unsettled, "no ENT-I3 call")
	assert.Equal(t, int64(400_000), tot.AddonConsumed)
	assert.Equal(t, int64(400_000), tot.AddonSettledMid)
	assert.Equal(t, int64(5_400_000), *tot.Limits.LLMTokenQuotaMonthly)

	ev := domain.PeriodClosedEvent(tot)
	assert.Equal(t, domain.EventTypePeriodClosed, ev.Type)
	p := ev.Payload.(domain.UsagePeriodClosedPayload)
	assert.Equal(t, "pro", *p.PlanCode)
	assert.Equal(t, domain.PeriodMonthly, p.PeriodKind)
	assert.Equal(t, 1, p.Revision)
	assert.Equal(t, "run", p.CloseRunID)
}

// §12: with FEATURE_ADDON_DRAWDOWN off, addon_consumed is 0 and no ENT-I3.
func TestComputeClose_DrawdownOffUnlimitedUnknown(t *testing.T) {
	in := domain.CloseInputs{TenantID: tA, Period: nov, Revision: 1, UsedTenant: 5_400_000, Limits: proLimits(6_000_000, 1_000_000), LimitKnown: true}
	tot, err := domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Zero(t, tot.Unsettled)
	assert.Zero(t, tot.AddonConsumed)

	in.DrawdownEnabled, in.Limits = true, domain.EffectiveLimits{TenantID: tA, Version: 2, APIRateRPS: 1}
	tot, err = domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Nil(t, tot.Limits.LLMTokenQuotaMonthly, "unlimited")
	assert.Nil(t, tot.BaseTokenQuota)
	assert.Zero(t, tot.Unsettled, "unlimited: A = 0")

	in.LimitKnown, in.S = false, 0
	tot, err = domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Zero(t, tot.EntitlementVersion, "no ENT-I1 read: no limits")
	assert.Nil(t, tot.Limits.APIRateLimitRPS)
	b, err := json.Marshal(tot.Limits)
	require.NoError(t, err)
	assert.Equal(t, "{}", string(b), "keys absent, never null = unlimited (B-43)")
	b, err = json.Marshal(domain.ClosedLimits{EntitlementVersion: 3})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"llm_token_quota_monthly":null`, "a known unlimited quota is null")

	in.Corrections = -9_000_000
	tot, err = domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Zero(t, tot.TokensTotal, "never negative")

	in.Revision = 0
	_, err = domain.ComputeClose(in)
	assert.Error(t, err)

	in.Revision, in.LimitKnown = 1, true
	in.Limits = proLimits(10, 20) // addon_balance above value: invalid
	_, err = domain.ComputeClose(in)
	assert.Error(t, err)
}

// §9.4: a re-close uses the base and capacity fixed at the close; only the
// rise of A is reported again.
func TestComputeClose_Reclose(t *testing.T) {
	base := int64(5_000_000)
	in := domain.CloseInputs{TenantID: tA, Period: nov, Revision: 2, Reclose: true, BaseAtClose: &base, CapacityAtClose: 1_000_000,
		UsedTenant: 5_400_000, LateTokens: 100_000, S: 400_000, Sc: 400_000,
		Limits: proLimits(5_600_000, 600_000), LimitKnown: true, DrawdownEnabled: true}
	tot, err := domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Equal(t, int64(5_500_000), tot.TokensTotal)
	assert.Equal(t, int64(100_000), tot.Unsettled)
	assert.Equal(t, int64(500_000), tot.AddonConsumed)
	assert.Equal(t, int64(1_000_000), tot.AddonCapacity)
	assert.Equal(t, base, *tot.BaseTokenQuota)

	in.BaseAtClose = nil // unlimited at close
	tot, err = domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Zero(t, tot.Unsettled)
	assert.Equal(t, int64(400_000), tot.AddonConsumed, "never below what was reported")

	in.Limits.TokenQuota = nil
	in.Limits.AddonBalance = 0
	tot, err = domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Nil(t, tot.Limits.LLMTokenQuotaMonthly)
}

// §4.2.5: a re-close reports the limits of the period, not today's.
func TestComputeClose_RecloseKeepsLimitsAtClose(t *testing.T) {
	base := int64(5_000_000)
	l := int64(6_000_000)
	at := domain.ClosedLimits{LLMTokenQuotaMonthly: &l, BaseTokenQuota: &base, ModelTier: "standard", EntitlementVersion: 44}
	in := domain.CloseInputs{TenantID: tA, Period: nov, Revision: 2, Reclose: true, BaseAtClose: &base, CapacityAtClose: 1_000_000,
		LimitsAtClose: &at, UsedTenant: 5_500_000, S: 400_000, Limits: proLimits(9_000_000, 0), LimitKnown: true, DrawdownEnabled: true}
	tot, err := domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Equal(t, int64(44), tot.EntitlementVersion)
	assert.Equal(t, l, *tot.Limits.LLMTokenQuotaMonthly, "not the upgraded 9,000,000")
	assert.Equal(t, int64(100_000), tot.Unsettled)
	in.DrawdownEnabled, in.BaseAtClose = false, nil
	tot, err = domain.ComputeClose(in)
	require.NoError(t, err)
	assert.Equal(t, int64(400_000), tot.AddonConsumed)
	assert.Zero(t, tot.Unsettled)
}
