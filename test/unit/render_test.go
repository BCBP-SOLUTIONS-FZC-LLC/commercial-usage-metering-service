package unit

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

func i64(v int64) *int64 { return &v }

// §8.4 step 3: every number comes from ENT-I1; the ceiling is V + Sc.
func TestDesiredState(t *testing.T) {
	e := domain.EffectiveLimits{TenantID: tA, Version: 44, ModelTier: "standard",
		TokenQuota: i64(1_000_000), AddonBalance: 200_000, APIBudget: i64(50_000), APIRateRPS: 20}
	d := domain.DesiredState(e, 300_000)
	require.Len(t, d, 3)
	assert.Equal(t, domain.TargetGatewayTokens, d[0].Target)
	assert.Equal(t, int64(1_300_000), *d[0].Limit, "V + Sc")
	assert.JSONEq(t, `{"limit":1300000}`, string(d[0].JSON()))
	assert.JSONEq(t, `{"tier":"standard"}`, string(d[1].JSON()))
	assert.JSONEq(t, `{"rps":20,"budget":50000}`, string(d[2].JSON()))
	assert.Equal(t, int64(50_000), *d[2].ResourceLimit())
	assert.Equal(t, int64(1_300_000), *d[0].ResourceLimit())

	unlimited := domain.DesiredState(domain.EffectiveLimits{APIRateRPS: 5}, 99)
	assert.Nil(t, unlimited[0].Limit, "null V is unlimited, Sc ignored")
	assert.JSONEq(t, `{"limit":null}`, string(unlimited[0].JSON()))
	assert.JSONEq(t, `{"rps":5,"budget":null}`, string(unlimited[2].JSON()))

	assert.Equal(t, d[0].Hash(), domain.DesiredState(e, 300_000)[0].Hash(), "deterministic")
	assert.NotEqual(t, d[0].Hash(), domain.DesiredState(e, 300_001)[0].Hash())
	assert.Len(t, d[0].Hash(), 32)

	for _, v := range d {
		back, err := domain.ParseDesiredValue(v.Target, v.JSON())
		require.NoError(t, err)
		assert.Equal(t, v.Hash(), back.Hash(), v.Target)
	}
	_, err := domain.ParseDesiredValue(domain.TargetIngressAPI, []byte(`{`))
	assert.Error(t, err)
	assert.Equal(t, "null", string((domain.DesiredValue{Target: "other"}).JSON()), "unknown target encodes null")
}

func TestTargets(t *testing.T) {
	assert.False(t, domain.TargetGatewayTokens.Rendered(), "USG-INV-12: the ceiling is never rendered")
	assert.True(t, domain.TargetIngressAPI.Rendered())
	assert.True(t, domain.TargetGatewayModelTier.Rendered())
	assert.Equal(t, []domain.RenderTarget{domain.TargetGatewayModelTier, domain.TargetIngressAPI}, domain.RenderedTargets)
	assert.Equal(t, domain.TargetGatewayTokens, domain.TargetFor(domain.ResourceLLMTokens))
	assert.Equal(t, domain.TargetIngressAPI, domain.TargetFor(domain.ResourceAPIRequests))
}

// §8.4.1 step 2: an integer, the sentinel, or missing; anything else is an error.
func TestParseCeiling(t *testing.T) {
	o, err := domain.ParseCeiling("", false, "unlimited")
	require.NoError(t, err)
	assert.True(t, o.Missing)
	o, err = domain.ParseCeiling(" unlimited ", true, "unlimited")
	require.NoError(t, err)
	assert.True(t, o.Unlimited)
	o, err = domain.ParseCeiling("1300000", true, "unlimited")
	require.NoError(t, err)
	assert.Equal(t, int64(1_300_000), o.Value)
	for _, bad := range []string{"-1", "abc", "1.5", "unlimited"} {
		_, err := domain.ParseCeiling(bad, true, "")
		assert.Error(t, err, bad)
	}
	assert.JSONEq(t, `{"missing":true}`, string(domain.ObservedCeiling{Missing: true}.JSON()))
	assert.JSONEq(t, `{"limit":null}`, string(domain.ObservedCeiling{Unlimited: true}.JSON()))
	assert.JSONEq(t, `{"limit":7}`, string(domain.ObservedCeiling{Value: 7}.JSON()))
}

// §8.4.1 step 3 and step 6.
func TestCompareCeilingAndAdmits(t *testing.T) {
	val := func(v int64) domain.ObservedCeiling { return domain.ObservedCeiling{Value: v} }
	missing, unl := domain.ObservedCeiling{Missing: true}, domain.ObservedCeiling{Unlimited: true}
	cases := []struct {
		expected *int64
		observed domain.ObservedCeiling
		want     domain.MismatchKind
	}{
		{i64(100), val(100), domain.CeilingMatch},
		{i64(100), val(90), domain.CeilingLower},
		{i64(100), val(110), domain.CeilingHigher},
		{i64(100), missing, domain.CeilingMissing},
		{i64(100), unl, domain.CeilingHigher},
		{nil, unl, domain.CeilingMatch},
		{nil, val(100), domain.CeilingLower},
		{nil, missing, domain.CeilingMissing},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, domain.CompareCeiling(c.expected, c.observed), "%v %+v", c.expected, c.observed)
	}
	assert.Equal(t, []domain.MismatchKind{domain.CeilingLower, domain.CeilingHigher, domain.CeilingMissing}, domain.MismatchKinds)

	assert.True(t, val(101).Admits(100))
	assert.False(t, val(100).Admits(100), "at the ceiling: no headroom")
	assert.True(t, unl.Admits(1<<62))
	assert.False(t, missing.Admits(0), "missing is refused (fail-closed)")
}

