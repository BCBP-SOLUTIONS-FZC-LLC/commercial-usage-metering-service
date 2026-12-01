package domain

import (
	"errors"
	"math"
	"time"
)

// ErrMonthNotClosed: a period of the month is not closed yet, so the trial
// report waits for the next run (§8.13).
var ErrMonthNotClosed = errors.New("usage: month not fully closed")

// TrialPeriod is one trial period of a month, from its latest closed
// revision (period_totals with is_trial).
type TrialPeriod struct {
	TenantID        string
	PeriodStart     time.Time
	PlanCode        string
	TrialProfile    *string
	TokensTotal     int64  // tenant-paid tokens (U)
	BaseQuota       *int64 // null = unlimited
	AddonCapacity   int64  // C
	AddonConsumed   int64  // A
	ConvertedAt     *time.Time
	TokensByBackend map[string]int64
}

// TrialRow is one row of the report (§8.13): one per tenant in trial at any
// time in the month.
type TrialRow struct {
	TenantID                        string           `json:"tenant_id"`
	PlanCode                        string           `json:"plan_code"`
	TrialProfile                    *string          `json:"trial_profile"`
	TrialTokensTotal                int64            `json:"trial_tokens_total"`
	TrialProfileTokensUsed          int64            `json:"trial_profile_tokens_used"`
	AddonTokensUsed                 int64            `json:"addon_tokens_used"`
	SecondAllocation                bool             `json:"second_allocation"`
	TokensAfterBoundary             int64            `json:"tokens_after_boundary"`
	AddonsExhaustedBeforeConversion bool             `json:"addons_exhausted_before_conversion"`
	ConvertedAt                     *time.Time       `json:"converted_at"`
	TokensByBackend                 map[string]int64 `json:"tokens_by_backend"`
}

// TrialMetric is one P-4A metric with its review threshold.
type TrialMetric struct {
	Value     float64 `json:"value"`     // percent
	Threshold float64 `json:"threshold"` // percent
	Breached  bool    `json:"breached"`
}

// TrialThresholds are the P-4A metrics this service owns (§8.13).
type TrialThresholds struct {
	SecondAllocationTenants TrialMetric `json:"second_allocation_tenants_pct"`
	SecondAllocationTokens  TrialMetric `json:"second_allocation_tokens_pct"`
	// AddonExhausted: of all trial tenants (HLD P-4A), the share that used
	// all their add-on capacity and did not convert in the month. Capacity
	// includes granted packs, so this is an upper bound: Finance computes
	// P-4A from it with Billing's trial purchases (FN-E-2, option a).
	AddonExhausted   TrialMetric `json:"addon_exhausted_tenants_pct"`
	EnterpriseTokens TrialMetric `json:"enterprise_trial_tokens_pct"`
}

// EnterprisePlanCode marks Enterprise trials for the P-4A token share.
const EnterprisePlanCode = "enterprise"

func pct(n, d float64) float64 {
	if d == 0 {
		return 0
	}
	return math.Round(n/d*100*100) / 100
}

func metric(v, threshold float64) TrialMetric {
	return TrialMetric{Value: v, Threshold: threshold, Breached: v > threshold}
}

// BuildTrialReport computes the rows and metrics of a month from its trial
// periods and the tenants in trial the month before (P-4 second allocation).
// A tenant with more than one trial period in the month gets one row.
func BuildTrialReport(month time.Time, periods []TrialPeriod, prevTrial map[string]bool) ([]TrialRow, TrialThresholds) {
	end := MonthStart(month).AddDate(0, 1, 0)
	rows := map[string]*TrialRow{}
	var order []string
	for _, p := range periods {
		r := rows[p.TenantID]
		if r == nil {
			r = &TrialRow{TenantID: p.TenantID, PlanCode: p.PlanCode, TrialProfile: p.TrialProfile,
				SecondAllocation: prevTrial[p.TenantID], TokensByBackend: map[string]int64{}}
			rows[p.TenantID] = r
			order = append(order, p.TenantID)
		}
		used := p.TokensTotal
		if p.BaseQuota != nil {
			used = min(p.TokensTotal, *p.BaseQuota)
		}
		r.TrialTokensTotal += p.TokensTotal
		r.TrialProfileTokensUsed += used
		r.AddonTokensUsed += p.AddonConsumed
		converted := p.ConvertedAt != nil && !p.ConvertedAt.Before(MonthStart(month)) && p.ConvertedAt.Before(end)
		if converted {
			c := p.ConvertedAt.UTC()
			r.ConvertedAt = &c
		}
		if p.AddonCapacity > 0 && p.AddonConsumed >= p.AddonCapacity && !converted {
			r.AddonsExhaustedBeforeConversion = true
		}
		for b, v := range p.TokensByBackend {
			r.TokensByBackend[b] += v
		}
	}
	var out []TrialRow
	var tokens, secondTokens, enterpriseTokens float64
	var second, exhausted float64
	for _, id := range order {
		r := rows[id]
		if r.SecondAllocation {
			r.TokensAfterBoundary = r.TrialTokensTotal
			second++
			secondTokens += float64(r.TrialTokensTotal)
		}
		if r.AddonsExhaustedBeforeConversion {
			exhausted++
		}
		if r.PlanCode == EnterprisePlanCode {
			enterpriseTokens += float64(r.TrialTokensTotal)
		}
		tokens += float64(r.TrialTokensTotal)
		out = append(out, *r)
	}
	n := float64(len(out))
	return out, TrialThresholds{
		SecondAllocationTenants: metric(pct(second, n), 10),
		SecondAllocationTokens:  metric(pct(secondTokens, tokens), 20),
		AddonExhausted:          metric(pct(exhausted, n), 5), // of all trial tenants (HLD P-4A)
		EnterpriseTokens:        metric(pct(enterpriseTokens, tokens), 25),
	}
}

// TrialReport is one trial_usage_reports row (UM-O6).
type TrialReport struct {
	Month       string          `json:"month"`
	GeneratedAt time.Time       `json:"generated_at"`
	Rows        []TrialRow      `json:"rows"`
	Thresholds  TrialThresholds `json:"thresholds"`
	JobRunID    string          `json:"job_run_id"`
}
