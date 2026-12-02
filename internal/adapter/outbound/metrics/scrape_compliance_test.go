package metrics

import (
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/obsregistry"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// (File order matters: this runs after registry_test.go, whose exact counts
// would otherwise include these increments.)
//
// The Enterprise Platform Observability Standard: every series this service
// emits is checked against the platform registry with gincommon's own
// validator (namespace and tier, naming and suffixes, required const labels,
// label names, no high-cardinality labels). This is the live-scrape half of
// `make metrics-lint`, which checks the source.
func TestScrapeComplies(t *testing.T) {
	registerForTest(t)
	ObserveEntitlementsRequest("ent_i1", "ok")
	in := Ingest{}
	in.Records(domain.PayerTenant, 1)
	in.Tokens(domain.PayerPlatform, "chat", "standard", 10)
	in.Duplicates(1)
	in.PayerMissing(1)
	in.Late(1)
	in.PurgedDropped(1)
	in.QuotaEvent("TenantQuotaWarning", domain.ResourceLLMTokens)
	in.Rejected(domain.RejectContent)
	in.Lag(time.Second)
	in.BatchFailed()
	s := Sync{}
	s.CeilingRead("ok")
	s.InvalidValue("ceiling")
	s.RenderApply(domain.TargetIngressAPI, "acknowledged")
	s.RenderLatency(domain.TargetIngressAPI, time.Second)
	s.APISample(false)
	s.Gauges(port.SyncGauges{
		VersionDrift:    map[domain.RenderTarget]int64{domain.TargetIngressAPI: 1},
		CeilingMismatch: map[domain.MismatchKind]int{domain.CeilingMissing: 1},
		MissingMaxAge:   time.Second, RestoresHeld: map[domain.Resource]int{domain.ResourceLLMTokens: 1},
		PeriodsOverdue: 1, SettlementsFailed: 1, SettlementPendingMaxAge: time.Second,
	})
	c := Close{}
	c.PeriodClosed(time.Second)
	c.Settlement(domain.SettlementPeriodClose, "recorded", 1)
	c.LateBeyondWindow(1)
	Recon{}.ReconCompleted("bedrock", 1, 1)
	SetWorkerLeader(true)
	SetWorkerLeader(false)

	rep, err := obsregistry.Validate(gincommon.MetricsGatherer(), obsregistry.Options{})
	require.NoError(t, err)
	for _, f := range rep.Errors() {
		t.Error(f)
	}
	require.NotEmpty(t, rep, "families were gathered")
}
