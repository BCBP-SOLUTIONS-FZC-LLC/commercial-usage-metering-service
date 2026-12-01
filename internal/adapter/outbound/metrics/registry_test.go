package metrics

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEntitlementsRequests(t *testing.T) {
	ObserveEntitlementsRequest("ent_i1", "ok") // before Register: a no-op, no panic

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
