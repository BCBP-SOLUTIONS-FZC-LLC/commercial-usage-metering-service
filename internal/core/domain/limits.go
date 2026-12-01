package domain

import "fmt"

// EntitlementState is ENT-I1 state as this service uses it (LLD §18.1.1).
type EntitlementState string

// Entitlement states.
//
// The contract is Entitlements' code set, confirmed in their reply of
// 1 Dec 2026 (EC-4, Entitlements LLD 1.42, PR #28): active, trial,
// grace_period (past_due and cancelled), suspended, offboarded and
// provisioning. read_only is never emitted. state changes no limit.
//   - trial, provisioning → active (rendered; full access);
//   - grace_period → rendered normally (full access, CD-42, CD-53; a
//     cancelled tenant's Gateway limit is unchanged, §8.4 step 3);
//   - suspended → frozen; offboarded → not rendered (§8.9).
//
// read_only is still accepted and renders normally because HLD v0.73 (§5)
// still names the set active | read_only | suspended; it goes when the HLD
// is aligned (docs/lld/rev-0.6-pending.md R-5).
const (
	EntitlementActive      EntitlementState = "active"
	EntitlementReadOnly    EntitlementState = "read_only"    // LLD name; renders normally (§8.4 step 3)
	EntitlementGracePeriod EntitlementState = "grace_period" // as built: past_due, cancelled; renders normally
	EntitlementSuspended   EntitlementState = "suspended"    // targets frozen (§8.9)
	EntitlementOffboarded  EntitlementState = "offboarded"   // not rendered (§8.9)
)

// ParseEntitlementState maps an ENT-I1 state. trial and provisioning are
// active; anything unknown is a contract breach.
func ParseEntitlementState(s string) (EntitlementState, error) {
	switch s {
	case "active", "trial", "provisioning":
		return EntitlementActive, nil
	case "read_only":
		return EntitlementReadOnly, nil
	case "grace_period":
		return EntitlementGracePeriod, nil
	case "suspended":
		return EntitlementSuspended, nil
	case "offboarded":
		return EntitlementOffboarded, nil
	}
	return "", fmt.Errorf("%w: unknown state %q", ErrInvalidEntitlements, s)
}

// Renders reports whether limits are rendered for this state (§8.4 step 3,
// §8.9): suspended targets are frozen, offboarded ones removed.
func (s EntitlementState) Renders() bool {
	switch s {
	case EntitlementActive, EntitlementReadOnly, EntitlementGracePeriod:
		return true
	case EntitlementSuspended, EntitlementOffboarded:
	}
	return false
}

// EffectiveLimits is the part of ENT-I1 this service reads (LLD §18.1.1). It
// never computes a limit itself (USG-INV-2).
type EffectiveLimits struct {
	TenantID     string
	Version      int64
	State        EntitlementState
	PlanCode     string
	TrialProfile *string
	ModelTier    string

	TokenQuota   *int64 // llm_token_quota_monthly.value (base + add-on balance); nil = unlimited
	AddonBalance int64  // llm_token_quota_monthly.addon_balance; 0 when absent (D-3)
	APIBudget    *int64 // api_request_budget_monthly.value; nil = unlimited
	APIRateRPS   int64  // api_rate_limit_rps.value; never null (CD-2)
}

// Validate checks the contract this service relies on.
func (e EffectiveLimits) Validate() error {
	switch {
	case e.Version < 0:
		return fmt.Errorf("%w: negative version", ErrInvalidEntitlements)
	case e.TokenQuota != nil && *e.TokenQuota < 0:
		return fmt.Errorf("%w: negative token quota", ErrInvalidEntitlements)
	case e.AddonBalance < 0:
		return fmt.Errorf("%w: negative addon_balance", ErrInvalidEntitlements)
	case e.TokenQuota == nil && e.AddonBalance != 0:
		return fmt.Errorf("%w: addon_balance on an unlimited quota", ErrInvalidEntitlements)
	case e.TokenQuota != nil && e.AddonBalance > *e.TokenQuota:
		return fmt.Errorf("%w: addon_balance %d above value %d", ErrInvalidEntitlements, e.AddonBalance, *e.TokenQuota)
	case e.APIBudget != nil && *e.APIBudget < 0:
		return fmt.Errorf("%w: negative API budget", ErrInvalidEntitlements)
	case e.APIRateRPS < 0:
		return fmt.Errorf("%w: negative api_rate_limit_rps", ErrInvalidEntitlements)
	}
	return nil
}

// Addon returns the §8.5 inputs for this effective set, given the period's
// settlements (reported, covered) and usage.
func (e EffectiveLimits) Addon(reported, covered, used int64) AddonInputs {
	return AddonInputs{V: e.TokenQuota, Bal: e.AddonBalance, S: reported, Sc: covered, U: used}
}
