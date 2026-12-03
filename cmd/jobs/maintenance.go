package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	events "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/consumer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/feed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/envx"
)

// maintenanceJobs need neither Entitlements, Valkey nor the feed queue.
var maintenanceJobs = map[string]bool{
	"trial-usage-report": true, "partition-maintenance": true, "outbox-prune": true, "processed-events-prune": true,
}

// Retention of the platform tables (LLD §15.3).
const (
	outboxRetention    = 8 * 24 * time.Hour
	processedRetention = 14 * 24 * time.Hour
)

// noPublisher satisfies the outbox runner for pruning only; the runner is
// never started here.
type noPublisher struct{}

func (noPublisher) Publish(context.Context, events.Envelope[json.RawMessage]) error { return nil }
func (noPublisher) PublishBatch(context.Context, []events.Envelope[json.RawMessage]) error {
	return nil
}

// runMaintenance runs trial-usage-report (§8.13), partition-maintenance
// (UE-3, §15.3) and the prunes (§15.3).
func runMaintenance(ctx context.Context, job string, pool *pgcommon.Pool, audit *postgres.AuditEnqueuer, log postgres.Log) (map[string]interface{}, error) {
	tx := postgres.NewTxRunner(pool)
	fields := map[string]interface{}{"job": job}
	switch job {
	case "trial-usage-report":
		res, err := service.NewTrialReportService(tx, postgres.TrialReportStore{}, audit, eventbus.IDs{}, nil).Build(ctx)
		fields["month"], fields["built"], fields["rows"], fields["run_id"] = res.Month, res.Built, res.Rows, res.RunID
		if res.Skipped != "" {
			fields["skipped"] = res.Skipped
		}
		if res.Skipped == "not_closed" {
			log.Warn("trial-usage-report: the month has periods not closed yet; a later run builds it", fields)
		}
		return fields, err
	case "partition-maintenance":
		svc := service.NewMaintenanceService(tx, postgres.MaintenanceStore{}, envx.Int("RAW_USAGE_RETENTION_MONTHS", 13), nil)
		res, err := svc.Partitions(ctx)
		fields["created"], fields["dropped"], fields["cutoff"], fields["default_rows"] = res.Created, res.Dropped, res.Cutoff, res.DefaultRows
		if err == nil && res.DefaultRows > 0 {
			log.Warn("usage_events_default holds rows: a month has no partition (UE-3)", fields)
		}
		return fields, err
	case "outbox-prune":
		env := eventcfg.LoadOutbox()
		r, err := outbox.NewRunner(eventcfg.RunnerConfigFromEnv(env, pool, noPublisher{}, log))
		if err != nil {
			return fields, err
		}
		var total int64
		for {
			n, err := r.PrunePublished(ctx, outboxRetention, 1000)
			total += n
			if err != nil || n < 1000 {
				fields["deleted"] = total
				return fields, err
			}
		}
	case "processed-events-prune":
		var total int64
		for _, q := range []string{consumer.QueueEntitlementUsage, consumer.QueueTenantUsage, consumer.QueueMembershipUsage, feed.Queue} {
			repo, err := postgres.NewIdempotencyRepository(pool, q)
			if err != nil {
				return fields, err
			}
			n, err := repo.Prune(ctx, processedRetention)
			total += n
			if err != nil {
				return fields, fmt.Errorf("prune %s: %w", q, err)
			}
		}
		fields["processed_events_deleted"] = total
		maint := service.NewMaintenanceService(tx, postgres.MaintenanceStore{}, 0, nil)
		n, err := maint.PruneIdempotency(ctx)
		fields["idempotency_records_deleted"] = n
		if err != nil {
			return fields, err
		}
		// One row per apply to an enforcement point, never read after its
		// acknowledgement: keep 30 days for diagnosis.
		days := envx.Int("RENDER_APPLIES_RETENTION_DAYS", 30)
		n, err = maint.PruneRenderApplies(ctx, time.Duration(days)*24*time.Hour)
		fields["render_applies_deleted"] = n
		return fields, err
	}
	return fields, fmt.Errorf("unknown maintenance job %q", job)
}
