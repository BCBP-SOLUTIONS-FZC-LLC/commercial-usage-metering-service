package syspool

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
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
	_, err := New(context.Background(), postgres.EnvStatementTimeout, time.Second, nil)
	assert.ErrorIs(t, err, postgres.ErrNoDSN)
}

func TestNew_UnreachableFails(t *testing.T) {
	t.Setenv(postgres.EnvSystemDSN, "postgres://u:p@127.0.0.1:1/usage?sslmode=disable&connect_timeout=1")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := New(ctx, postgres.EnvStatementTimeout, time.Second, nil)
	assert.Error(t, err)
}

// The statement timeout comes from the named variable through pgcommon; an
// unset one takes the default.
func TestNew_StatementTimeoutFromEnv(t *testing.T) {
	t.Setenv(postgres.EnvSystemDSN, "postgres://u:p@127.0.0.1:1/usage?sslmode=disable")
	t.Setenv(postgres.EnvJobStatementTimeout, "45s")
	cfg := postgres.BaseConfig(postgres.EnvConfigWith(pgcommon.EnvKeys{
		DSN: postgres.EnvSystemDSN, StatementTimeout: postgres.EnvJobStatementTimeout}, nil), "system", 30*time.Second, nil)
	assert.Equal(t, 45*time.Second, cfg.StatementTimeout)
	assert.Equal(t, "postgres://u:p@127.0.0.1:1/usage?sslmode=disable", cfg.DSN)
	t.Setenv(postgres.EnvJobStatementTimeout, "")
	cfg = postgres.BaseConfig(postgres.EnvConfigWith(pgcommon.EnvKeys{
		DSN: postgres.EnvSystemDSN, StatementTimeout: postgres.EnvJobStatementTimeout}, nil), "system", 30*time.Second, nil)
	assert.Equal(t, 30*time.Second, cfg.StatementTimeout)
}
