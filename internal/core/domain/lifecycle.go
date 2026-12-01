package domain

import (
	"fmt"
	"strings"
	"time"
)

// Consumed event types (LLD §7.3.2, §7.3.3).
const (
	// EventTypeEntitlementsChanged is the type Entitlements puts on the wire
	// (its domain/event.go): the HLD and LLD name it TenantEntitlementsChanged,
	// which is accepted too.
	EventTypeEntitlementsChanged       = "tenant_entitlements_changed"
	EventTypeEntitlementsChangedPascal = "TenantEntitlementsChanged"

	EventTypeTenantConverted   = "TenantConverted"
	EventTypeTenantSuspended   = "TenantSuspended"
	EventTypeTenantReactivated = "TenantReactivated"
	EventTypeTenantOffboarded  = "TenantOffboarded"
	EventTypeMembershipsPurged = "TenantMembershipsPurged"
)

// IsEntitlementsChanged reports whether t is TenantEntitlementsChanged in
// either spelling.
func IsEntitlementsChanged(t string) bool {
	return t == EventTypeEntitlementsChanged || t == EventTypeEntitlementsChangedPascal
}

// LifecycleKind is a lifecycle transition (§8.9).
type LifecycleKind string

// Lifecycle transitions.
const (
	LifecycleConverted   LifecycleKind = "converted"
	LifecycleSuspended   LifecycleKind = "suspended"
	LifecycleReactivated LifecycleKind = "reactivated"
	LifecycleOffboarded  LifecycleKind = "offboarded"
)

// LifecycleEvent is one consumed lifecycle event, as this service reads it
// (§7.3.3): the tenant and the envelope time. reason and export_s3_key are
// never read (§11.5).
type LifecycleEvent struct {
	Kind     LifecycleKind
	TenantID string
	At       time.Time // envelope time; the conversion moment for converted (§8.8)
}

// LifecycleKindOf maps an IAM event type and its source to a transition.
// ok is false for an event this service does not act on: Billing's
// TenantReactivated{source: billing} arrives through Entitlements instead
// (§7.3.3).
func LifecycleKindOf(eventType, source string) (LifecycleKind, bool) {
	switch eventType {
	case EventTypeTenantConverted:
		return LifecycleConverted, true
	case EventTypeTenantSuspended:
		return LifecycleSuspended, true
	case EventTypeTenantReactivated:
		return LifecycleReactivated, source == "" || source == "operator"
	case EventTypeTenantOffboarded:
		return LifecycleOffboarded, true
	}
	return "", false
}

// LifecycleDecision is what applying a lifecycle event to a tenant does.
type LifecycleDecision struct {
	Apply bool          // false: older than the last applied event, or the tenant is offboarded
	State MeteringState // the state afterwards
	Sync  bool          // request an ENT-I1 sync (converted, reactivated)
}

// DecideLifecycle applies §7.3.3: last-writer-wins on the envelope time
// against last_lifecycle_time, and offboarded is terminal (TM-2). A
// conversion moves no state; it only records converted_at (§8.8).
func DecideLifecycle(cur MeteringState, last *time.Time, ev LifecycleEvent) LifecycleDecision {
	if cur == MeteringOffboarded {
		return LifecycleDecision{State: cur}
	}
	if last != nil && ev.At.Before(*last) {
		return LifecycleDecision{State: cur}
	}
	d := LifecycleDecision{Apply: true, State: cur}
	switch ev.Kind {
	case LifecycleConverted:
		d.Sync = true
	case LifecycleSuspended:
		d.State = MeteringSuspended
	case LifecycleReactivated:
		d.State, d.Sync = MeteringActive, true
	case LifecycleOffboarded:
		d.State, d.Sync = MeteringOffboarded, true
	}
	return d
}

// ValidTenantID reports whether s is a canonical, non-nil UUID.
func ValidTenantID(s string) (string, error) {
	v, ok := uuidField(&s)
	if !ok || v == "00000000-0000-0000-0000-000000000000" {
		return "", fmt.Errorf("tenant_id %q is not a UUID", strings.TrimSpace(s))
	}
	return v, nil
}
