package unit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

func account(t *testing.T, in domain.AddonInputs) domain.AddonAccount {
	t.Helper()
	acc, err := in.Account()
	require.NoError(t, err)
	return acc
}

// §14.1 Add-on: the worked example of §8.5, row by row (Pro, base 5,000,000; one 1,000,000 pack).
func TestAddon_WorkedExample(t *testing.T) {
	rows := []struct {
		name               string
		in                 domain.AddonInputs
		ceiling, a, n, con int64
	}{
		{"pack bought", domain.AddonInputs{V: lim(6_000_000), Bal: 1_000_000, U: 4_900_000}, 6_000_000, 0, 0, 0},
		{"mid-month settlement due", domain.AddonInputs{V: lim(6_000_000), Bal: 1_000_000, U: 5_400_000}, 6_000_000, 400_000, 400_000, 400_000},
		{"after ENT-I3 recorded", domain.AddonInputs{V: lim(5_600_000), Bal: 600_000, S: 400_000, Sc: 400_000, U: 5_400_000}, 6_000_000, 400_000, 0, 400_000},
		{"pack expired", domain.AddonInputs{V: lim(5_000_000), Bal: 0, S: 400_000, Sc: 400_000, U: 5_400_000}, 5_400_000, 400_000, 0, 400_000},
	}
	for _, r := range rows {
		acc := account(t, r.in)
		require.NotNil(t, acc.Ceiling, r.name)
		assert.Equal(t, r.ceiling, *acc.Ceiling, r.name+": L")
		assert.Equal(t, r.a, acc.Used, r.name+": A")
		assert.Equal(t, r.n, acc.Unsettled, r.name+": N")
		assert.Equal(t, r.con, acc.Consumed, r.name+": addon_consumed")
		assert.Equal(t, int64(5_000_000), acc.Base, r.name+": Base")
	}
	// The expired row: the tenant is at its limit, so the quota evaluation says exceeded.
	acc := account(t, rows[3].in)
	assert.Equal(t, domain.QuotaExceeded, evalFrom(domain.QuotaNone, lim(6_000_000), 5_400_000, acc.Ceiling).Counter.State)
}

// §14.1 Add-on: settlement then close → the close reports N = 0; addon_consumed = 400,000.
func TestAddon_SettlementThenClose(t *testing.T) {
	acc := account(t, domain.AddonInputs{V: lim(5_600_000), Bal: 600_000, S: 400_000, Sc: 400_000, U: 5_400_000})
	assert.Zero(t, acc.Unsettled)
	assert.Equal(t, int64(400_000), acc.Consumed)
}

// §14.1 Add-on: upgrade after add-on use → A drops, S kept (UM-D1).
func TestAddon_UpgradeAfterUse(t *testing.T) {
	// 400,000 reported under base 5,000,000; then an upgrade to base 10,000,000.
	acc := account(t, domain.AddonInputs{V: lim(10_600_000), Bal: 600_000, S: 400_000, Sc: 400_000, U: 5_400_000})
	assert.Zero(t, acc.Used, "A drops to 0 under the new base")
	assert.Zero(t, acc.Unsettled)
	assert.Equal(t, int64(400_000), acc.Consumed, "what was reported is never taken back")
}

// §14.1 Ceiling: a shortfall (reported 400,000, covered 250,000) → expected V + 250,000.
func TestAddon_ShortfallCeilingUsesCovered(t *testing.T) {
	acc := account(t, domain.AddonInputs{V: lim(5_000_000), S: 400_000, Sc: 250_000, U: 5_400_000})
	assert.Equal(t, int64(5_250_000), *acc.Ceiling)
	assert.Equal(t, int64(400_000), acc.Consumed, "S still drives addon_consumed")
}

// A pending settlement adds nothing to the ceiling until Entitlements records it.
func TestAddon_PendingSettlementNotInCeiling(t *testing.T) {
	acc := account(t, domain.AddonInputs{V: lim(6_000_000), Bal: 1_000_000, S: 400_000, Sc: 0, U: 5_400_000})
	assert.Equal(t, int64(6_000_000), *acc.Ceiling)
	assert.Zero(t, acc.Unsettled, "already reported")
}

// §14.1 Add-on: trial tenant: base = trial profile; the drawdown is reported the same way.
func TestAddon_Trial(t *testing.T) {
	trial := domain.EffectiveLimits{TokenQuota: lim(600_000), AddonBalance: 500_000, APIRateRPS: 5}
	acc := account(t, trial.Addon(0, 0, 300_000))
	assert.Equal(t, int64(100_000), acc.Base)
	assert.Equal(t, int64(200_000), acc.Unsettled)
}

// Unlimited quota: no add-on consumption; the ceiling is unlimited.
func TestAddon_Unlimited(t *testing.T) {
	acc := account(t, domain.AddonInputs{U: 1 << 40})
	assert.Nil(t, acc.Ceiling)
	assert.Zero(t, acc.Used)
	assert.Zero(t, acc.Unsettled)
	acc = account(t, domain.AddonInputs{S: 300, Sc: 300})
	assert.Equal(t, int64(300), acc.Consumed, "a past report stands")
}

func TestAddon_InvalidInputs(t *testing.T) {
	for name, in := range map[string]domain.AddonInputs{
		"negative usage":         {V: lim(10), U: -1},
		"negative balance":       {V: lim(10), Bal: -1},
		"covered above reported": {V: lim(10), S: 1, Sc: 2},
		"negative quota":         {V: lim(-1)},
		"balance above quota":    {V: lim(10), Bal: 11},
		"balance on unlimited":   {Bal: 1},
	} {
		_, err := in.Account()
		assert.ErrorIs(t, err, domain.ErrInvalidAddonInputs, name)
	}
}
