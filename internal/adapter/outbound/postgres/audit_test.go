package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// platform-audit's metrics take the service identity gincommon set up.
func TestInitAuditMetrics(t *testing.T) {
	log, err := logger.NewLogger("test")
	require.NoError(t, err)
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{Logger: log, ServiceName: "commercial-usage-metering",
		Domain: "commercial", Environment: "test"})
	require.NoError(t, InitAuditMetrics(&recLog{}))
}

// The domain entry maps to AL-5: the operator as a user actor, the
// Commercial system actor otherwise; the key is namespaced by source event.
func TestToAuditEntry(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.FixedZone("IST", 19800))
	e, err := toAuditEntry(domain.AuditEntry{TenantID: domain.PlatformTenantID, EntryType: domain.AuditCrossTenantJobRan,
		Action: "x.completed", SourceEventType: domain.AuditSourceJobRan, OccurredAt: at})
	require.NoError(t, err)
	assert.Equal(t, "00000000-0000-0000-0000-0000000000c1", e.Actor.ID)
	assert.Nil(t, e.Target)
	assert.Nil(t, e.Metadata)
	assert.Equal(t, time.UTC, e.OccurredAt.Location())

	op := "dddddddd-0000-4000-8000-000000000004"
	e, err = toAuditEntry(domain.AuditEntry{TenantID: op, ActorUser: op, TargetType: "usage_correction", TargetID: "c",
		Metadata: map[string]any{"delta": -1}})
	require.NoError(t, err)
	assert.Equal(t, op, e.Actor.ID)
	assert.Equal(t, "usage_correction", e.Target.Type)
	assert.JSONEq(t, `{"delta":-1}`, string(e.Metadata))

	assert.ErrorIs(t, (&AuditEnqueuer{}).Enqueue(context.Background(), domain.AuditEntry{}), ErrNoTx)
}
