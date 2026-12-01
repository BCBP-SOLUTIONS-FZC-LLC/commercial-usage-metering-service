package domain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// RenderTarget is an enforcement point this service keeps in step with
// Entitlements (LLD §4.2.7, §8.4).
type RenderTarget string

// Render targets. gateway_tokens is a check target only: the ceiling is
// Entitlements' (ENT-D13); this service reads it back and never writes it
// (USG-INV-12).
const (
	TargetGatewayTokens    RenderTarget = "gateway_tokens"
	TargetGatewayModelTier RenderTarget = "gateway_model_tier"
	TargetIngressAPI       RenderTarget = "ingress_api"
)

// RenderedTargets are the targets this service writes (behind
// FEATURE_LIMIT_RENDER); gateway_tokens is never among them.
var RenderedTargets = []RenderTarget{TargetGatewayModelTier, TargetIngressAPI}

// Rendered reports whether this service writes the target.
func (t RenderTarget) Rendered() bool { return t != TargetGatewayTokens }

// TargetFor is the target whose acknowledgement a resource's restore needs
// (§8.4 step 6).
func TargetFor(r Resource) RenderTarget {
	if r == ResourceAPIRequests {
		return TargetIngressAPI
	}
	return TargetGatewayTokens
}

// DesiredValue is what one target should hold for a tenant (§4.2.7):
//   - gateway_tokens: {"limit": n|null}, the expected ceiling V + Sc;
//   - gateway_model_tier: {"tier": "..."};
//   - ingress_api: {"rps": n, "budget": n|null}.
//
// Nil pointers encode null (unlimited). The JSON form is stored as
// desired_value, and its hash decides whether anything is sent (§9.2).
type DesiredValue struct {
	Target RenderTarget `json:"-"`
	Limit  *int64       `json:"-"`
	Tier   string       `json:"-"`
	RPS    int64        `json:"-"`
	Budget *int64       `json:"-"`
}

// JSON is the canonical stored form; Hash is its SHA-256.
func (d DesiredValue) JSON() []byte {
	var v any
	switch d.Target {
	case TargetGatewayTokens:
		v = struct {
			Limit *int64 `json:"limit"`
		}{d.Limit}
	case TargetGatewayModelTier:
		v = struct {
			Tier string `json:"tier"`
		}{d.Tier}
	case TargetIngressAPI:
		v = struct {
			RPS    int64  `json:"rps"`
			Budget *int64 `json:"budget"`
		}{d.RPS, d.Budget}
	}
	b, _ := json.Marshal(v) // fixed shapes of ints and strings: cannot fail
	return b
}

// Hash is SHA-256 over JSON.
func (d DesiredValue) Hash() []byte {
	h := sha256.Sum256(d.JSON())
	return h[:]
}

// ParseDesiredValue reads a stored desired_value back.
func ParseDesiredValue(target RenderTarget, raw []byte) (DesiredValue, error) {
	var w struct {
		Limit  *int64 `json:"limit"`
		Tier   string `json:"tier"`
		RPS    int64  `json:"rps"`
		Budget *int64 `json:"budget"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return DesiredValue{}, fmt.Errorf("desired_value for %s: %w", target, err)
	}
	return DesiredValue{Target: target, Limit: w.Limit, Tier: w.Tier, RPS: w.RPS, Budget: w.Budget}, nil
}

// DesiredState builds every target's desired value from an ENT-I1 read and
// the period's covered add-on tokens Sc (§8.4 step 3). Every number comes
// from ENT-I1; the only arithmetic is the §8.5 ceiling V + Sc (USG-INV-2).
func DesiredState(e EffectiveLimits, covered int64) []DesiredValue {
	var ceiling *int64
	if e.TokenQuota != nil {
		c := *e.TokenQuota + covered
		ceiling = &c
	}
	return []DesiredValue{
		{Target: TargetGatewayTokens, Limit: ceiling},
		{Target: TargetGatewayModelTier, Tier: e.ModelTier},
		{Target: TargetIngressAPI, RPS: e.APIRateRPS, Budget: e.APIBudget},
	}
}

// ResourceLimit is the limit a resource's acknowledged value admits up to
// (§8.4 step 6): the ceiling for tokens, the budget for API requests. nil is
// unlimited.
func (d DesiredValue) ResourceLimit() *int64 {
	if d.Target == TargetIngressAPI {
		return d.Budget
	}
	return d.Limit
}

// ObservedCeiling is a token ceiling read back from the rate-limit Valkey
// (§8.4.1 step 2): an integer, the unlimited sentinel, or missing.
type ObservedCeiling struct {
	Missing   bool
	Unlimited bool
	Value     int64
}

// ParseCeiling decodes a ceiling key's value. present is false for a missing
// key. sentinel is CEILING_UNLIMITED_SENTINEL. Anything else that is not a
// non-negative integer is an error (counted, never compared).
func ParseCeiling(raw string, present bool, sentinel string) (ObservedCeiling, error) {
	if !present {
		return ObservedCeiling{Missing: true}, nil
	}
	raw = strings.TrimSpace(raw)
	if sentinel != "" && raw == sentinel {
		return ObservedCeiling{Unlimited: true}, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return ObservedCeiling{}, fmt.Errorf("ceiling value %q is neither a non-negative integer nor the unlimited sentinel", raw)
	}
	return ObservedCeiling{Value: v}, nil
}

// JSON is the stored observed_value: {"limit": n|null} or {"missing": true}.
func (o ObservedCeiling) JSON() []byte {
	if o.Missing {
		return []byte(`{"missing":true}`)
	}
	if o.Unlimited {
		return []byte(`{"limit":null}`)
	}
	return []byte(`{"limit":` + strconv.FormatInt(o.Value, 10) + `}`)
}

// MismatchKind classifies a read-back against the expected ceiling
// (§8.4.1 step 3).
type MismatchKind string

// Mismatch kinds; "" is a match.
const (
	CeilingMatch   MismatchKind = ""
	CeilingLower   MismatchKind = "lower"
	CeilingHigher  MismatchKind = "higher"
	CeilingMissing MismatchKind = "missing"
)

// MismatchKinds are the metric label values (§11.2).
var MismatchKinds = []MismatchKind{CeilingLower, CeilingHigher, CeilingMissing}

// CompareCeiling compares the read-back with the expected ceiling (nil =
// unlimited). Unlimited is above every finite value.
func CompareCeiling(expected *int64, observed ObservedCeiling) MismatchKind {
	switch {
	case observed.Missing:
		return CeilingMissing
	case expected == nil && observed.Unlimited:
		return CeilingMatch
	case expected == nil:
		return CeilingLower
	case observed.Unlimited:
		return CeilingHigher
	case observed.Value < *expected:
		return CeilingLower
	case observed.Value > *expected:
		return CeilingHigher
	}
	return CeilingMatch
}

// Admits reports whether the observed ceiling leaves headroom above used
// (§8.4.1 step 6): a higher ceiling admits, a lower or missing one does not.
func (o ObservedCeiling) Admits(used int64) bool {
	switch {
	case o.Missing:
		return false
	case o.Unlimited:
		return true
	}
	return o.Value > used
}

// DesiredValueFor is one tenant's entry in an apply batch.
type DesiredValueFor struct {
	TenantID string
	Value    DesiredValue
}
