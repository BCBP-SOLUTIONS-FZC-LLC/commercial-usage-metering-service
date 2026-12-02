//go:build integration

package postgres_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres/syspool"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

type memSource map[string]string

func (m memSource) Open(_ context.Context, ref string) (io.ReadCloser, error) {
	body, ok := m[ref]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	return io.NopCloser(strings.NewReader(body)), nil
}

// UM-O2 / UM-O3 on the sysPool (§8.11): usage_events summed by backend and
// day across tenants and payers, findings, totals and the AL-5 entry in one
// transaction; the same source again is RUN_EXISTS; a failed run can be
// started again under its id; a run an api restart left running is failed.
func TestReconciliation_Runs(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	a, b := newTenant(), newTenant()
	at := novStart.AddDate(0, 0, 9)
	_, err := ingestService(t, d, at).IngestBatch(ctx, []domain.UsageRecord{
		usage(a, at, 1_000, domain.PayerTenant), usage(b, at, 500, domain.PayerPlatform),
		usage(a, at.AddDate(0, 0, 1), 2_000, domain.PayerTenant)})
	require.NoError(t, err)

	src := memSource{
		"s3://recon/nov.csv": "usage_date,model_id,input_tokens,output_tokens\n2026-11-10,anthropic.claude,1400,100\n2026-11-11,anthropic.claude,2000,0\n2026-11-11,new.model,5,0\n",
		"s3://recon/bad.csv": "nope\n",
	}
	svc := service.NewReconService(service.ReconDeps{Tx: postgres.NewTxRunner(d.system), Store: postgres.ReconStore{},
		Source: src, Audit: auditEnqueuer(t), IDs: eventbus.IDs{}},
		service.ReconConfig{Columns: domain.DefaultCURColumns, ModelMap: map[string]string{"anthropic.claude": "claude"},
			Bucket: "recon", Now: func() time.Time { return decStart.AddDate(0, 0, 4) }, Spawn: func(f func()) { f() }})
	req := service.ReconRequest{Month: "2026-11", Provider: "bedrock", SourceKind: "cur", SourceRef: "s3://recon/nov.csv",
		Reason: "monthly", OperatorID: uuid.NewString()}
	id, err := svc.Start(ctx, req)
	require.NoError(t, err)
	run, err := svc.Run(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, domain.RunCompleted, run.Status)
	assert.Equal(t, "2026-11", run.Month)
	require.NotNil(t, run.Totals)
	assert.Equal(t, int64(3_500), run.Totals.IngestedTokens, "all payers")
	assert.Equal(t, int64(3_505), run.Totals.ProviderTokens)
	assert.NotNil(t, run.CompletedAt)
	byKey := map[string]domain.ReconFinding{}
	for _, f := range run.Findings {
		byKey[f.Dimension+":"+f.Key] = f
	}
	assert.Equal(t, int64(0), byKey["backend_day:claude/2026-11-10"].DeltaTokens)
	assert.True(t, byKey["unmapped_model:new.model"].OverThreshold)
	assert.True(t, run.Findings[0].OverThreshold, "over-threshold first")
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM pending_audit_entries
		WHERE tenant_id = $1 AND entry->'target'->>'id' = $2`, domain.PlatformTenantID, id))

	_, err = svc.Start(ctx, req)
	assert.ErrorIs(t, err, domain.ErrRunExists)

	bad := req
	bad.SourceRef = "s3://recon/bad.csv"
	badID, err := svc.Start(ctx, bad)
	require.NoError(t, err)
	run, err = svc.Run(ctx, badID)
	require.NoError(t, err)
	assert.Equal(t, domain.RunFailed, run.Status)
	require.NotNil(t, run.Error)
	assert.Nil(t, run.Totals)
	src["s3://recon/bad.csv"] = src["s3://recon/nov.csv"]
	again, err := svc.Start(ctx, bad)
	require.NoError(t, err)
	assert.Equal(t, badID, again, "a failed run restarts under its id")
	run, err = svc.Run(ctx, badID)
	require.NoError(t, err)
	assert.Equal(t, domain.RunCompleted, run.Status)
	assert.Nil(t, run.Error)

	_, err = svc.Run(ctx, uuid.NewString())
	assert.ErrorIs(t, err, domain.ErrRunNotFound)

	// A run left running past twice RECON_RUN_TIMEOUT (a pod restart) is
	// taken over under its id; a recent one is not.
	running := func(ref, age string) string {
		id := uuid.NewString()
		require.NoError(t, exec(ctx, d.super, `INSERT INTO reconciliation_runs (run_id, month, provider, source_ref, source_kind,
			status, requested_by, reason, started_at) VALUES ($1, '2026-11-01', 'bedrock', $2, 'cur', 'running', $3, 'r',
			now() - $4::interval)`, id, ref, uuid.NewString(), age))
		return id
	}
	src["s3://recon/stale.csv"], src["s3://recon/recent.csv"] = src["s3://recon/nov.csv"], src["s3://recon/nov.csv"]
	staleID := running("s3://recon/stale.csv", "1 hour")
	takeover := req
	takeover.SourceRef = "s3://recon/stale.csv"
	got, err := svc.Start(ctx, takeover)
	require.NoError(t, err)
	assert.Equal(t, staleID, got, "a stale running run is taken over")
	run, err = svc.Run(ctx, staleID)
	require.NoError(t, err)
	assert.Equal(t, domain.RunCompleted, run.Status)
	running("s3://recon/recent.csv", "5 minutes")
	recent := req
	recent.SourceRef = "s3://recon/recent.csv"
	_, err = svc.Start(ctx, recent)
	assert.ErrorIs(t, err, domain.ErrRunExists, "a recent running run is not")

	stale := uuid.NewString()
	require.NoError(t, exec(ctx, d.super, `INSERT INTO reconciliation_runs (run_id, month, provider, source_ref, source_kind, status,
		requested_by, reason, started_at) VALUES ($1, '2026-10-01', 'bedrock', 's3://recon/oct.csv', 'cur', 'running', $2, 'r',
		now() - interval '1 hour')`, stale, uuid.NewString()))
	n, err := svc.FailStale(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

// trial-usage-report (§8.13): waits for the month's close, then builds it
// once from the latest closed revisions; UM-O6 reads it back.
func TestTrialUsageReport(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	trial, paid := newTenant(), newTenant()
	novUsage(t, d, trial, proSet(trial, 6_000_000, 1_000_000), 5_400_000)
	novUsage(t, d, paid, proSet(paid, 6_000_000, 0), 10)
	now := func() time.Time { return decStart.Add(5 * time.Hour) }
	svc := service.NewTrialReportService(postgres.NewTxRunner(d.system), postgres.TrialReportStore{}, auditEnqueuer(t), eventbus.IDs{}, now)

	res, err := svc.Build(ctx)
	require.NoError(t, err)
	assert.Equal(t, "not_closed", res.Skipped)

	c := newCloser(t, d, true, decStart.Add(5*time.Minute))
	_, err = c.svc.Close(ctx, false)
	require.NoError(t, err)
	// The trial flag of the closed period (set by the close from
	// tenant_metering.is_trial, covered in close_test).
	require.NoError(t, exec(ctx, d.super, `UPDATE period_totals SET is_trial = true WHERE tenant_id = $1`, trial))

	res, err = svc.Build(ctx)
	require.NoError(t, err)
	require.True(t, res.Built, res.Skipped)
	assert.Equal(t, 1, res.Rows)
	builtBy := res.RunID
	res, err = svc.Build(ctx)
	require.NoError(t, err)
	assert.Equal(t, "exists", res.Skipped)

	r, err := svc.Report(ctx, novStart)
	require.NoError(t, err)
	require.Len(t, r.Rows, 1)
	row := r.Rows[0]
	assert.Equal(t, trial, row.TenantID)
	assert.Equal(t, int64(5_400_000), row.TrialTokensTotal)
	assert.Equal(t, int64(5_000_000), row.TrialProfileTokensUsed)
	assert.Equal(t, int64(400_000), row.AddonTokensUsed)
	assert.Equal(t, map[string]int64{"claude": 5_400_000}, row.TokensByBackend)
	assert.Equal(t, builtBy, r.JobRunID)
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM pending_audit_entries
		WHERE tenant_id = $1 AND entry->>'action' = 'trial-usage-report.completed'`, domain.PlatformTenantID))

	_, err = svc.Report(ctx, novStart.AddDate(0, -1, 0))
	assert.ErrorIs(t, err, domain.ErrReportMissing)
}

