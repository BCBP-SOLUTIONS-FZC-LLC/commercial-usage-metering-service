// Package metrics registers this service's Tier 3 Prometheus metrics,
// commercial_usage_metering_* (LLD §11.2).
//
// Tier 1 platform_* metrics come from the libraries (gincommon HTTP,
// pgcommon pools, platform-events, platform-audit) and are not defined here.
// The const labels service, domain and environment are added by
// gincommon.MetricsRegisterer(), established by
// gincommon.ObservabilityMiddlewares before Register.
//
// The labels `outcome` and `route` are in the platform's central vocabulary
// (outcome: success|failure|error; route: a Gin route template), so this
// service's finer-grained values use `result` and `contract` instead.
//
// Label vocabulary (bounded; no tenant_id, request_id or other
// high-cardinality identifier):
//
//	contract      : "ent_i1" | "ent_i3"
//	result        : "ok" | "not_found" | "client_error" | "unavailable" | "timeout" | "invalid"
//	source        : "gateway" | "api_sample"
//	payer         : "tenant" | "platform"
//	reason        : ingest reject reasons (domain.RejectReason) and "purged_tenant"
//	beyond_window : "true" | "false"
//	task_class    : the AI team's task classes (TASK_CLASS_MAP), or "unknown"
//	plan          : plan codes (bounded catalogue)
//	type, resource: quota event type; "llm_tokens" | "api_requests"
//	target        : "gateway_tokens" | "gateway_model_tier" | "ingress_api"
//	kind          : "lower" | "higher" | "missing" (ceiling mismatch, §8.4.1)
//	result        : also "acknowledged" | "failed" | "timeout" (render applies)
//	                and "ok" | "error" | "invalid" (ceiling reads)
//
// Metrics are added phase by phase, with their alerts (§11.3).
package metrics

