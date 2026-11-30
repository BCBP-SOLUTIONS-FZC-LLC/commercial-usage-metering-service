package domain

import (
	"errors"
	"fmt"
)

// ErrInvalidAddonInputs is returned when the §8.5 inputs contradict each other.
var ErrInvalidAddonInputs = errors.New("addon: invalid inputs")

// AddonInputs are the §8.5 quantities for one tenant and period.
type AddonInputs struct {
	V   *int64 // ENT-I1 llm_token_quota_monthly.value (base + remaining balance); nil = unlimited
	Bal int64  // ENT-I1 addon_balance (0 when absent)
	S   int64  // add-on tokens reported this period (pending + recorded settlements)
	Sc  int64  // add-on tokens Entitlements covered this period (recorded settlements)
	U   int64  // tenant-paid tokens used this period
}

// AddonAccount is the §8.5 derivation.
type AddonAccount struct {
	Ceiling   *int64 // L = V + Sc: the expected Gateway ceiling; nil = unlimited (§8.4.1)
	Base      int64  // V − Bal
	Capacity  int64  // C = Bal + S
	Used      int64  // A = min(C, max(0, U − Base))
	Unsettled int64  // N = max(0, A − S): what the next ENT-I3 call reports
	Consumed  int64  // addon_consumed at close = max(A, S): never below what was reported
}

// Validate checks the inputs.
func (in AddonInputs) Validate() error {
	switch {
	case in.Bal < 0, in.S < 0, in.Sc < 0, in.U < 0:
		return fmt.Errorf("%w: negative quantity", ErrInvalidAddonInputs)
	case in.Sc > in.S:
		return fmt.Errorf("%w: covered %d above reported %d", ErrInvalidAddonInputs, in.Sc, in.S)
	case in.V != nil && *in.V < 0:
		return fmt.Errorf("%w: negative quota", ErrInvalidAddonInputs)
	case in.V != nil && in.Bal > *in.V:
		return fmt.Errorf("%w: balance %d above quota %d", ErrInvalidAddonInputs, in.Bal, *in.V)
	case in.V == nil && in.Bal != 0:
		return fmt.Errorf("%w: balance on an unlimited quota", ErrInvalidAddonInputs)
	}
	return nil
}

// Account derives §8.5. UM-D1: the base at the time of computation applies to
// the whole period, so an upgrade lowers A, but what was reported (S) is never
// taken back. An unlimited quota consumes no add-on tokens (A = 0, §8.6 step 3).
//
// The ceiling uses Sc, not S: after a shortfall (ENT-D9) the uncovered tokens
// were never paid for and give no headroom; a pending settlement adds nothing
// until Entitlements records it.
func (in AddonInputs) Account() (AddonAccount, error) {
	if err := in.Validate(); err != nil {
		return AddonAccount{}, err
	}
	acc := AddonAccount{Capacity: in.Bal + in.S, Consumed: in.S}
	if in.V == nil {
		return acc, nil
	}
	ceiling := *in.V + in.Sc
	acc.Ceiling = &ceiling
	acc.Base = *in.V - in.Bal
	acc.Used = min(acc.Capacity, max(0, in.U-acc.Base))
	acc.Unsettled = max(0, acc.Used-in.S)
	acc.Consumed = max(acc.Used, in.S)
	return acc, nil
}
