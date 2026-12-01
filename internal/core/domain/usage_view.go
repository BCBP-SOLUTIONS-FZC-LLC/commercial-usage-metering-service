package domain

import "time"

// UsageView is UM-T1 and UM-I1 (LLD §5.4): the open period's consumption
// against the tenant's limits.
type UsageView struct {
	TenantID  string        `json:"tenant_id"`
	Period    ViewPeriod    `json:"period"`
	ModelTier string        `json:"model_tier,omitempty"`
	Resources ViewResources `json:"resources"`
	Freshness ViewFreshness `json:"freshness"`
}

// ViewPeriod is the open period.
type ViewPeriod struct {
	Start time.Time  `json:"start"`
	End   time.Time  `json:"end"`
	Kind  PeriodKind `json:"kind"`
}

// ViewResources holds both metered resources.
type ViewResources struct {
	LLMTokens   TokenUsage `json:"llm_tokens"`
	APIRequests APIUsage   `json:"api_requests"`
}

// TokenUsage is the llm_tokens block.
type TokenUsage struct {
	Used       int64       `json:"used"`
	Limit      *int64      `json:"limit"`
	Remaining  *int64      `json:"remaining"`
	Unlimited  bool        `json:"unlimited"`
	Status     string      `json:"status"`
	PlanQuota  *PlanQuota  `json:"plan_quota,omitempty"`
	Addon      *AddonUsage `json:"addon,omitempty"`
	Activation Activation  `json:"activation"`
}

// PlanQuota is the base part of the token limit.
type PlanQuota struct {
	Limit int64 `json:"limit"`
	Used  int64 `json:"used"`
}

// AddonUsage is the add-on part of the token limit (§8.5).
type AddonUsage struct {
	Capacity          int64 `json:"capacity"`
	Used              int64 `json:"used"`
	BalanceRemaining  int64 `json:"balance_remaining"`
	SettledThisPeriod int64 `json:"settled_this_period"`
}

// APIUsage is the api_requests block.
type APIUsage struct {
	Used         int64      `json:"used"`
	Limit        *int64     `json:"limit"`
	Remaining    *int64     `json:"remaining"`
	Unlimited    bool       `json:"unlimited"`
	RateLimitRPS int64      `json:"rate_limit_rps"`
	Status       string     `json:"status"`
	SampledAt    *time.Time `json:"sampled_at"`
	Activation   Activation `json:"activation"`
}

// Activation tells whether the enforcement point runs the latest limits:
// active when the acknowledged version ≥ the latest ENT-I1 version read. For
// llm_tokens "acknowledged" is the ceiling read back equal (§8.4.1).
type Activation struct {
	EntitlementVersion int64  `json:"entitlement_version"`
	ActiveVersion      *int64 `json:"active_version"`
	Active             bool   `json:"active"`
}

// ViewFreshness says how current the view is.
type ViewFreshness struct {
	AsOf             time.Time `json:"as_of"`
	IngestLagSeconds *int64    `json:"ingest_lag_seconds"`
}

// UsageViewInputs is what the view is computed from.
type UsageViewInputs struct {
	TenantID     string
	Period       Period
	Limits       EffectiveLimits
	LimitKnown   bool
	UsedTokens   int64
	UsedAPI      int64
	APISampledAt *time.Time
	S, Sc        int64  // reported and covered add-on tokens this period
	TokensAcked  *int64 // gateway_tokens acked_version
	APIAcked     *int64 // ingress_api acked_version
	IngestLag    *time.Duration
	Now          time.Time
	WarningPct   int
}

// usageStatus is ok, warning (≥ warning share), exceeded (≥ 100 %) or
// unlimited.
func usageStatus(used int64, limit *int64, warnPct int) string {
	switch {
	case limit == nil:
		return "unlimited"
	case used >= *limit:
		return "exceeded"
	case atLeastPct(used, *limit, int64(warnPct)):
		return "warning"
	}
	return "ok"
}

func remaining(used int64, limit *int64) *int64 {
	if limit == nil {
		return nil
	}
	r := max(0, *limit-used)
	return &r
}

func activation(version int64, acked *int64) Activation {
	return Activation{EntitlementVersion: version, ActiveVersion: acked, Active: acked != nil && *acked >= version}
}

// BuildUsageView computes UM-T1 (§5.4): limit = V + Sc (the ceiling
// Entitlements is expected to publish), plan quota = V − Bal, add-on
// capacity C = Bal + S, used A, balance remaining C − A (§8.5). With no ENT-I1 read yet the limits are unknown and
// shown as unlimited with activation inactive.
func BuildUsageView(in UsageViewInputs) UsageView {
	if in.WarningPct < 1 || in.WarningPct > 99 {
		in.WarningPct = DefaultWarningPct
	}
	e := in.Limits
	v := UsageView{
		TenantID:  in.TenantID,
		Period:    ViewPeriod{Start: in.Period.Start.UTC(), End: in.Period.End.UTC(), Kind: in.Period.Kind},
		ModelTier: e.ModelTier,
		Freshness: ViewFreshness{AsOf: in.Now.UTC()},
	}
	if in.IngestLag != nil {
		s := int64(in.IngestLag.Seconds())
		v.Freshness.IngestLagSeconds = &s
	}

	tok := TokenUsage{Used: in.UsedTokens, Activation: activation(e.Version, in.TokensAcked)}
	if in.LimitKnown && e.TokenQuota != nil {
		l := *e.TokenQuota + in.Sc
		tok.Limit = &l
		base := *e.TokenQuota - e.AddonBalance
		capacity := e.AddonBalance + in.S
		tok.PlanQuota = &PlanQuota{Limit: base, Used: min(in.UsedTokens, base)}
		used := min(capacity, max(0, in.UsedTokens-base))
		tok.Addon = &AddonUsage{Capacity: capacity, Used: used, BalanceRemaining: capacity - used, SettledThisPeriod: in.S}
	}
	tok.Unlimited = tok.Limit == nil
	tok.Remaining = remaining(in.UsedTokens, tok.Limit)
	tok.Status = usageStatus(in.UsedTokens, tok.Limit, in.WarningPct)
	v.Resources.LLMTokens = tok

	api := APIUsage{Used: in.UsedAPI, SampledAt: in.APISampledAt, Activation: activation(e.Version, in.APIAcked)}
	if in.LimitKnown {
		api.Limit, api.RateLimitRPS = e.APIBudget, e.APIRateRPS
	}
	api.Unlimited = api.Limit == nil
	api.Remaining = remaining(in.UsedAPI, api.Limit)
	api.Status = usageStatus(in.UsedAPI, api.Limit, in.WarningPct)
	v.Resources.APIRequests = api
	return v
}
