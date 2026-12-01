package domain

import "time"

// Produced event types (LLD §7.2), on topic usage-events.
const (
	EventTypeQuotaWarning  = "TenantQuotaWarning"
	EventTypeQuotaExceeded = "TenantQuotaExceeded"
	EventTypeQuotaRestored = "TenantQuotaRestored"
	EventTypePeriodClosed  = "UsagePeriodClosed"
)

// EventSource is the envelope source of every produced event.
const EventSource = "commercial-usage-metering"

// Event is one produced event, enqueued in the business transaction
// (LLD §7.4). Its envelope is built by the publisher. No event carries
// content, a user id, capability or call_id (USG-EVT-4).
type Event struct {
	Type     string
	TenantID string
	Payload  any
}

// QuotaThresholdPayload is TenantQuotaWarning / TenantQuotaExceeded (§7.2.2).
type QuotaThresholdPayload struct {
	TenantID     string    `json:"tenant_id"`
	Resource     Resource  `json:"resource"`
	Used         int64     `json:"used"`
	Limit        int64     `json:"limit"`
	ThresholdPct int       `json:"threshold_pct"`
	PeriodStart  time.Time `json:"period_start"`
	PeriodEnd    time.Time `json:"period_end"`
	PlanCode     string    `json:"plan_code"`
	IsTrial      bool      `json:"is_trial"`
}

// PlanInfo labels quota events (plan_code, is_trial) from the last ENT-I1 read.
type PlanInfo struct {
	PlanCode string
	IsTrial  bool
}

// QuotaThresholdEvent builds the produced event for an evaluation event.
func QuotaThresholdEvent(tenantID string, resource Resource, ev QuotaEvent, warnPct int, p Period, plan PlanInfo) Event {
	typ, pct := EventTypeQuotaWarning, warnPct
	if ev.Type == EventQuotaExceeded {
		typ, pct = EventTypeQuotaExceeded, 100
	}
	return Event{Type: typ, TenantID: tenantID, Payload: QuotaThresholdPayload{
		TenantID: tenantID, Resource: resource, Used: ev.Used, Limit: ev.Limit, ThresholdPct: pct,
		PeriodStart: p.Start.UTC(), PeriodEnd: p.End.UTC(), PlanCode: plan.PlanCode, IsTrial: plan.IsTrial,
	}}
}

// QuotaRestoredPayload is TenantQuotaRestored (§7.2.3). Limit nil is
// unlimited. Detail is "conversion" for the conversion reset (§8.8).
type QuotaRestoredPayload struct {
	TenantID           string       `json:"tenant_id"`
	Resource           Resource     `json:"resource"`
	Limit              *int64       `json:"limit"`
	PeriodStart        time.Time    `json:"period_start"`
	Cause              RestoreCause `json:"cause"`
	EntitlementVersion int64        `json:"entitlement_version"`
	Detail             *string      `json:"detail"`
}

// QuotaRestoredEvent builds TenantQuotaRestored.
func QuotaRestoredEvent(tenantID string, resource Resource, limit *int64, periodStart time.Time, cause RestoreCause, version int64, conversion bool) Event {
	var detail *string
	if conversion {
		d := "conversion"
		detail = &d
	}
	return Event{Type: EventTypeQuotaRestored, TenantID: tenantID, Payload: QuotaRestoredPayload{
		TenantID: tenantID, Resource: resource, Limit: limit, PeriodStart: periodStart.UTC(),
		Cause: cause, EntitlementVersion: version, Detail: detail,
	}}
}
