//go:build integration

// Package postgres_test checks the usage schema on a real Postgres
// (testcontainers): migrations as usage_migrate, RLS, the exact grant matrix,
// partitions and the table invariants of LLD §4.
//
// Each test gets its own container, so tests run in parallel
// (TEST_POSTGRES_PARALLEL). The roles and the btree_gist extension are created
// from scripts/init-db.sql, as platform IaC does in AWS; migrations then run as
// usage_migrate, never as a superuser, so a missing grant fails here.
package postgres_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres/syspool"
)

const (
	pgImage   = "postgres:16-alpine"
	dbName    = "usage"
	superPass = "superpass-testonly"
	rolePass  = "devpassword" // scripts/init-db.sql
)

// db is one migrated database and a pool per role.
type db struct {
	super  *pgcommon.Pool // postgres superuser: assertions on the catalog only
	app    *pgcommon.Pool // usage_app, RLS, tenant from ctx
	system *pgcommon.Pool // usage_system, BYPASSRLS
	dsn    map[string]string
}

type tenantKey struct{}

func asTenant(ctx context.Context, tenant string) context.Context {
	return context.WithValue(ctx, tenantKey{}, tenant)
}

func tenantFrom(ctx context.Context) (string, bool) {
	t, ok := ctx.Value(tenantKey{}).(string)
	return t, ok
}

func repoFile(parts ...string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(append([]string{filepath.Dir(file), "..", ".."}, parts...)...)
}

func newDB(t *testing.T) *db {
	t.Helper()
	t.Parallel()
	ctx := context.Background()

	ctr, err := tcpostgres.Run(ctx, pgImage,
		tcpostgres.WithDatabase(dbName),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword(superPass),
		tcpostgres.BasicWaitStrategies(),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })

	host, err := ctr.Host(ctx)
	require.NoError(t, err)
	port, err := ctr.MappedPort(ctx, "5432")
	require.NoError(t, err)
	dsnFor := func(user, pass string) string {
		return fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=disable", user, pass, host, port.Port(), dbName)
	}
	d := &db{dsn: map[string]string{
		"postgres":      dsnFor("postgres", superPass),
		"usage_app":     dsnFor("usage_app", rolePass),
		"usage_system":  dsnFor("usage_system", rolePass),
		"usage_migrate": dsnFor("usage_migrate", rolePass),
	}}

	d.super = openPool(t, pgcommon.Config{DSN: d.dsn["postgres"], PoolName: "super"})
	initSQL, err := os.ReadFile(repoFile("scripts", "init-db.sql"))
	require.NoError(t, err)
	require.NoError(t, exec(ctx, d.super, string(initSQL)))

	require.NoError(t, postgres.MigrateSchema(ctx, d.dsn["usage_migrate"], nil))

	d.app = openPool(t, postgres.AppPoolConfig(d.dsn["usage_app"], tenantFrom, nil))
	d.system = openPool(t, syspool.Config(d.dsn["usage_system"], 5*time.Second, nil))
	return d
}

func openPool(t *testing.T, cfg pgcommon.Config) *pgcommon.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := pgcommon.NewPool(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	return p
}

func exec(ctx context.Context, p *pgcommon.Pool, sql string, args ...any) error {
	return pgcommon.RunInTx(ctx, p, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}

func queryInt(t *testing.T, ctx context.Context, p *pgcommon.Pool, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, pgcommon.RunInTx(ctx, p, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, sql, args...).Scan(&n)
	}))
	return n
}

// sqlState returns the SQLSTATE of err, or "".
func sqlState(err error) string {
	type coder interface{ SQLState() string }
	for e := err; e != nil; {
		if c, ok := e.(coder); ok {
			return c.SQLState()
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			return ""
		}
		e = u.Unwrap()
	}
	return ""
}

const (
	insufficientPrivilege = "42501"
	checkViolation        = "23514"
	uniqueViolation       = "23505"
	exclusionViolation    = "23P01"
)

func monthStart(t time.Time) time.Time {
	return time.Date(t.UTC().Year(), t.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
}

// seedTenant writes a tenant_metering row and its open monthly period through
// the system pool.
func seedTenant(t *testing.T, ctx context.Context, d *db, tenant string, start time.Time) {
	t.Helper()
	require.NoError(t, exec(ctx, d.system, `INSERT INTO tenant_metering (tenant_id) VALUES ($1)`, tenant))
	require.NoError(t, exec(ctx, d.system,
		`INSERT INTO usage_periods (tenant_id, period_start, period_end, month) VALUES ($1, $2, $3, $4)`,
		tenant, start, start.AddDate(0, 1, 0), start))
}

func newTenant() string { return uuid.NewString() }
