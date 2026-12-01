package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/envx"
)

// The ingest process refuses to start without its queue and the sysPool DSN
// (LLD §12).
func TestRequiredEnv(t *testing.T) {
	t.Setenv("GATEWAY_USAGE_QUEUE_URL", "")
	t.Setenv("DATABASE_SYSTEM_URL", "")
	assert.Equal(t, []string{"GATEWAY_USAGE_QUEUE_URL", "DATABASE_SYSTEM_URL"}, envx.Missing(required...))
	t.Setenv("GATEWAY_USAGE_QUEUE_URL", "http://q")
	t.Setenv("DATABASE_SYSTEM_URL", "postgres://s")
	assert.Empty(t, envx.Missing(required...))
}
