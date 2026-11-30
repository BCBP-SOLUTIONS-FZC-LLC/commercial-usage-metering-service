// Package syspool opens the cross-tenant system pool (usage_system, BYPASSRLS;
// LLD §4.3, §10.3). It is for ingest batches, the worker, the jobs and the
// non-tenant operator routes only. .go-arch-lint.yml lets only cmd/* import it,
// so an HTTP handler cannot reach a pool that bypasses RLS.
package syspool

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
)

// Config is the usage_system pool configuration: no tenant GUC (it spans
// tenants), PgBouncer transaction mode, and the statement timeout of the
// process (PG_STATEMENT_TIMEOUT for long-running processes,
// PG_JOB_STATEMENT_TIMEOUT for jobs).
func Config(dsn string, timeout time.Duration, log postgres.Log) pgcommon.Config {
	cfg := postgres.EnvConfig(log)
	cfg.DSN = dsn
	cfg.PoolName = "system"
	cfg.PGBouncerMode = true
	cfg.StatementTimeout = timeout
	cfg.GUCProvider = nil
	cfg.Logger = postgres.NewLoggerAdapter(log)
	return cfg
}

// New opens the usage_system pool from DATABASE_SYSTEM_URL.
func New(ctx context.Context, timeout time.Duration, log postgres.Log) (*pgcommon.Pool, error) {
	dsn := strings.TrimSpace(os.Getenv(postgres.EnvSystemDSN))
	if dsn == "" {
		return nil, postgres.ErrNoDSN
	}
	return pgcommon.NewPool(ctx, Config(dsn, timeout, log))
}
