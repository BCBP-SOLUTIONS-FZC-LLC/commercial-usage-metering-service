package domain

import (
	"encoding/json"
	"fmt"
	"time"
)

// CloseInputs is what closing (or re-closing) one tenant's period reads
// (LLD §8.6 step 3, §9.4).
type CloseInputs struct {
	TenantID string
	Period   Period
	Revision int // 1 for the close; latest + 1 for a re-close

	UsedTenant   int64 // usage_counters.used_tenant (llm_tokens)
	LateTokens   int64 // Σ tenant-paid tokens of late records (§9.4)
	Corrections  int64 // Σ usage_corrections.delta (llm_tokens)
	UsedPlatform int64 // payer=platform, never counted (USG-INV-4)
	APIRequests  int64 // the final API sample (§8.2 step 4)
	// APICorrections is Σ usage_corrections.delta for api_requests (UM-O4).
	APICorrections int64

	// Limits is the last ENT-I1 read; LimitKnown is false when none exists
	// (the period is closed with null limits and no add-on accounting).
	Limits     EffectiveLimits
	LimitKnown bool
	PlanCode   string
	IsTrial    bool
	// TrialProfile is the profile of a trial period (nil when not trial).
	TrialProfile *string

	S          int64 // Σ tokens_reported, pending + recorded (§8.5)
	Sc         int64 // Σ tokens_covered, recorded
	SettledMid int64 // Σ tokens_reported of pack_expiry settlements (§8.7)

	// Re-close (§9.4): the add-on base and capacity fixed at the first close.
	// C = Bal + S does not change when a later drawdown moves Bal into S.
	Reclose         bool
	BaseAtClose     *int64
	CapacityAtClose int64
	// LimitsAtClose are the limits of the latest revision: a re-close reports
	// the limits that applied in the period, never today's (§4.2.5).
	LimitsAtClose *ClosedLimits

	DrawdownEnabled bool // FEATURE_ADDON_DRAWDOWN
	IngestComplete  bool
	RunID           string
	ClosedAt        time.Time
}

// PeriodTotals is one period_totals row (§4.2.5) and what it reports.
type PeriodTotals struct {
	TenantID           string
	Period             Period
	Revision           int
	PlanCode           string
	IsTrial            bool
	TrialProfile       *string
	TokensTotal        int64
	LateTokens         int64 // the late tokens included (carried to a re-close, B-62)
	TokensPlatform     int64
	APIRequestsTotal   int64
	BaseTokenQuota     *int64
	AddonCapacity      int64
	AddonConsumed      int64
	AddonSettledMid    int64
	Limits             ClosedLimits
	EntitlementVersion int64
	CorrectionsTotal   int64
	IngestComplete     bool
	RunID              string
	ClosedAt           time.Time

	// Unsettled is N: what a new settlement reports now (0 = no ENT-I3 call).
	Unsettled int64
}

// ClosedLimits is the limits object of period_totals and UsagePeriodClosed
// (§7.2.4). Nil values are unlimited.
type ClosedLimits struct {
	LLMTokenQuotaMonthly    *int64 `json:"llm_token_quota_monthly"`
	BaseTokenQuota          *int64 `json:"base_token_quota"`
	APIRequestBudgetMonthly *int64 `json:"api_request_budget_monthly"`
	APIRateLimitRPS         *int64 `json:"api_rate_limit_rps"`
	ModelTier               string `json:"model_tier,omitempty"`
	EntitlementVersion      int64  `json:"entitlement_version"`
}

// MarshalJSON writes {} when no ENT-I1 read exists (EntitlementVersion 0),
// so the keys are absent rather than null, which would read as unlimited
// (§7.2.4, B-43).
func (l ClosedLimits) MarshalJSON() ([]byte, error) {
	if l.EntitlementVersion == 0 && l.LLMTokenQuotaMonthly == nil && l.APIRateLimitRPS == nil {
		return []byte("{}"), nil
	}
	type plain ClosedLimits
	return json.Marshal(plain(l))
}

