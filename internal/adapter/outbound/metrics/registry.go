// Package metrics registers this service's Tier 3 Prometheus metrics,
// commercial_usage_metering_* (LLD §11.2).
//
// Tier 1 platform_* metrics come from the libraries (gincommon HTTP,
// pgcommon pools, platform-events, platform-audit) and are not defined here.
// The const labels service, domain and environment are added by
// gincommon.MetricsRegisterer(), established by
// gincommon.ObservabilityMiddlewares before Register.
//
// Label vocabulary (bounded; no tenant_id, request_id or other
// high-cardinality identifier):
//
//	route         : "ent_i1" | "ent_i3"
//	outcome       : "ok" | "not_found" | "client_error" | "unavailable" | "timeout" | "invalid"
//	source        : "gateway" | "api_sample"
//	payer         : "tenant" | "platform"
//	reason        : ingest reject reasons (domain.RejectReason) and "purged_tenant"
//	beyond_window : "true" | "false"
//	task_class    : the AI team's task classes (TASK_CLASS_MAP), or "unknown"
//	plan          : plan codes (bounded catalogue)
//	type, resource: quota event type; "llm_tokens" | "api_requests"
//
// Metrics are added phase by phase, with their alerts (§11.3).
package metrics

import (
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

var (
	once sync.Once

	IngestRecordsTotal      *prometheus.CounterVec
	IngestDuplicatesTotal   prometheus.Counter
	IngestPayerMissingTotal prometheus.Counter
	IngestRejectedTotal     *prometheus.CounterVec
	IngestLagSeconds        prometheus.Gauge
	LateRecordsTotal        *prometheus.CounterVec
	TokensIngestedTotal     *prometheus.CounterVec
	QuotaEventsTotal        *prometheus.CounterVec

	// EntitlementsRequestsTotal counts ENT-I1 / ENT-I3 calls by outcome
	// (§11.2). client_error raises UsageMeteringEntitlementsClientError (§11.3).
	EntitlementsRequestsTotal *prometheus.CounterVec
)

func must[T any](v T, err error) T {
	if err != nil {
		panic("metrics: " + err.Error())
	}
	return v
}

// Register creates the metrics once; safe to call from every cmd.
func Register() {
	once.Do(func() {
		EntitlementsRequestsTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_entitlements_requests_total",
			"Calls to Entitlements ENT-I1 and ENT-I3, by route and outcome.",
			"route", "outcome"))
		IngestRecordsTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_ingest_records_total",
			"Usage records counted (inserted, not duplicates), by source and payer.",
			"source", "payer"))
		IngestDuplicatesTotal = must(gincommon.NewCounter(nil,
			"commercial_usage_metering_ingest_duplicates_total",
			"Usage records already counted (same month and call_id, UE-1)."))
		IngestPayerMissingTotal = must(gincommon.NewCounter(nil,
			"commercial_usage_metering_ingest_payer_missing_total",
			"Usage records without payer, counted as tenant (LLD §7.3.1)."))
		IngestRejectedTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_ingest_rejected_total",
			"Usage messages sent to the DLQ, or records dropped for a purged tenant, by reason.",
			"reason"))
		IngestLagSeconds = must(gincommon.NewGauge(nil,
			"commercial_usage_metering_ingest_lag_seconds",
			"Age of the oldest message in the last batch received."))
		LateRecordsTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_late_records_total",
			"Usage records for a period no longer open (LLD §9.4).",
			"beyond_window"))
		TokensIngestedTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_tokens_ingested_total",
			"Tokens counted, by payer, task class and plan.",
			"payer", "task_class", "plan"))
		QuotaEventsTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_quota_events_total",
			"Quota events enqueued (new in quota_event_log), by type and resource.",
			"type", "resource"))
	})
}

// ObserveEntitlementsRequest records one Entitlements call. It is the
// entitlementsclient Observer; a no-op before Register.
func ObserveEntitlementsRequest(route, outcome string) {
	if EntitlementsRequestsTotal != nil {
		EntitlementsRequestsTotal.WithLabelValues(route, outcome).Inc()
	}
}

// Ingest implements the ingest service's and the feed consumer's observers.
// Every method is a no-op before Register.
type Ingest struct{}

func registered() bool { return IngestRecordsTotal != nil }

// Records counts inserted records.
func (Ingest) Records(payer domain.Payer, n int) {
	if registered() {
		IngestRecordsTotal.WithLabelValues("gateway", string(payer)).Add(float64(n))
	}
}

// Tokens counts inserted tokens.
func (Ingest) Tokens(payer domain.Payer, taskClass, plan string, tokens int64) {
	if registered() {
		if plan == "" {
			plan = "unknown"
		}
		TokensIngestedTotal.WithLabelValues(string(payer), taskClass, plan).Add(float64(tokens))
	}
}

// Duplicates counts records already counted.
func (Ingest) Duplicates(n int) {
	if registered() {
		IngestDuplicatesTotal.Add(float64(n))
	}
}

// PayerMissing counts records without payer.
func (Ingest) PayerMissing(n int) {
	if registered() {
		IngestPayerMissingTotal.Add(float64(n))
	}
}

// Late counts records for a period no longer open, inside the re-close window.
func (Ingest) Late(n int) {
	if registered() && n > 0 {
		LateRecordsTotal.WithLabelValues("false").Add(float64(n))
	}
}

// PurgedDropped counts records dropped for a purged tenant (§8.1 step 5).
func (Ingest) PurgedDropped(n int) {
	if registered() && n > 0 {
		IngestRejectedTotal.WithLabelValues("purged_tenant").Add(float64(n))
	}
}

// QuotaEvent counts an enqueued quota event.
func (Ingest) QuotaEvent(eventType string, resource domain.Resource) {
	if registered() {
		QuotaEventsTotal.WithLabelValues(eventType, string(resource)).Inc()
	}
}

// Rejected counts a message sent to the DLQ.
func (Ingest) Rejected(reason domain.RejectReason) {
	if registered() {
		IngestRejectedTotal.WithLabelValues(string(reason)).Inc()
	}
}

// Lag sets the age of the oldest message of the last batch.
func (Ingest) Lag(d time.Duration) {
	if registered() {
		IngestLagSeconds.Set(d.Seconds())
	}
}

// BatchFailed: a batch was not committed and is redelivered. Logged by the
// consumer; §11.2 defines no counter for it, and the ingest lag alert
// (UsageMeteringIngestLag) catches a batch that keeps failing.
func (Ingest) BatchFailed() {}
