//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func insertEvent(ctx context.Context, d *db, month time.Time, tenant string, occurred time.Time) error {
	return exec(ctx, d.system, `INSERT INTO usage_events (month, call_id, tenant_id, period_start, payer, task_class,
		model_profile, backend, tokens_in, tokens_out, occurred_at)
		VALUES ($1, $2, $3, $4, 'tenant', 'chat', 'standard', 'claude-sonnet', 10, 20, $5)`,
		month, uuid.New(), tenant, monthStart(occurred), occurred)
}

// LLD §4.4, UE-1, UE-3.
func TestUsageEvents_PartitionsAndMonthKey(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	tenant := newTenant()

	for i := 0; i < 4; i++ {
		m := monthStart(now).AddDate(0, i, 0)
		name := fmt.Sprintf("usage_events_%04d_%02d", m.Year(), int(m.Month()))
		assert.Equal(t, int64(1), queryInt(t, ctx, d.super, `SELECT count(*) FROM pg_inherits i
			JOIN pg_class c ON c.oid = i.inhrelid WHERE i.inhparent = 'usage_events'::regclass AND c.relname = $1`, name), name)
	}

	require.NoError(t, insertEvent(ctx, d, monthStart(now), tenant, now))
	assert.Equal(t, int64(0), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_events_default`), "current month has a partition")

	far := monthStart(now).AddDate(2, 0, 0)
	require.NoError(t, insertEvent(ctx, d, far, tenant, far.Add(time.Hour)))
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_events_default`), "UE-3: no partition → default")

	err := insertEvent(ctx, d, monthStart(now).AddDate(0, -1, 0), tenant, now)
	assert.Equal(t, checkViolation, sqlState(err), "UE-1: month must be the month of occurred_at")

	// Redelivery of the same call hits the same key (dedupe).
	id := uuid.New()
	ins := `INSERT INTO usage_events (month, call_id, tenant_id, period_start, payer, task_class, model_profile, backend,
		tokens_in, tokens_out, occurred_at) VALUES ($1, $2, $3, $1, 'tenant', 'chat', 'standard', 'b', 1, 1, $4)`
	require.NoError(t, exec(ctx, d.system, ins, monthStart(now), id, tenant, now))
	assert.Equal(t, uniqueViolation, sqlState(exec(ctx, d.system, ins, monthStart(now), id, tenant, now)))

	assert.Equal(t, insufficientPrivilege, sqlState(exec(asTenant(ctx, tenant), d.app,
		`UPDATE usage_events SET tokens_in = 0`)), "UE-2: insert-only")
}

func TestPartitionFunction_SystemOnly(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	from := monthStart(time.Now()).AddDate(0, 4, 0)

	var created int64
	require.NoError(t, queryRow(ctx, d.system, `SELECT usage_ensure_event_partitions($1, 2)`, []any{from}, &created))
	assert.Equal(t, int64(2), created)
	require.NoError(t, queryRow(ctx, d.system, `SELECT usage_ensure_event_partitions($1, 2)`, []any{from}, &created))
	assert.Equal(t, int64(0), created, "idempotent")

	err := queryRow(ctx, d.system, `SELECT usage_ensure_event_partitions($1, 0)`, []any{from}, &created)
	assert.Error(t, err, "months must be 1..24")

	err = exec(asTenant(ctx, newTenant()), d.app, `SELECT usage_ensure_event_partitions(current_date, 1)`)
	assert.Equal(t, insufficientPrivilege, sqlState(err), "the app role cannot create partitions")
}

// UP-1: one open period per tenant; periods never overlap.
func TestUsagePeriods_OneOpenNoOverlap(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	start := monthStart(time.Now())
	seedTenant(t, ctx, d, tenant, start)
	ins := `INSERT INTO usage_periods (tenant_id, period_start, period_end, month, kind, status) VALUES ($1, $2, $3, $4, $5, $6)`

	next := start.AddDate(0, 1, 0)
	assert.Equal(t, uniqueViolation, sqlState(exec(ctx, d.system, ins, tenant, next, next.AddDate(0, 1, 0), next, "monthly", "open")),
		"a second open period")

	mid := start.Add(10 * 24 * time.Hour)
	assert.Equal(t, exclusionViolation, sqlState(exec(ctx, d.system, ins, tenant, mid, next, start, "conversion_split", "closed")),
		"an overlapping period")

	// A conversion split is valid once the monthly period ends at the conversion moment (§8.8).
	require.NoError(t, exec(ctx, d.system, `UPDATE usage_periods SET period_end = $2, status = 'closed' WHERE tenant_id = $1`, tenant, mid))
	require.NoError(t, exec(ctx, d.system, ins, tenant, mid, next, start, "conversion_split", "open"))

	assert.Equal(t, checkViolation, sqlState(exec(ctx, d.system, ins, newTenant(), start, next, next, "monthly", "open")),
		"month must be the month of period_start")
}

