//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/auditoutbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
)

// tenantTables are the RLS tables of LLD §4.3, plus the audit outbox (000002).
var tenantTables = []string{
	"tenant_metering", "usage_periods", "usage_events", "usage_counters", "period_totals",
	"addon_settlements", "limit_sync_state", "quota_event_log", "usage_corrections",
	"pending_audit_entries",
}

func TestMigrations_AreIdempotentAndOwnedByMigrateRole(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	require.NoError(t, postgres.MigrateSchema(ctx, d.dsn["usage_migrate"], nil), "a second run is a no-op")

	n := queryInt(t, ctx, d.super, `SELECT count(*) FROM pg_tables
		WHERE schemaname = 'public' AND tablename = ANY($1) AND tableowner <> 'usage_migrate'`,
		[]string{"tenant_metering", "usage_events", "period_totals", "render_applies", "purged_tenants"})
	assert.Zero(t, n, "domain tables are owned by usage_migrate")
}

func TestRLS_EnabledAndForcedOnEveryTenantTable(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	const tenantOnly = "(tenant_id = usage_current_tenant())"
	for _, table := range tenantTables {
		var forced bool
		var qual, check string
		require.NoError(t, queryRow(ctx, d.super, `SELECT c.relrowsecurity AND c.relforcerowsecurity, p.qual, p.with_check
			FROM pg_class c JOIN pg_policies p ON p.tablename = c.relname AND p.policyname = 'tenant_isolation'
			WHERE c.relname = $1 AND p.cmd = 'ALL' AND p.permissive = 'PERMISSIVE'`, []any{table}, &forced, &qual, &check), table)
		assert.True(t, forced, "%s: RLS enabled and forced", table)
		assert.Equal(t, tenantOnly, qual, "%s: USING", table)
		if table == "pending_audit_entries" {
			assert.Contains(t, check, "00000000-0000-0000-0000-0000000000b1", "platform_tenant admitted on write")
			assert.Contains(t, check, tenantOnly)
		} else {
			assert.Equal(t, tenantOnly, check, "%s: WITH CHECK", table)
		}
		assert.Equal(t, int64(1), queryInt(t, ctx, d.super, `SELECT count(*) FROM pg_policies WHERE tablename = $1`, table),
			"%s: no other policy widens access", table)
	}
}

func TestRLS_AppSeesOnlyTheBoundTenant(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	a, b := newTenant(), newTenant()
	start := monthStart(time.Now())
	seedTenant(t, ctx, d, a, start)
	seedTenant(t, ctx, d, b, start)

	for _, table := range []string{"tenant_metering", "usage_periods"} {
		assert.Equal(t, int64(1), queryInt(t, asTenant(ctx, a), d.app, "SELECT count(*) FROM "+table), table+" as A")
		assert.Equal(t, int64(1), queryInt(t, asTenant(ctx, a), d.app, "SELECT count(*) FROM "+table+" WHERE tenant_id = $1", a))
		assert.Equal(t, int64(2), queryInt(t, ctx, d.system, "SELECT count(*) FROM "+table), table+" as system")
	}
}

// RLS fails closed: no tenant, the nil UUID and a malformed value bind none.
func TestRLS_NoValidTenantSeesNothing(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	seedTenant(t, ctx, d, newTenant(), monthStart(time.Now()))

	assert.Zero(t, queryInt(t, ctx, d.app, "SELECT count(*) FROM tenant_metering"), "no tenant in context")
	assert.Zero(t, queryInt(t, asTenant(ctx, postgres.NilTenant), d.app, "SELECT count(*) FROM tenant_metering"), "nil UUID refused in Go")

	// The database refuses them too, whatever the Go side binds. Each value is
	// set in its own statement, then read in the next, in one transaction.
	for _, v := range []string{postgres.NilTenant, "not-a-uuid", "", "  "} {
		var current *string
		var rows int64
		err := pgcommon.RunInTx(ctx, d.app, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, v); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT usage_current_tenant()::text`).Scan(&current); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT count(*) FROM tenant_metering`).Scan(&rows)
		})
		require.NoError(t, err, "%q", v)
		assert.Nil(t, current, "%q is no tenant", v)
		assert.Zero(t, rows, "%q sees nothing", v)
	}
}

