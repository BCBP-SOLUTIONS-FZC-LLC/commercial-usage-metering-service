package unit

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

func TestPeriods(t *testing.T) {
	at := time.Date(2026, 11, 18, 13, 5, 0, 0, time.FixedZone("IST", 19800))
	p := domain.MonthlyPeriodFor(at)
	assert.Equal(t, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), p.Start)
	assert.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), p.End)
	assert.Equal(t, domain.PeriodMonthly, p.Kind)
	assert.True(t, p.Contains(at))
	assert.False(t, p.Contains(p.End))

	dec := domain.MonthlyPeriodFor(time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC))
	assert.Equal(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), dec.End, "year rollover")

	conv := domain.ConversionSplit(at)
	assert.Equal(t, at.UTC(), conv.Start)
	nano := time.Date(2026, 11, 18, 9, 30, 0, 123456789, time.UTC)
	assert.Equal(t, time.Date(2026, 11, 18, 9, 30, 0, 123456000, time.UTC), domain.ConversionSplit(nano).Start,
		"microseconds, as Postgres stores it")
	assert.Equal(t, p.End, conv.End)
	assert.Equal(t, domain.PeriodConversionSplit, conv.Kind)
	assert.Equal(t, p.Start, conv.Month())
}

func TestPeriodStatusTransitions(t *testing.T) {
	assert.NoError(t, domain.NextStatus(domain.PeriodOpen, domain.PeriodClosing))
	assert.NoError(t, domain.NextStatus(domain.PeriodClosing, domain.PeriodClosing), "resumable")
	assert.NoError(t, domain.NextStatus(domain.PeriodClosing, domain.PeriodClosed))
	for _, bad := range [][2]domain.PeriodStatus{
		{domain.PeriodOpen, domain.PeriodClosed}, {domain.PeriodClosed, domain.PeriodOpen},
		{domain.PeriodClosed, domain.PeriodClosing}, {domain.PeriodOpen, domain.PeriodOpen},
	} {
		assert.ErrorIs(t, domain.NextStatus(bad[0], bad[1]), domain.ErrInvalidTransition, "%v", bad)
	}
}

// USG-INV-8: the request id is a stable RFC 9562 UUID v5 of the §8.6 step 4 name.
func TestSettlementRequestID(t *testing.T) {
	ns := uuid.NewSHA1(uuid.NameSpaceURL, []byte("urn:bcbp:commercial-usage-metering:addon-settlement"))
	assert.Equal(t, ns.String(), domain.SettlementNamespace, "NS_USAGE is derived as documented")

	tenant := "6F9C1B2E-0000-4000-8000-000000000001"
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	id := domain.SettlementRequestID(tenant, start, domain.SettlementPeriodClose, 1)
	want := uuid.NewSHA1(ns, []byte("6f9c1b2e-0000-4000-8000-000000000001|2026-11-01T00:00:00Z|period_close|1"))
	assert.Equal(t, want.String(), id)
	parsed, err := uuid.Parse(id)
	require.NoError(t, err)
	assert.Equal(t, uuid.Version(5), parsed.Version())

	// Same inputs, same id, whatever the time zone of period_start.
	assert.Equal(t, id, domain.SettlementRequestID(tenant, start.In(time.FixedZone("X", 3600)), domain.SettlementPeriodClose, 1))
	// Any input change gives another id.
	assert.NotEqual(t, id, domain.SettlementRequestID(tenant, start, domain.SettlementPeriodClose, 2))
	assert.NotEqual(t, id, domain.SettlementRequestID(tenant, start, domain.SettlementPackExpiry, 1))
	// A conversion split starts at the envelope time. The id is derived at
	// Postgres precision, so the in-memory moment and the stored one agree.
	conv := time.Date(2026, 11, 18, 9, 30, 0, 123456789, time.UTC)
	assert.Equal(t, domain.SettlementRequestID(tenant, conv, domain.SettlementPeriodClose, 1),
		domain.SettlementRequestID(tenant, conv.Truncate(time.Microsecond), domain.SettlementPeriodClose, 1))
	assert.NotEqual(t, domain.SettlementRequestID(tenant, conv, domain.SettlementPeriodClose, 1),
		domain.SettlementRequestID(tenant, conv.Truncate(time.Second), domain.SettlementPeriodClose, 1))
}

func TestEntitlementState(t *testing.T) {
	for in, want := range map[string]domain.EntitlementState{
		"active": domain.EntitlementActive, "trial": domain.EntitlementActive, "provisioning": domain.EntitlementActive,
		"read_only": domain.EntitlementReadOnly, "grace_period": domain.EntitlementGracePeriod,
		"suspended": domain.EntitlementSuspended, "offboarded": domain.EntitlementOffboarded,
	} {
		got, err := domain.ParseEntitlementState(in)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	for s, renders := range map[domain.EntitlementState]bool{
		domain.EntitlementActive: true, domain.EntitlementReadOnly: true, domain.EntitlementGracePeriod: true,
		domain.EntitlementSuspended: false, domain.EntitlementOffboarded: false,
	} {
		assert.Equal(t, renders, s.Renders(), s)
	}
	_, err := domain.ParseEntitlementState("gone")
	assert.ErrorIs(t, err, domain.ErrInvalidEntitlements)
}

func TestEffectiveLimitsValidate(t *testing.T) {
	ok := domain.EffectiveLimits{Version: 1, TokenQuota: lim(10), AddonBalance: 4, APIRateRPS: 5}
	assert.NoError(t, ok.Validate())
	assert.NoError(t, domain.EffectiveLimits{APIRateRPS: 1}.Validate(), "unlimited everything")
	for name, e := range map[string]domain.EffectiveLimits{
		"negative version":     {Version: -1},
		"negative quota":       {TokenQuota: lim(-1)},
		"negative balance":     {TokenQuota: lim(10), AddonBalance: -1},
		"balance on unlimited": {AddonBalance: 1},
		"balance above value":  {TokenQuota: lim(10), AddonBalance: 11},
		"negative budget":      {APIBudget: lim(-1)},
		"negative rps":         {APIRateRPS: -1},
	} {
		assert.ErrorIs(t, e.Validate(), domain.ErrInvalidEntitlements, name)
	}
}