// partition-maintenance (UE-3, §15.3) and the prunes, through the sysPool's
// grants: an old month's partition is dropped, the default partition's rows
// are counted, the database refuses a recent cut-off, and replay and inbox
// records past their retention go.
func TestMaintenance(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tx := postgres.NewTxRunner(d.system)
	ms := postgres.MaintenanceStore{}
	require.NoError(t, tx.RunInTx(ctx, func(ctx context.Context) error {
		_, err := ms.EnsurePartitions(ctx, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), 1)
		return err
	}))
	assert.Equal(t, int64(1), queryInt(t, ctx, d.super, `SELECT count(*) FROM pg_tables WHERE tablename = 'usage_events_2024_01'`))
	// A month without a partition lands in the default one.
	tenant := newTenant()
	old := time.Date(2024, 6, 3, 0, 0, 0, 0, time.UTC)
	_, err := ingestService(t, d, old).IngestBatch(ctx, []domain.UsageRecord{usage(tenant, old, 1, domain.PayerTenant)})
	require.NoError(t, err)

	res, err := service.NewMaintenanceService(tx, ms, 13, nil).Partitions(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Dropped)
	assert.Equal(t, int64(1), res.DefaultRows)
	assert.Equal(t, int64(0), queryInt(t, ctx, d.super, `SELECT count(*) FROM pg_tables WHERE tablename = 'usage_events_2024_01'`))
	assert.Positive(t, queryInt(t, ctx, d.super, `SELECT count(*) FROM pg_tables WHERE tablename LIKE 'usage_events_20%'`),
		"the current months stay")

	err = tx.RunInTx(ctx, func(ctx context.Context) error {
		_, err := ms.DropPartitionsBefore(ctx, time.Now().UTC())
		return err
	})
	assert.Error(t, err, "a cut-off later than three months ago is refused")

	require.NoError(t, exec(ctx, d.super, `INSERT INTO idempotency_records (key, request_hash, status_code, response, created_at)
		VALUES ('UM-O2:old', '\x00', 202, '{}', now() - interval '2 days'), ('UM-O2:new', '\x00', 202, '{}', now())`))
	n, err := service.NewMaintenanceService(tx, ms, 13, nil).PruneIdempotency(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	// render_applies: only finished rows older than the retention go; an apply
	// still `submitted` stays however old.
	require.NoError(t, exec(ctx, d.super, `INSERT INTO render_applies (apply_id, target, tenant_count, status, submitted_at) VALUES
		($1, 'ingress_api', 1, 'acknowledged', now() - interval '40 days'),
		($2, 'ingress_api', 1, 'failed', now() - interval '40 days'),
		($3, 'ingress_api', 1, 'submitted', now() - interval '40 days'),
		($4, 'ingress_api', 1, 'acknowledged', now() - interval '1 day')`, uuid.New(), uuid.New(), uuid.New(), uuid.New()))
	n, err = service.NewMaintenanceService(tx, ms, 13, nil).PruneRenderApplies(ctx, 30*24*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	assert.Equal(t, int64(2), queryInt(t, ctx, d.super, `SELECT count(*) FROM render_applies`))

	repo, err := postgres.NewIdempotencyRepository(d.system, "tenant-usage-q")
	require.NoError(t, err)
	_, err = repo.ProcessOnce(ctx, uuid.NewString(), "TenantSuspended", func(context.Context) error { return nil })
	require.NoError(t, err)
	require.NoError(t, exec(ctx, d.super, `UPDATE processed_events SET processed_at = now() - interval '15 days'`))
	pruned, err := repo.Prune(ctx, 14*24*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(1), pruned)
}

// docs/runbooks/partition-missing.md step 3, run as written by the schema
// owner: rows that fell into usage_events_default move into their month's new
// partition. The parent's FORCE RLS would refuse an insert through it.
func TestRunbook_PartitionMissingMove(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	tenant := newTenant()
	at := time.Date(2030, 1, 15, 12, 0, 0, 0, time.UTC)
	require.NoError(t, exec(ctx, d.super, `INSERT INTO usage_events (month, call_id, tenant_id, period_start, payer, task_class,
			model_profile, backend, tokens_in, tokens_out, occurred_at)
		VALUES ('2030-01-01', $1, $2, $3, 'tenant', 'chat', 'p', 'b', 10, 5, $3)`, uuid.NewString(), tenant, at))
	require.Equal(t, int64(1), queryInt(t, ctx, d.super, `SELECT count(*) FROM usage_events_default`))

	migrate := openPool(t, syspool.Config(d.dsn["usage_migrate"], 30*time.Second, nil))
	require.NoError(t, exec(ctx, migrate, `
		SET LOCAL lock_timeout = '5s';
		ALTER TABLE usage_events DETACH PARTITION usage_events_default;
		SELECT usage_ensure_event_partitions('2030-01-01'::date, 1);
		INSERT INTO usage_events_2030_01 SELECT * FROM usage_events_default WHERE month = '2030-01-01';
		DELETE FROM usage_events_default WHERE month = '2030-01-01';
		ALTER TABLE usage_events ATTACH PARTITION usage_events_default DEFAULT;`))
	assert.Zero(t, queryInt(t, ctx, d.super, `SELECT count(*) FROM usage_events_default`))
	assert.Equal(t, int64(1), queryInt(t, ctx, d.super, `SELECT count(*) FROM usage_events_2030_01`))
	assert.Equal(t, int64(1), queryInt(t, ctx, d.system, `SELECT count(*) FROM usage_events WHERE month = '2030-01-01'`))
}