import (
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

var (
	once sync.Once

	IngestRecordsTotal      *gincommon.CounterVec
	IngestDuplicatesTotal   gincommon.Counter
	IngestPayerMissingTotal gincommon.Counter
	IngestRejectedTotal     *gincommon.CounterVec
	IngestLagSeconds        gincommon.Gauge
	LateRecordsTotal        *gincommon.CounterVec
	TokensIngestedTotal     *gincommon.CounterVec
	QuotaEventsTotal        *gincommon.CounterVec

	// EntitlementsRequestsTotal counts ENT-I1 / ENT-I3 calls by result
	// (§11.2). client_error raises UsageMeteringEntitlementsClientError (§11.3).
	EntitlementsRequestsTotal *gincommon.CounterVec

	// Worker: limit path and read-back (§8.2, §8.4, §8.4.1). The alerts
	// UsageMeteringTokenCeilingMismatch and …Missing read ceiling_mismatch
	// and ceiling_missing_max_age_seconds (§11.3).
	LimitRenderLatencySeconds   *gincommon.HistogramVec
	LimitVersionDrift           *gincommon.GaugeVec
	RenderAppliesTotal          *gincommon.CounterVec
	CeilingMismatch             *gincommon.GaugeVec
	CeilingMissingMaxAgeSeconds gincommon.Gauge
	CeilingReadsTotal           *gincommon.CounterVec
	RestoresHeld                *gincommon.GaugeVec
	APISampleFailuresTotal      gincommon.Counter

	// Period close and settlements (§8.6, §8.7, §9.4).
	PeriodsOverdue             gincommon.Gauge
	PeriodCloseDurationSeconds interface{ Observe(float64) }
	AddonSettlementsTotal      *gincommon.CounterVec
	AddonTokensReportedTotal   *gincommon.CounterVec

	// Reconciliation and partitions (§8.11, §11.3, UE-3).
	ReconciliationDeltaTokens           *gincommon.GaugeVec
	ReconciliationOverThresholdFindings *gincommon.GaugeVec
	PartitionDefaultRows                gincommon.Gauge
	AddonSettlementsFailed              gincommon.Gauge
	AddonSettlementPendingMaxAgeSeconds gincommon.Gauge

	// WorkerLeader is 1 on the worker that holds the leader lease and 0 on a
	// standby; UsageMeteringWorkerNoLeader fires when no worker reports 1.
	WorkerLeader gincommon.Gauge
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
			"Calls to Entitlements ENT-I1 and ENT-I3, by contract and result.",
			"contract", "result"))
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
		LimitRenderLatencySeconds = must(gincommon.NewHistogramVec(nil,
			"commercial_usage_metering_limit_render_latency_seconds",
			"Time from a desired value to its acknowledgement at the enforcement point, by target.",
			[]float64{0.5, 1, 2, 5, 10, 20, 30, 60, 120, 300},
			"target"))
		LimitVersionDrift = must(gincommon.NewGaugeVec(nil,
			"commercial_usage_metering_limit_version_drift",
			"Largest desired_version - acked_version over tenants, by target.",
			"target"))
		RenderAppliesTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_render_applies_total",
			"Configuration applies, by target and result.",
			"target", "result"))
		CeilingMismatch = must(gincommon.NewGaugeVec(nil,
			"commercial_usage_metering_ceiling_mismatch",
			"Tenants whose token ceiling read back differs from V + Sc, by kind.",
			"kind"))
		CeilingMissingMaxAgeSeconds = must(gincommon.NewGauge(nil,
			"commercial_usage_metering_ceiling_missing_max_age_seconds",
			"Age of the oldest missing token ceiling."))
		CeilingReadsTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_ceiling_reads_total",
			"Token-ceiling read-backs from the rate-limit Valkey, by result.",
			"result"))
		RestoresHeld = must(gincommon.NewGaugeVec(nil,
			"commercial_usage_metering_restores_held",
			"Counters waiting for TenantQuotaRestored, by resource.",
			"resource"))
		APISampleFailuresTotal = must(gincommon.NewCounter(nil,
			"commercial_usage_metering_api_sample_failures_total",
			"API counter reads that failed (samples skipped, §8.2)."))
		PeriodsOverdue = must(gincommon.NewGauge(nil,
			"commercial_usage_metering_periods_overdue",
			"Periods not closed more than PERIOD_OVERDUE_AFTER after their end."))
		closeDur := must(gincommon.NewHistogramVec(nil,
			"commercial_usage_metering_period_close_duration_seconds",
			"Time to close one tenant period.",
			[]float64{0.01, 0.05, 0.1, 0.5, 1, 5, 15, 60}))
		PeriodCloseDurationSeconds = closeDur.WithLabelValues()
		AddonSettlementsTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_addon_settlements_total",
			"ENT-I3 settlement attempts, by kind and result (recorded, failed, retry).",
			"kind", "result"))
		AddonTokensReportedTotal = must(gincommon.NewCounterVec(nil,
			"commercial_usage_metering_addon_tokens_reported_total",
			"Add-on tokens recorded by Entitlements through ENT-I3, by kind.",
			"kind"))
		ReconciliationDeltaTokens = must(gincommon.NewGaugeVec(nil,
			"commercial_usage_metering_reconciliation_delta_tokens",
			"Ingested minus provider tokens of the last completed reconciliation run, by provider.",
			"provider"))
		ReconciliationOverThresholdFindings = must(gincommon.NewGaugeVec(nil,
			"commercial_usage_metering_reconciliation_over_threshold_findings",
			"Over-threshold findings of the last completed reconciliation run, by provider.",
			"provider"))
		PartitionDefaultRows = must(gincommon.NewGauge(nil,
			"commercial_usage_metering_partition_default_rows",
			"Rows in usage_events_default: a month without its partition (UE-3)."))
		AddonSettlementsFailed = must(gincommon.NewGauge(nil,
			"commercial_usage_metering_addon_settlements_failed",
			"Add-on settlements in failed: an ENT-I3 client defect to fix and reset (LLD §20.4)."))
		WorkerLeader = must(gincommon.NewGauge(nil,
			"commercial_usage_metering_worker_leader",
			"1 on the worker holding the leader lease, 0 on a standby."))
		AddonSettlementPendingMaxAgeSeconds = must(gincommon.NewGauge(nil,
			"commercial_usage_metering_addon_settlement_pending_max_age_seconds",
			"Age of the oldest pending add-on settlement (0 when none)."))
	})
}

// Recon implements port.ReconObserver. No-ops before Register.
type Recon struct{}

