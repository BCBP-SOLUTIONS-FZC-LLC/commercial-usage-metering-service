package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	pgdomain "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/domain"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recLog struct{ lines []string }

func (r *recLog) add(level, msg string, f map[string]interface{}) {
	r.lines = append(r.lines, fmt.Sprintf("%s %s %v", level, msg, f))
}
func (r *recLog) Debug(m string, f map[string]interface{}) { r.add("debug", m, f) }
func (r *recLog) Info(m string, f map[string]interface{})  { r.add("info", m, f) }
func (r *recLog) Warn(m string, f map[string]interface{})  { r.add("warn", m, f) }
func (r *recLog) Error(m string, f map[string]interface{}) { r.add("error", m, f) }

func TestAppPoolConfig_BindsOnlyARealTenant(t *testing.T) {
	provider := func(id string, ok bool) TenantProvider {
		return func(context.Context) (string, bool) { return id, ok }
	}
	cases := []struct {
		name     string
		tenants  TenantProvider
		wantBind bool
	}{
		{"nil provider", nil, false},
		{"no tenant", provider("", false), false},
		{"empty", provider("", true), false},
		{"nil UUID is never a tenant", provider(NilTenant, true), false},
		{"tenant", provider("6f9c1b2e-0000-4000-8000-000000000001", true), true},
	}
	for _, c := range cases {
		cfg := AppPoolConfig("postgres://x", c.tenants, nil)
		g, ok := cfg.GUCProvider(context.Background())
		assert.Equal(t, c.wantBind, ok, c.name)
		if c.wantBind {
			assert.Equal(t, pgdomain.GUCSet{TenantID: "6f9c1b2e-0000-4000-8000-000000000001"}, g)
		}
	}
}

func TestAppPoolConfig_Settings(t *testing.T) {
	t.Setenv(EnvStatementTimeout, "7s")
	cfg := AppPoolConfig("postgres://x", nil, &recLog{})
	assert.Equal(t, "postgres://x", cfg.DSN)
	assert.Equal(t, "app", cfg.PoolName)
	assert.True(t, cfg.PGBouncerMode, "GUCs are transaction-local (RLS-6)")
	assert.Equal(t, 7*time.Second, cfg.StatementTimeout)
	assert.NotNil(t, cfg.Logger)
}

func TestEnvConfig_LogsRejectedSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@h/usage?sslmode=require")
	t.Setenv("PG_MAX_CONNS", "not-a-number")
	r := &recLog{}
	_ = EnvConfig(r)
	require.Len(t, r.lines, 1)
	assert.Contains(t, r.lines[0], "PG_MAX_CONNS")
	_ = EnvConfig(nil) // no logger: no panic
}

func TestStatementTimeout(t *testing.T) {
	t.Setenv("X_TIMEOUT", "")
	assert.Equal(t, 5*time.Second, StatementTimeout("X_TIMEOUT", 5*time.Second))
	t.Setenv("X_TIMEOUT", "nonsense")
	assert.Equal(t, 5*time.Second, StatementTimeout("X_TIMEOUT", 5*time.Second))
	t.Setenv("X_TIMEOUT", "-1s")
	assert.Equal(t, 5*time.Second, StatementTimeout("X_TIMEOUT", 5*time.Second))
	t.Setenv("X_TIMEOUT", "30s")
	assert.Equal(t, 30*time.Second, StatementTimeout("X_TIMEOUT", 5*time.Second))
}

func TestNewAppPool_NeedsDSN(t *testing.T) {
	t.Setenv(EnvAppDSN, " ")
	_, err := NewAppPool(context.Background(), nil, nil)
	assert.ErrorIs(t, err, ErrNoDSN)
}

func TestNewAppPool_UnreachableFails(t *testing.T) {
	t.Setenv(EnvAppDSN, "postgres://u:p@127.0.0.1:1/usage?sslmode=disable&connect_timeout=1")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := NewAppPool(ctx, nil, nil)
	assert.Error(t, err, "NewPool pings: fail fast on a bad DSN")
}

func TestPinger_NilPoolIsUnhealthy(t *testing.T) {
	assert.ErrorIs(t, Pinger{}.Health(context.Background()), ErrUnhealthy)
}

func TestLoggerAdapter(t *testing.T) {
	assert.Nil(t, NewLoggerAdapter(nil))
	r := &recLog{}
	l := NewLoggerAdapter(r)
	l.Debug("d", pgdomain.Field{Key: "k", Value: 1})
	l.Info("i")
	l.Warn("w")
	l.Error("e", pgdomain.Field{Key: "err", Value: "x"})
	assert.Equal(t, []string{"debug d map[k:1]", "info i map[]", "warn w map[]", "error e map[err:x]"}, r.lines)
}

func TestMigrateDSNFromEnv(t *testing.T) {
	t.Setenv(EnvMigrateDSN, " postgres://m ")
	assert.Equal(t, "postgres://m", MigrateDSNFromEnv())
}

// pgcommon.MigrationDSNFromEnv falls back to the app DSN; migrations must not.
func TestMigrateDSNFromEnv_NoFallbackToAppDSN(t *testing.T) {
	t.Setenv(EnvMigrateDSN, "")
	t.Setenv(EnvAppDSN, "postgres://app")
	assert.Empty(t, MigrateDSNFromEnv())
}

func TestMigrateSchema_NeedsDSN(t *testing.T) {
	assert.ErrorIs(t, MigrateSchema(context.Background(), "", nil), ErrNoDSN)
}

func TestMigrateSchema_UnreachableNamesTheStage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := MigrateSchema(ctx, "postgres://u:p@127.0.0.1:1/usage?sslmode=disable&connect_timeout=1", &recLog{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "outbox schema")
}

func TestExplainMigrationError(t *testing.T) {
	dirty := explainMigrationError("domain migrations", fmt.Errorf("x: %w", pgmigrate.ErrMigrationDirty))
	assert.ErrorIs(t, dirty, pgmigrate.ErrMigrationDirty)
	assert.Contains(t, dirty.Error(), "repair it by hand")

	newer := explainMigrationError("domain migrations", pgmigrate.ErrVersionNotInSource)
	assert.Contains(t, newer.Error(), "newer than this image")

	other := explainMigrationError("inbox schema", errors.New("boom"))
	assert.Equal(t, "inbox schema: boom", other.Error())
}

func TestMigrationsAreEmbedded(t *testing.T) {
	for _, f := range []string{"000001_initial_schema.up.sql", "000001_initial_schema.down.sql",
		"000002_platform_tables.up.sql", "000002_platform_tables.down.sql"} {
		_, err := migrationsFS.ReadFile("migrations/" + f)
		assert.NoError(t, err, f)
	}
}
