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
//	route   : "ent_i1" | "ent_i3"
//	outcome : "ok" | "not_found" | "client_error" | "unavailable" | "timeout" | "invalid"
//
// Metrics are added phase by phase, with their alerts (§11.3).
package metrics

import (
	"sync"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/prometheus/client_golang/prometheus"
)

var (
	once sync.Once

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
	})
}

// ObserveEntitlementsRequest records one Entitlements call. It is the
// entitlementsclient Observer; a no-op before Register.
func ObserveEntitlementsRequest(route, outcome string) {
	if EntitlementsRequestsTotal != nil {
		EntitlementsRequestsTotal.WithLabelValues(route, outcome).Inc()
	}
}
