// Package postgres implements the outbound persistence ports on PostgreSQL
// through platform-pgcommon (LLD §3.3, §4).
//
// Two pools (LLD §4.3, §10.3):
//   - the app pool (usage_app, RLS enforced) built here, for tenant-scoped API
//     work, with the tenant bound transaction-locally by pgcommon;
//   - the system pool (usage_system, BYPASSRLS) built only by the syspool
//     subpackage, which .go-arch-lint.yml keeps away from the HTTP adapter.
package postgres

import (
	"context"
	"errors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"os"
	"strings"
	"time"

	pgdomain "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
)

// Env names (LLD §12).
const (
	EnvAppDSN              = "DATABASE_URL"
	EnvSystemDSN           = "DATABASE_SYSTEM_URL"
	EnvMigrateDSN          = "MIGRATION_DATABASE_URL"
	EnvStatementTimeout    = "PG_STATEMENT_TIMEOUT"
	EnvJobStatementTimeout = "PG_JOB_STATEMENT_TIMEOUT"

	defaultStatementTimeout    = 5 * time.Second
	defaultJobStatementTimeout = 30 * time.Second
)

// ErrNoDSN is returned when the DSN a process needs is not configured.
var ErrNoDSN = errors.New("postgres: DSN not configured")

// NilTenant is never bound as a tenant (HLD §11.4); the RLS helper
// usage_current_tenant() treats it as "no tenant" too.
const NilTenant = "00000000-0000-0000-0000-000000000000"

// TenantProvider returns the tenant to bind for a context, and whether one
// is present. The HTTP adapter supplies it (from x-tenant-id or the path id).
type TenantProvider func(ctx context.Context) (tenantID string, ok bool)

// baseConfig applies this service's settings to cfg, which came from
// pgcommon's environment reader (PG_MAX_CONNS, PG_STATEMENT_TIMEOUT, …).
// PgBouncer transaction mode everywhere (LLD §4): GUCs are set with
// set_config(…, true) inside each transaction. An unset statement timeout
// takes def.
func baseConfig(cfg pgcommon.Config, poolName string, def time.Duration, log Log) pgcommon.Config {
	cfg.PoolName = poolName
	cfg.PGBouncerMode = true
	if cfg.StatementTimeout <= 0 {
		cfg.StatementTimeout = def
	}
	cfg.Logger = NewLoggerAdapter(log)
	// Query, batch and copy spans export through gincommon's TracerProvider,
	// the same one as the HTTP spans.
	cfg.Tracer = gincommon.NewSpanTracer("commercial-usage-metering/postgres")
	return cfg
}

// BaseConfig is baseConfig for the other pool packages (syspool).
func BaseConfig(cfg pgcommon.Config, poolName string, def time.Duration, log Log) pgcommon.Config {
	return baseConfig(cfg, poolName, def, log)
}

// EnvConfig reads the standard PG_* and DATABASE_URL variables through
// pgcommon. A rejected setting (for example a malformed PG_MAX_CONNS) falls
// back to pgcommon's default; it is logged, not silently dropped.
func EnvConfig(log Log) pgcommon.Config { return EnvConfigWith(pgcommon.EnvKeys{}, log) }

// EnvConfigWith is EnvConfig reading the variables named by keys, for a pool
// configured separately from the first (the system pool's DATABASE_SYSTEM_URL
// and its own statement timeout).
func EnvConfigWith(keys pgcommon.EnvKeys, log Log) pgcommon.Config {
	cfg, warnings := pgcommon.ConfigFromEnvWith(keys)
	if log != nil {
		for _, w := range warnings {
			log.Warn("postgres: configuration warning", map[string]interface{}{"key": w.Key, "reason": w.Reason})
		}
	}
	return cfg
}

// AppPoolConfig is the usage_app pool: RLS enforced, the tenant bound from
// tenants for every transaction. A context with no tenant, or with the nil
// UUID, binds none, so RLS admits no row (fail closed).
func AppPoolConfig(dsn string, tenants TenantProvider, log Log) pgcommon.Config {
	cfg := baseConfig(EnvConfig(log), "app", defaultStatementTimeout, log)
	cfg.DSN = dsn
	cfg.GUCProvider = func(ctx context.Context) (pgdomain.GUCSet, bool) {
		if tenants == nil {
			return pgdomain.GUCSet{}, false
		}
		id, ok := tenants(ctx)
		if !ok || id == "" || id == NilTenant {
			return pgdomain.GUCSet{}, false
		}
		return pgdomain.GUCSet{TenantID: id}, true
	}
	return cfg
}

// NewAppPool opens the usage_app pool from DATABASE_URL.
func NewAppPool(ctx context.Context, tenants TenantProvider, log Log) (*pgcommon.Pool, error) {
	dsn := strings.TrimSpace(os.Getenv(EnvAppDSN))
	if dsn == "" {
		return nil, ErrNoDSN
	}
	return pgcommon.NewPool(ctx, AppPoolConfig(dsn, tenants, log))
}

// Pinger reports pool health for /readyz (LLD §11.6).
type Pinger struct{ Pool *pgcommon.Pool }

// ErrUnhealthy is returned by Pinger when the pool cannot reach the database.
var ErrUnhealthy = errors.New("postgres: pool unhealthy")

// Health pings the database through the pool.
func (p Pinger) Health(ctx context.Context) error {
	if p.Pool == nil || !p.Pool.Health(ctx).Healthy {
		return ErrUnhealthy
	}
	return nil
}
