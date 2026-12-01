package metrics

import (
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

func TestEntitlementsRequests(t *testing.T) {
	ObserveEntitlementsRequest("ent_i1", "ok") // before Register: a no-op, no panic
	Ingest{}.Records(domain.PayerTenant, 1)
	Sync{}.CeilingRead("ok")
	Sync{}.InvalidValue("ceiling")
	Sync{}.RenderApply(domain.TargetIngressAPI, "failed")
	Sync{}.RenderLatency(domain.TargetIngressAPI, time.Second)
	Sync{}.APISample(true)
	Sync{}.Gauges(port.SyncGauges{})

	// gincommon establishes the identity and registerer, as cmd/*/main.go does.
	log, err := logger.NewLogger("dev")
	require.NoError(t, err)
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{Logger: log, ServiceName: "commercial-usage-metering", Domain: "commercial", Environment: "test"})

	Register()
	Register() // idempotent
	ObserveEntitlementsRequest("ent_i1", "client_error")
	ObserveEntitlementsRequest("ent_i1", "client_error")
	assert.Equal(t, 2.0, testutil.ToFloat64(EntitlementsRequestsTotal.WithLabelValues("ent_i1", "client_error")))
}

func TestMustPanicsOnError(t *testing.T) {
	assert.Panics(t, func() { must(0, assert.AnError) })
}

func registerForTest(t *testing.T) {
	t.Helper()
	log, err := logger.NewLogger("dev")
	require.NoError(t, err)
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{Logger: log, ServiceName: "commercial-usage-metering", Domain: "commercial", Environment: "test"})
	Register()
}

// The ingest and worker observers write the §11.2 metrics.
func TestObservers(t *testing.T) {
	registerForTest(t)
	in := Ingest{}
	in.Records(domain.PayerTenant, 2)
	in.Tokens(domain.PayerTenant, "chat", "", 30)
	in.Duplicates(1)
	in.PayerMissing(1)
	in.Late(0)
	in.Late(2)
	in.PurgedDropped(0)
	in.PurgedDropped(1)
	in.QuotaEvent("TenantQuotaWarning", domain.ResourceLLMTokens)
	in.Rejected(domain.RejectContent)
	in.Lag(3 * time.Second)
	in.BatchFailed()
	assert.Equal(t, 30.0, testutil.ToFloat64(TokensIngestedTotal.WithLabelValues("tenant", "chat", "unknown")))
	assert.Equal(t, 2.0, testutil.ToFloat64(LateRecordsTotal.WithLabelValues("false")))
	assert.Equal(t, 3.0, testutil.ToFloat64(IngestLagSeconds))

	s := Sync{}
	s.CeilingRead("ok")
	s.InvalidValue("ceiling")
	s.InvalidValue("api_counter")
	s.RenderApply(domain.TargetIngressAPI, "acknowledged")
	s.RenderLatency(domain.TargetIngressAPI, 2*time.Second)
	s.QuotaEvent("TenantQuotaRestored", domain.ResourceAPIRequests)
	s.APISample(true)
	s.APISample(false)
	s.Gauges(port.SyncGauges{
		VersionDrift:    map[domain.RenderTarget]int64{domain.TargetIngressAPI: 4},
		CeilingMismatch: map[domain.MismatchKind]int{domain.CeilingMissing: 2},
		MissingMaxAge:   90 * time.Second,
		RestoresHeld:    map[domain.Resource]int{domain.ResourceLLMTokens: 1},
	})
	assert.Equal(t, 1.0, testutil.ToFloat64(CeilingReadsTotal.WithLabelValues("invalid")))
	assert.Equal(t, 2.0, testutil.ToFloat64(APISampleFailuresTotal))
	assert.Equal(t, 1.0, testutil.ToFloat64(IngestRecordsTotal.WithLabelValues("api_sample", "tenant")))
	assert.Equal(t, 4.0, testutil.ToFloat64(LimitVersionDrift.WithLabelValues("ingress_api")))
	assert.Equal(t, 2.0, testutil.ToFloat64(CeilingMismatch.WithLabelValues("missing")))
	assert.Equal(t, 90.0, testutil.ToFloat64(CeilingMissingMaxAgeSeconds))
	assert.Equal(t, 1.0, testutil.ToFloat64(RestoresHeld.WithLabelValues("llm_tokens")))
	assert.Equal(t, 1.0, testutil.ToFloat64(QuotaEventsTotal.WithLabelValues("TenantQuotaRestored", "api_requests")))
}