// A tenant bound in one transaction never carries over to the next on the
// same connection (PgBouncer mode, transaction-local GUC).
func TestRLS_TenantDoesNotLeakAcrossTransactions(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	seedTenant(t, ctx, d, tenant, monthStart(time.Now()))

	cfg := postgres.AppPoolConfig(d.dsn["usage_app"], tenantFrom, nil)
	cfg.MaxConns, cfg.MinConns = 1, 1
	one := openPool(t, cfg)
	assert.Equal(t, int64(1), queryInt(t, asTenant(ctx, tenant), one, "SELECT count(*) FROM tenant_metering"))
	assert.Zero(t, queryInt(t, ctx, one, "SELECT count(*) FROM tenant_metering"), "next transaction, same connection, no tenant")
}

func TestRLS_AppCannotWriteAnotherTenant(t *testing.T) {
	d := newDB(t)
	ctx := asTenant(context.Background(), newTenant())
	err := exec(ctx, d.app, `INSERT INTO tenant_metering (tenant_id) VALUES ($1)`, newTenant())
	assert.Equal(t, insufficientPrivilege, sqlState(err), "WITH CHECK rejects a row for another tenant: %v", err)
}

func TestAuditOutbox_PlatformRowsWriteOnly(t *testing.T) {
	d := newDB(t)
	tenant := newTenant()
	ctx := asTenant(context.Background(), tenant)
	ins := `INSERT INTO pending_audit_entries (tenant_id, idempotency_key, entry) VALUES ($1, $2, '{}')`
	require.NoError(t, exec(ctx, d.app, ins, tenant, "k-own"))
	require.NoError(t, exec(ctx, d.app, ins, "00000000-0000-0000-0000-0000000000b1", "k-platform"), "platform_tenant admitted on write")
	assert.Equal(t, insufficientPrivilege, sqlState(exec(ctx, d.app, ins, newTenant(), "k-other")))
	assert.Equal(t, int64(1), queryInt(t, ctx, d.app, "SELECT count(*) FROM pending_audit_entries"), "the app reads its own row only")
	assert.Equal(t, int64(2), queryInt(t, context.Background(), d.system, "SELECT count(*) FROM pending_audit_entries"))
}

// The app role can do exactly what the libraries do in a business
// transaction: an ordered outbox enqueue (INSERT + the ordering sequence) and
// an audit enqueue. It cannot read the outbox, which has no RLS.
func TestLibraryEnqueue_AsAppRole(t *testing.T) {
	d := newDB(t)
	tenant := newTenant()
	ctx := asTenant(context.Background(), tenant)

	env := events.NewEnvelope[json.RawMessage]("TenantQuotaWarning", "commercial-usage-metering",
		json.RawMessage(`{"tenant_id":"`+tenant+`"}`), events.WithTenantID(tenant))
	require.NoError(t, pgcommon.RunInTx(ctx, d.app, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		return outbox.EnqueueOrdered(ctx, tx, env, tenant)
	}))
	assert.Equal(t, int64(1), queryInt(t, context.Background(), d.system, "SELECT count(*) FROM outbox_events WHERE ordering_seq IS NOT NULL"))
	assert.Equal(t, insufficientPrivilege, sqlState(exec(ctx, d.app, "SELECT payload FROM outbox_events")), "the app cannot read other tenants' payloads")
	assert.Equal(t, insufficientPrivilege, sqlState(exec(ctx, d.app, "SELECT tenant_id FROM outbox_events")))
	assert.Equal(t, insufficientPrivilege, sqlState(exec(ctx, d.app, "SELECT 1 FROM processed_events")), "inbox claims run on the sysPool")

	require.NoError(t, auditoutbox.CheckEnqueueAccess(ctx, d.app))
}

