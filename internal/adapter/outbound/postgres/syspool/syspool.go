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
// tenants), PgBouncer transaction mode, and a statement timeout.
func Config(dsn string, timeout time.Duration, log postgres.Log) pgcommon.Config {
	cfg := postgres.BaseConfig(postgres.EnvConfig(log), "system", timeout, log)
	cfg.DSN = dsn
	cfg.StatementTimeout = timeout
	cfg.GUCProvider = nil
	return cfg
}

// New opens the usage_system pool. pgcommon reads its settings: the DSN from
// DATABASE_SYSTEM_URL and the statement timeout from timeoutKey
// (PG_STATEMENT_TIMEOUT for long-running processes, PG_JOB_STATEMENT_TIMEOUT
// for jobs; def when unset), the rest from the shared PG_* variables.
func New(ctx context.Context, timeoutKey string, def time.Duration, log postgres.Log) (*pgcommon.Pool, error) {
	if strings.TrimSpace(os.Getenv(postgres.EnvSystemDSN)) == "" {
		return nil, postgres.ErrNoDSN // never built from PG_HOST/PG_USER: the role matters
	}
	cfg := postgres.BaseConfig(postgres.EnvConfigWith(pgcommon.EnvKeys{
		DSN: postgres.EnvSystemDSN, StatementTimeout: timeoutKey,
	}, log), "system", def, log)
	cfg.GUCProvider = nil
	return pgcommon.NewPool(ctx, cfg)
}