// TM-2 and the row triggers.
func TestTenantMetering_OffboardedIsTerminal(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	seedTenant(t, ctx, d, tenant, monthStart(time.Now()))

	require.NoError(t, exec(ctx, d.system, `UPDATE tenant_metering SET state = 'suspended' WHERE tenant_id = $1`, tenant))
	require.NoError(t, exec(ctx, d.system, `UPDATE tenant_metering SET state = 'offboarded' WHERE tenant_id = $1`, tenant))
	assert.Equal(t, checkViolation, sqlState(exec(ctx, d.system, `UPDATE tenant_metering SET state = 'active' WHERE tenant_id = $1`, tenant)))
	require.NoError(t, exec(ctx, d.system, `UPDATE tenant_metering SET plan_code = 'x' WHERE tenant_id = $1`, tenant), "other columns still change")

	var version int64
	var touched bool
	require.NoError(t, queryRow(ctx, d.system, `SELECT record_version, updated_at > created_at FROM tenant_metering WHERE tenant_id = $1`,
		[]any{tenant}, &version, &touched))
	assert.Equal(t, int64(4), version, "record_version bumps on every update")
	assert.True(t, touched)
}

// PT-2 and the addon_settlements constraints (USG-INV-8).
func TestFinancialConstraints(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	start := monthStart(time.Now())
	seedTenant(t, ctx, d, tenant, start)

	totals := `INSERT INTO period_totals (tenant_id, period_start, revision, period_end, kind, is_trial, tokens_total,
		tokens_platform, api_requests_total, addon_capacity, addon_consumed, addon_settled_mid, limits, entitlement_version,
		ingest_complete, close_run_id) VALUES ($1, $2, $3, $7, 'monthly', false, 0, 0, 0, $4, $5, $6, '{}', 1, true, gen_random_uuid())`
	end := start.AddDate(0, 1, 0)
	assert.Equal(t, checkViolation, sqlState(exec(ctx, d.system, totals, tenant, start, 1, 100, 101, 0, end)), "consumed above capacity")
	assert.Equal(t, checkViolation, sqlState(exec(ctx, d.system, totals, tenant, start, 1, 100, 10, 20, end)), "consumed below settled mid")
	require.NoError(t, exec(ctx, d.system, totals, tenant, start, 1, 100, 50, 20, end))

	settle := `INSERT INTO addon_settlements (tenant_id, period_start, seq, kind, request_id, tokens_reported, status, recorded_at)
		VALUES ($1, $2, $3, 'period_close', $4, $5, $6, $7)`
	rid := uuid.New()
	assert.Equal(t, checkViolation, sqlState(exec(ctx, d.system, settle, tenant, start, 1, uuid.New(), 0, "pending", nil)), "never report zero")
	assert.Equal(t, checkViolation, sqlState(exec(ctx, d.system, settle, tenant, start, 1, uuid.New(), 5, "recorded", nil)), "recorded needs recorded_at")
	require.NoError(t, exec(ctx, d.system, settle, tenant, start, 1, rid, 5, "pending", nil))
	assert.Equal(t, uniqueViolation, sqlState(exec(ctx, d.system, settle, tenant, start, 2, rid, 5, "pending", nil)), "request_id is unique")
}

// USG-INV-12 at the schema level: the token ceiling is a check target only.
func TestLimitSync_GatewayTokensIsCheckOnly(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	ins := `INSERT INTO limit_sync_state (tenant_id, target, desired_version, desired_value, desired_hash, desired_at, applied_apply_id, observed_value)
		VALUES ($1, $2, 1, '{"limit": 10}', '\x00', now(), $3, $4)`
	assert.Equal(t, checkViolation, sqlState(exec(ctx, d.system, ins, tenant, "gateway_tokens", uuid.New(), nil)), "no render apply for tokens")
	assert.Equal(t, checkViolation, sqlState(exec(ctx, d.system, ins, tenant, "ingress_api", nil, `{"limit": 1}`)), "observed only for tokens")
	require.NoError(t, exec(ctx, d.system, ins, tenant, "gateway_tokens", nil, `{"missing": true}`))
	assert.Equal(t, checkViolation, sqlState(exec(ctx, d.system,
		`INSERT INTO render_applies (apply_id, target, tenant_count, status) VALUES ($1, 'gateway_tokens', 1, 'submitted')`, uuid.New())))
}