// The exact grant matrix: every expected privilege is held, and no other.
func TestGrants_MatchTheMatrix(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	want := map[string]string{
		// usage_app (tenant-scoped, never DELETE)
		"usage_app/tenant_metering":       "INSERT,SELECT,UPDATE",
		"usage_app/usage_periods":         "INSERT,SELECT,UPDATE",
		"usage_app/usage_events":          "SELECT",
		"usage_app/usage_counters":        "INSERT,SELECT,UPDATE",
		"usage_app/period_totals":         "INSERT,SELECT",
		"usage_app/addon_settlements":     "INSERT,SELECT,UPDATE",
		"usage_app/limit_sync_state":      "INSERT,SELECT,UPDATE",
		"usage_app/quota_event_log":       "INSERT,SELECT",
		"usage_app/usage_corrections":     "INSERT,SELECT",
		"usage_app/idempotency_records":   "INSERT,SELECT",
		"usage_app/purged_tenants":        "SELECT",
		"usage_app/ingest_progress":       "SELECT",
		"usage_app/outbox_events":         "INSERT",
		"usage_app/pending_audit_entries": "INSERT,SELECT",
		// usage_system (cross-tenant)
		"usage_system/tenant_metering":         "DELETE,INSERT,SELECT,UPDATE",
		"usage_system/usage_periods":           "DELETE,INSERT,SELECT,UPDATE",
		"usage_system/usage_events":            "DELETE,INSERT,SELECT",
		"usage_system/usage_counters":          "DELETE,INSERT,SELECT,UPDATE",
		"usage_system/period_totals":           "INSERT,SELECT",
		"usage_system/addon_settlements":       "INSERT,SELECT,UPDATE",
		"usage_system/limit_sync_state":        "DELETE,INSERT,SELECT,UPDATE",
		"usage_system/quota_event_log":         "DELETE,INSERT,SELECT",
		"usage_system/usage_corrections":       "INSERT,SELECT",
		"usage_system/render_applies":          "DELETE,INSERT,SELECT,UPDATE",
		"usage_system/reconciliation_runs":     "INSERT,SELECT,UPDATE",
		"usage_system/reconciliation_findings": "INSERT,SELECT",
		"usage_system/trial_usage_reports":     "INSERT,SELECT",
		"usage_system/idempotency_records":     "DELETE,INSERT,SELECT",
		"usage_system/purged_tenants":          "INSERT,SELECT",
		"usage_system/ingest_progress":         "INSERT,SELECT,UPDATE",
		"usage_system/usage_events_default":    "SELECT",
		"usage_system/outbox_events":           "DELETE,INSERT,SELECT,UPDATE",
		"usage_system/outbox_dead_letters":     "DELETE,INSERT,SELECT,UPDATE",
		"usage_system/processed_events":        "DELETE,INSERT,SELECT",
		"usage_system/pending_audit_entries":   "DELETE,INSERT,SELECT,UPDATE",
	}
	rows, err := grants(ctx, d)
	require.NoError(t, err)
	assert.Equal(t, want, rows)

	// Column grant: only applied_revision of a correction may change.
	for _, role := range []string{"usage_app", "usage_system"} {
		var applied, reason bool
		require.NoError(t, queryRow(ctx, d.super, `SELECT has_column_privilege($1, 'usage_corrections', 'applied_revision', 'UPDATE'),
			has_column_privilege($1, 'usage_corrections', 'reason', 'UPDATE')`, []any{role}, &applied, &reason))
		assert.True(t, applied, role)
		assert.False(t, reason, role)
	}
}

// grants returns "role/table" → sorted privileges for both runtime roles.
func grants(ctx context.Context, d *db) (map[string]string, error) {
	out := map[string]string{}
	err := withRows(ctx, d, `SELECT grantee, table_name, string_agg(privilege_type, ',' ORDER BY privilege_type)
		FROM information_schema.role_table_grants
		WHERE grantee IN ('usage_app', 'usage_system') AND table_schema = 'public'
		  AND privilege_type IN ('SELECT', 'INSERT', 'UPDATE', 'DELETE', 'TRUNCATE', 'REFERENCES', 'TRIGGER')
		GROUP BY grantee, table_name`, func(scan func(...any) error) error {
		var role, table, privs string
		if err := scan(&role, &table, &privs); err != nil {
			return err
		}
		p := strings.Split(privs, ",")
		sort.Strings(p)
		out[role+"/"+table] = strings.Join(p, ",")
		return nil
	})
	return out, err
}