// ComputeClose applies §8.5 at the close (or a re-close, §9.4):
// tokens_total = used + late + corrections; A, N and addon_consumed from the
// add-on account. With FEATURE_ADDON_DRAWDOWN off, addon_consumed is 0 and
// nothing is settled (§12). Nothing reported is ever taken back
// (addon_consumed ≥ S, USG-INV-8).
func ComputeClose(in CloseInputs) (PeriodTotals, error) {
	tokens := max(0, in.UsedTenant+in.LateTokens+in.Corrections)
	t := PeriodTotals{
		TenantID: in.TenantID, Period: in.Period, Revision: in.Revision,
		PlanCode: in.PlanCode, IsTrial: in.IsTrial, TrialProfile: in.TrialProfile,
		TokensTotal: tokens, LateTokens: in.LateTokens, TokensPlatform: in.UsedPlatform, APIRequestsTotal: max(0, in.APIRequests+in.APICorrections),
		AddonSettledMid: in.SettledMid, CorrectionsTotal: in.Corrections,
		IngestComplete: in.IngestComplete, RunID: in.RunID, ClosedAt: in.ClosedAt,
	}
	if in.Revision < 1 {
		return PeriodTotals{}, fmt.Errorf("revision %d: must be ≥ 1", in.Revision)
	}
	if in.Reclose && in.LimitsAtClose != nil {
		t.Limits, t.EntitlementVersion = *in.LimitsAtClose, in.LimitsAtClose.EntitlementVersion
		t.BaseTokenQuota, t.AddonCapacity = in.BaseAtClose, in.CapacityAtClose
		var used int64
		if in.BaseAtClose != nil {
			used = min(in.CapacityAtClose, max(0, tokens-*in.BaseAtClose))
		}
		t.AddonConsumed = in.S
		if in.DrawdownEnabled {
			t.Unsettled, t.AddonConsumed = max(0, used-in.S), max(used, in.S)
		}
		return t, nil
	}
	if !in.LimitKnown {
		t.AddonCapacity, t.AddonConsumed = in.S, in.S
		return t, nil
	}
	e := in.Limits
	rps := e.APIRateRPS
	t.EntitlementVersion = e.Version
	t.Limits = ClosedLimits{APIRequestBudgetMonthly: e.APIBudget, APIRateLimitRPS: &rps, ModelTier: e.ModelTier, EntitlementVersion: e.Version}

	var used, capacity int64
	switch {
	case in.Reclose:
		capacity = in.CapacityAtClose
		t.BaseTokenQuota = in.BaseAtClose
		if in.BaseAtClose != nil {
			used = min(capacity, max(0, tokens-*in.BaseAtClose))
		}
		if e.TokenQuota != nil {
			l := *e.TokenQuota + in.Sc
			t.Limits.LLMTokenQuotaMonthly = &l
		}
	default:
		acc, err := (AddonInputs{V: e.TokenQuota, Bal: e.AddonBalance, S: in.S, Sc: in.Sc, U: tokens}).Account()
		if err != nil {
			return PeriodTotals{}, err
		}
		capacity, used = acc.Capacity, acc.Used
		t.Limits.LLMTokenQuotaMonthly = acc.Ceiling
		if e.TokenQuota != nil {
			base := acc.Base
			t.BaseTokenQuota = &base
		}
	}
	t.Limits.BaseTokenQuota = t.BaseTokenQuota
	t.AddonCapacity = capacity
	if !in.DrawdownEnabled {
		t.AddonConsumed = in.S // 0 while off: nothing is ever reported
		return t, nil
	}
	t.Unsettled = max(0, used-in.S)
	t.AddonConsumed = max(used, in.S)
	return t, nil
}

// UsagePeriodClosedPayload is UsagePeriodClosed (§7.2.4, BL-OQ-24).
type UsagePeriodClosedPayload struct {
	TenantID         string       `json:"tenant_id"`
	PeriodStart      time.Time    `json:"period_start"`
	PeriodEnd        time.Time    `json:"period_end"`
	TokensTotal      int64        `json:"tokens_total"`
	APIRequestsTotal int64        `json:"api_requests_total"`
	AddonConsumed    int64        `json:"addon_consumed"`
	Limits           ClosedLimits `json:"limits"`
	PeriodKind       PeriodKind   `json:"period_kind"`
	Revision         int          `json:"revision"`
	TokensPlatform   int64        `json:"tokens_platform"`
	IsTrial          bool         `json:"is_trial"`
	PlanCode         *string      `json:"plan_code"`
	IngestComplete   bool         `json:"ingest_complete"`
	CloseRunID       string       `json:"close_run_id"`
}

// PeriodClosedEvent builds UsagePeriodClosed for a totals row. With the
// settlement made at this close counted in (N), addon_consumed is final.
func PeriodClosedEvent(t PeriodTotals) Event {
	var plan *string
	if t.PlanCode != "" {
		p := t.PlanCode
		plan = &p
	}
	return Event{Type: EventTypePeriodClosed, TenantID: t.TenantID, Payload: UsagePeriodClosedPayload{
		TenantID: t.TenantID, PeriodStart: t.Period.Start.UTC(), PeriodEnd: t.Period.End.UTC(),
		TokensTotal: t.TokensTotal, APIRequestsTotal: t.APIRequestsTotal, AddonConsumed: t.AddonConsumed,
		Limits: t.Limits, PeriodKind: t.Period.Kind, Revision: t.Revision, TokensPlatform: t.TokensPlatform,
		IsTrial: t.IsTrial, PlanCode: plan, IngestComplete: t.IngestComplete, CloseRunID: t.RunID,
	}}
}

// PeriodIsTrial says whether a period was trial (B-63): a period that ends
// at or before the conversion moment was trial, one that starts at or after
// it was not; otherwise (no conversion) the tenant's current flag decides.
func PeriodIsTrial(p Period, convertedAt *time.Time, current bool) bool {
	switch {
	case convertedAt == nil:
		return current
	case !p.End.After(*convertedAt):
		return true
	case !p.Start.Before(*convertedAt):
		return false
	}
	return current
}
