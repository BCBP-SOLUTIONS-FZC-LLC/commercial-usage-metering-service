package syspool

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
)

func TestConfig_CrossTenantNoGUC(t *testing.T) {
	cfg := Config("postgres://s", 30*time.Second, nil)
	assert.Equal(t, "postgres://s", cfg.DSN)
	assert.Equal(t, "system", cfg.PoolName)
	assert.Nil(t, cfg.GUCProvider, "the system pool binds no tenant")
	assert.True(t, cfg.PGBouncerMode)
	assert.Equal(t, 30*time.Second, cfg.StatementTimeout)
}

func TestNew_NeedsDSN(t *testing.T) {
	t.Setenv(postgres.EnvSystemDSN, "")
	_, err := New(context.Background(), time.Second, nil)
	assert.ErrorIs(t, err, postgres.ErrNoDSN)
}

func TestNew_UnreachableFails(t *testing.T) {
	t.Setenv(postgres.EnvSystemDSN, "postgres://u:p@127.0.0.1:1/usage?sslmode=disable&connect_timeout=1")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := New(ctx, time.Second, nil)
	assert.Error(t, err)
}