// §7.3.3: the IAM events this service acts on.
func TestLifecycleKindOf(t *testing.T) {
	for typ, want := range map[string]domain.LifecycleKind{
		"TenantConverted": domain.LifecycleConverted, "TenantSuspended": domain.LifecycleSuspended,
		"TenantOffboarded": domain.LifecycleOffboarded,
	} {
		k, ok := domain.LifecycleKindOf(typ, "")
		assert.True(t, ok, typ)
		assert.Equal(t, want, k)
	}
	k, ok := domain.LifecycleKindOf("TenantReactivated", "operator")
	assert.True(t, ok)
	assert.Equal(t, domain.LifecycleReactivated, k)
	_, ok = domain.LifecycleKindOf("TenantReactivated", "billing")
	assert.False(t, ok, "Billing's reactivation arrives through Entitlements")
	_, ok = domain.LifecycleKindOf("TrialExpired", "")
	assert.False(t, ok)
	assert.True(t, domain.IsEntitlementsChanged("tenant_entitlements_changed"), "as built")
	assert.True(t, domain.IsEntitlementsChanged("TenantEntitlementsChanged"), "as the LLD names it")
	assert.False(t, domain.IsEntitlementsChanged("TenantPlanChanged"))
}

// §7.3.3: last-writer-wins on envelope time; offboarded is terminal (TM-2).
func TestDecideLifecycle(t *testing.T) {
	t0 := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	ev := func(k domain.LifecycleKind, at time.Time) domain.LifecycleEvent {
		return domain.LifecycleEvent{Kind: k, TenantID: tA, At: at}
	}
	d := domain.DecideLifecycle(domain.MeteringActive, nil, ev(domain.LifecycleSuspended, t0))
	assert.Equal(t, domain.LifecycleDecision{Apply: true, State: domain.MeteringSuspended}, d)

	d = domain.DecideLifecycle(domain.MeteringSuspended, &t0, ev(domain.LifecycleReactivated, t0.Add(time.Hour)))
	assert.Equal(t, domain.LifecycleDecision{Apply: true, State: domain.MeteringActive, Sync: true}, d)

	d = domain.DecideLifecycle(domain.MeteringActive, &t0, ev(domain.LifecycleSuspended, t0.Add(-time.Second)))
	assert.False(t, d.Apply, "older than the last applied event")

	d = domain.DecideLifecycle(domain.MeteringActive, &t0, ev(domain.LifecycleConverted, t0))
	assert.Equal(t, domain.LifecycleDecision{Apply: true, State: domain.MeteringActive, Sync: true}, d, "same time applies")

	d = domain.DecideLifecycle(domain.MeteringActive, nil, ev(domain.LifecycleOffboarded, t0))
	assert.Equal(t, domain.LifecycleDecision{Apply: true, State: domain.MeteringOffboarded, Sync: true}, d)

	d = domain.DecideLifecycle(domain.MeteringOffboarded, nil, ev(domain.LifecycleReactivated, t0.Add(time.Hour)))
	assert.False(t, d.Apply, "TM-2")
	assert.Equal(t, domain.MeteringOffboarded, d.State)
}

func TestValidTenantID(t *testing.T) {
	v, err := domain.ValidTenantID("AAAAAAAA-0000-4000-8000-000000000001")
	require.NoError(t, err)
	assert.Equal(t, "aaaaaaaa-0000-4000-8000-000000000001", v)
	_, err = domain.ValidTenantID("00000000-0000-0000-0000-000000000000")
	assert.Error(t, err, "the nil UUID is never a tenant")
	_, err = domain.ValidTenantID("x")
	assert.Error(t, err)
}

// §7.2.3.
func TestQuotaRestoredEvent(t *testing.T) {
	start := time.Date(2026, 11, 14, 9, 0, 0, 0, time.FixedZone("x", 3600))
	ev := domain.QuotaRestoredEvent(tA, domain.ResourceLLMTokens, i64(2000), start, domain.RestoreWindowReset, 45, true)
	assert.Equal(t, domain.EventTypeQuotaRestored, ev.Type)
	p := ev.Payload.(domain.QuotaRestoredPayload)
	assert.Equal(t, "conversion", *p.Detail)
	assert.Equal(t, start.UTC(), p.PeriodStart)
	assert.Equal(t, int64(45), p.EntitlementVersion)
	p = domain.QuotaRestoredEvent(tA, domain.ResourceAPIRequests, nil, start, domain.RestoreLimitRaised, 1, false).Payload.(domain.QuotaRestoredPayload)
	assert.Nil(t, p.Detail)
	assert.Nil(t, p.Limit)
}