// USG-INV-9, PT-1, PT-3: financial records are never updated or deleted.
func TestFinancialRecords_AreInsertOnly(t *testing.T) {
	d := newDB(t)
	tenant := newTenant()
	ctx := asTenant(context.Background(), tenant)
	start := monthStart(time.Now())
	seedTenant(t, context.Background(), d, tenant, start)

	require.NoError(t, exec(ctx, d.app, `INSERT INTO period_totals (tenant_id, period_start, revision, period_end, kind, is_trial,
		tokens_total, tokens_platform, api_requests_total, addon_capacity, addon_consumed, addon_settled_mid, limits,
		entitlement_version, ingest_complete, close_run_id)
		VALUES ($1, $2, 1, $3, 'monthly', false, 10, 0, 0, 0, 0, 0, '{}', 1, true, gen_random_uuid())`, tenant, start, start.AddDate(0, 1, 0)))
	require.NoError(t, exec(ctx, d.app, `INSERT INTO usage_corrections (correction_id, tenant_id, period_start, resource, delta, reason, operator_id)
		VALUES (gen_random_uuid(), $1, $2, 'llm_tokens', -5, 'duplicate batch', gen_random_uuid())`, tenant, start))

	for name, p := range map[string]poolFor{"app": {d.app, ctx}, "system": {d.system, context.Background()}} {
		assert.Equal(t, insufficientPrivilege, sqlState(exec(p.ctx, p.pool, `UPDATE period_totals SET tokens_total = 1`)), name+" update totals")
		assert.Equal(t, insufficientPrivilege, sqlState(exec(p.ctx, p.pool, `DELETE FROM period_totals`)), name+" delete totals")
		assert.Equal(t, insufficientPrivilege, sqlState(exec(p.ctx, p.pool, `UPDATE usage_corrections SET reason = 'x'`)), name+" rewrite correction")
		assert.Equal(t, insufficientPrivilege, sqlState(exec(p.ctx, p.pool, `DELETE FROM usage_corrections`)), name+" delete correction")
		assert.Equal(t, insufficientPrivilege, sqlState(exec(p.ctx, p.pool, `DELETE FROM addon_settlements`)), name+" delete settlement")
		assert.NoError(t, exec(p.ctx, p.pool, `UPDATE usage_corrections SET applied_revision = 1`), name+" set applied_revision")
	}
	assert.Equal(t, insufficientPrivilege, sqlState(exec(ctx, d.app, `DELETE FROM tenant_metering`)), "the app never deletes")
}

// The domain down migrations reverse the up migrations through the runner,
// and the schema then re-applies cleanly.
func TestMigrations_DownThenUpAgain(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	runner := &pgmigrate.Runner{FS: os.DirFS(repoFile("internal", "adapter", "outbound", "postgres", "migrations")), DSN: d.dsn["usage_migrate"]}
	require.NoError(t, runner.Down(ctx, 8)) // every domain migration (000001–000008)
	assert.Zero(t, queryInt(t, ctx, d.super, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public'
		AND tablename IN ('tenant_metering', 'usage_events', 'period_totals', 'purged_tenants')`))
	assert.Zero(t, queryInt(t, ctx, d.super, `SELECT count(*) FROM pg_policies WHERE tablename = 'pending_audit_entries'`))

	require.NoError(t, postgres.MigrateSchema(ctx, d.dsn["usage_migrate"], nil))
	assert.Equal(t, int64(4), queryInt(t, ctx, d.super, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public'
		AND tablename IN ('tenant_metering', 'usage_events', 'period_totals', 'purged_tenants')`))
}

// /readyz (LLD §11.6): healthy while the pool reaches the database, not after close.
func TestPinger_ReflectsPoolHealth(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	p := openPool(t, postgres.AppPoolConfig(d.dsn["usage_app"], nil, nil))
	assert.NoError(t, postgres.Pinger{Pool: p}.Health(ctx))
	p.Close()
	assert.ErrorIs(t, postgres.Pinger{Pool: p}.Health(ctx), postgres.ErrUnhealthy)
}