// ReconCompleted sets the last run's delta and over-threshold findings.
func (Recon) ReconCompleted(provider string, delta int64, overThreshold int) {
	if ReconciliationDeltaTokens == nil {
		return
	}
	ReconciliationDeltaTokens.WithLabelValues(provider).Set(float64(delta))
	ReconciliationOverThresholdFindings.WithLabelValues(provider).Set(float64(overThreshold))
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

var (
	taskClassMu      sync.RWMutex
	taskClassAllowed map[string]struct{} // nil: not configured, every value passes (tests)
)

// SetTaskClasses limits the task_class label to the values of TASK_CLASS_MAP
// (plus "unknown"): the feed's task_class is free text up to 64 characters, so
// an unbounded label would let a producer grow the series count.
func SetTaskClasses(classes []string) {
	set := make(map[string]struct{}, len(classes))
	for _, c := range classes {
		set[c] = struct{}{}
	}
	taskClassMu.Lock()
	taskClassAllowed = set
	taskClassMu.Unlock()
}

func boundedTaskClass(c string) string {
	taskClassMu.RLock()
	defer taskClassMu.RUnlock()
	if taskClassAllowed == nil {
		return c
	}
	if _, ok := taskClassAllowed[c]; ok {
		return c
	}
	return domain.UnknownTaskClass
}

// Tokens counts inserted tokens.
func (Ingest) Tokens(payer domain.Payer, taskClass, plan string, tokens int64) {
	if registered() {
		if plan == "" {
			plan = "unknown"
		}
		taskClass = boundedTaskClass(taskClass)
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

// Sync implements the worker's observer (service.SyncObserver). Every method
// is a no-op before Register.
type Sync struct{}

func syncRegistered() bool { return RenderAppliesTotal != nil }

// CeilingRead counts a token-ceiling read-back.
func (Sync) CeilingRead(outcome string) {
	if syncRegistered() {
		CeilingReadsTotal.WithLabelValues(outcome).Inc()
	}
}

// InvalidValue counts a Valkey value that is neither what the key holds nor
// missing ("ceiling" or "api_counter").
func (Sync) InvalidValue(kind string) {
	if syncRegistered() && kind == "ceiling" {
		CeilingReadsTotal.WithLabelValues("invalid").Inc()
	}
	if syncRegistered() && kind == "api_counter" {
		APISampleFailuresTotal.Inc()
	}
}

// RenderApply counts an apply by outcome.
func (Sync) RenderApply(target domain.RenderTarget, outcome string) {
	if syncRegistered() {
		RenderAppliesTotal.WithLabelValues(string(target), outcome).Inc()
	}
}

// RenderLatency observes desired → acknowledged.
func (Sync) RenderLatency(target domain.RenderTarget, d time.Duration) {
	if syncRegistered() {
		LimitRenderLatencySeconds.WithLabelValues(string(target)).Observe(d.Seconds())
	}
}

// QuotaEvent counts an enqueued quota event.
func (Sync) QuotaEvent(eventType string, resource domain.Resource) {
	Ingest{}.QuotaEvent(eventType, resource)
}

// APISample counts a sample read: ok as an ingested record (source
// api_sample), a failed read as a failure.
func (Sync) APISample(ok bool) {
	if !syncRegistered() {
		return
	}
	if ok {
		IngestRecordsTotal.WithLabelValues("api_sample", string(domain.PayerTenant)).Inc()
		return
	}
	APISampleFailuresTotal.Inc()
}

// Gauges sets the worker's gauges.
func (Sync) Gauges(g port.SyncGauges) {
	if !syncRegistered() {
		return
	}
	for t, d := range g.VersionDrift {
		LimitVersionDrift.WithLabelValues(string(t)).Set(float64(d))
	}
	for k, n := range g.CeilingMismatch {
		CeilingMismatch.WithLabelValues(string(k)).Set(float64(n))
	}
	CeilingMissingMaxAgeSeconds.Set(g.MissingMaxAge.Seconds())
	PeriodsOverdue.Set(float64(g.PeriodsOverdue))
	PartitionDefaultRows.Set(float64(g.DefaultPartitionRows))
	AddonSettlementsFailed.Set(float64(g.SettlementsFailed))
	AddonSettlementPendingMaxAgeSeconds.Set(g.SettlementPendingMaxAge.Seconds())
	for r, n := range g.RestoresHeld {
		RestoresHeld.WithLabelValues(string(r)).Set(float64(n))
	}
}

// Close implements the close jobs' and UM-I2's observer
// (service.CloseObserver). No-ops before Register.
type Close struct{}

// PeriodClosed observes one tenant period's close.
func (Close) PeriodClosed(d time.Duration) {
	if PeriodCloseDurationSeconds != nil {
		PeriodCloseDurationSeconds.Observe(d.Seconds())
	}
}

// Settlement counts an ENT-I3 settlement attempt and the tokens recorded.
func (Close) Settlement(kind domain.SettlementKind, outcome string, tokens int64) {
	if AddonSettlementsTotal == nil {
		return
	}
	AddonSettlementsTotal.WithLabelValues(string(kind), outcome).Inc()
	if tokens > 0 {
		AddonTokensReportedTotal.WithLabelValues(string(kind)).Add(float64(tokens))
	}
}

// LateBeyondWindow counts late records left out of every revision (§9.4).
func (Close) LateBeyondWindow(n int64) {
	if LateRecordsTotal != nil && n > 0 {
		LateRecordsTotal.WithLabelValues("true").Add(float64(n))
	}
}

// SetWorkerLeader records whether this worker holds the leader lease.
func SetWorkerLeader(leading bool) {
	if WorkerLeader == nil {
		return
	}
	if leading {
		WorkerLeader.Set(1)
		return
	}
	WorkerLeader.Set(0)
}
