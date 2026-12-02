// Package main runs the CronJobs (LLD §3, §13.1): `jobs --job=<name>`.
//
//   - period-close (0 0 1 * *): close every ended period (§8.6).
//   - period-close-catchup (5 * * * *): close periods overdue by
//     PERIOD_OVERDUE_AFTER and retry pending settlements (§8.6, §8.10).
//   - late-usage-reclose (20 3 * * *): re-close periods that received late
//     records (§9.4).
//   - trial-usage-report (0 5 * * *): the previous month's trial usage, once
//     (§8.13).
//   - partition-maintenance (0 1 * * *): usage_events partitions ahead, and
//     the drop past RAW_USAGE_RETENTION_MONTHS (UE-3, §15.3).
//   - outbox-prune (0 2 * * *) and processed-events-prune (30 2 * * *):
//     8 and 14 days (§15.3); the latter also prunes idempotency_records
//     past 24 h (§4.2.13).
//
// Jobs run on the usage_system pool with PG_JOB_STATEMENT_TIMEOUT and exit
// non-zero when any tenant failed, so the CronJob shows it.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/redis/go-redis/v9"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/entitlementsclient"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres/syspool"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/valkey"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/envx"
)

const serviceName = "commercial-usage-metering"

var jobs = []string{"period-close", "period-close-catchup", "late-usage-reclose",
	"trial-usage-report", "partition-maintenance", "outbox-prune", "processed-events-prune"}

func main() {
	job := flag.String("job", "", "one of: "+strings.Join(jobs, ", "))
	flag.Parse()
	if err := validJob(*job); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if missing := envx.Missing("DATABASE_SYSTEM_URL"); len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "startup aborted: required env vars not set: %s\n", strings.Join(missing, ", "))
		os.Exit(1)
	}
	if err := run(*job); err != nil {
		fmt.Fprintln(os.Stderr, "jobs "+*job+": "+err.Error())
		os.Exit(1)
	}
}

func validJob(job string) error {
	for _, j := range jobs {
		if j == job {
			return nil
		}
	}
	return fmt.Errorf("--job must be one of: %s", strings.Join(jobs, ", "))
}

func run(job string) error {
	appEnv := envx.AppEnv()
	log, err := logger.NewLogger(envx.LoggerEnv(appEnv))
	if err != nil {
		return fmt.Errorf("init logger: %w", err)
	}
	svcName := envx.String("SERVICE_NAME", serviceName)
	shutdownTracing, err := gincommon.InitTracingWithConfig(gincommon.TracingConfig{
		ServiceName: svcName, BuildVersion: envx.String("BUILD_VERSION", "unknown"), Domain: "commercial", Environment: appEnv, Logger: log,
	})
	if err != nil {
		return fmt.Errorf("init tracing: %w", err)
	}
	defer shutdownTracing() // flushes the run's spans before the pod exits
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{Logger: log, ServiceName: svcName,
		BuildVersion: envx.String("BUILD_VERSION", "unknown"), Domain: "commercial", Environment: appEnv})
	metrics.Register()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// A Job pod is gone before Prometheus scrapes it: push what the run
	// recorded (also after a failed run) to PUSHGATEWAY_URL (unset: dev).
	defer func() {
		if err := metrics.PushJob(context.WithoutCancel(ctx), os.Getenv("PUSHGATEWAY_URL"), job); err != nil {
			log.Warn("metrics push failed", map[string]interface{}{"job": job, "error": err.Error()})
		}
	}()
	openCtx, cancelOpen := context.WithTimeout(ctx, 15*time.Second)
	pool, err := syspool.New(openCtx, postgres.StatementTimeout("PG_JOB_STATEMENT_TIMEOUT", 30*time.Second), log)
	cancelOpen()
	if err != nil {
		return fmt.Errorf("open system pool: %w", err)
	}
	defer pool.Close()
	// One AL-5 commercial.cross_tenant_job.ran per run (LLD §10.6); the api's
	// drainer delivers it.
	if err := postgres.InitAuditMetrics(log); err != nil {
		return fmt.Errorf("init platform-audit metrics: %w", err)
	}
	auditSetup, err := postgres.NewAuditFromEnv(ctx, pool, log)
	if err != nil {
		return fmt.Errorf("platform-audit: %w", err)
	}
	if maintenanceJobs[job] {
		start := time.Now()
		fields, err := runMaintenance(ctx, job, pool, auditSetup.Enqueuer, log)
		fields["duration_s"] = strconv.FormatFloat(time.Since(start).Seconds(), 'f', 1, 64)
		if err != nil {
			fields["error"] = err.Error()
			log.Error("job failed", fields)
			return err
		}
		log.Info("job finished", fields)
		return nil
	}

	ent, err := entitlementsclient.New(entitlementsclient.Config{
		BaseURL: os.Getenv("ENTITLEMENTS_BASE_URL"), Timeout: envx.Duration("ENTITLEMENTS_TIMEOUT", 2*time.Second),
		DrawdownTimeout: envx.Duration("ENTITLEMENTS_DRAWDOWN_TIMEOUT", 12*time.Second),
		ServiceToken:    os.Getenv("ENTITLEMENTS_SERVICE_TOKEN"), Observe: metrics.ObserveEntitlementsRequest,
	})
	if err != nil {
		return err
	}
	validator, err := eventbus.NewValidator()
	if err != nil {
		return err
	}
	apiCount, closeValkey, err := apiCountSource()
	if err != nil {
		return err
	}
	defer closeValkey()
	watermark, err := queueWatermark(ctx)
	if err != nil {
		return err
	}

	lateWindow := envx.Duration("LATE_RECORD_REVISION_WINDOW", 336*time.Hour)
	closeStore := postgres.CloseStore{LateWindow: lateWindow}
	svc := service.NewCloseService(service.CloseDeps{
		Tx: postgres.NewTxRunner(pool), Store: closeStore, Settlements: closeStore,
		Limits: postgres.SyncStore{}, Entitlements: ent, APICount: apiCount, Watermark: watermark,
		Publisher: eventbus.NewPublisher(validator, "job", gincommon.SpanTraceID), IDs: eventbus.IDs{}, Observer: metrics.Close{},
		Audit: auditSetup.Enqueuer,
	}, service.CloseConfig{
		DrawdownEnabled: envx.Bool("FEATURE_ADDON_DRAWDOWN", false),
		IngestGrace:     envx.Duration("PERIOD_CLOSE_INGEST_GRACE", 2*time.Minute),
		MaxWait:         envx.Duration("PERIOD_CLOSE_MAX_WAIT", 30*time.Minute),
		OverdueAfter:    envx.Duration("PERIOD_OVERDUE_AFTER", 65*time.Minute),
		EntMaxAge:       envx.Duration("CLOSE_ENT_MAX_AGE", 5*time.Minute),
		EntWait:         envx.Duration("CLOSE_ENT_WAIT", 60*time.Second),
		Concurrency:     envx.Int("CLOSE_CONCURRENCY", 8),
		LateWindow:      lateWindow,
	})

	start := time.Now()
	fields := map[string]interface{}{"job": job}
	switch job {
	case "late-usage-reclose":
		n, err := svc.Reclose(ctx)
		fields["reclosed"] = n
		if err != nil {
			fields["error"] = err.Error()
			log.Error("job finished with failures", fields)
			return err
		}
	default:
		rep, err := svc.Close(ctx, job == "period-close-catchup")
		fields["run_id"], fields["closed"], fields["skipped"] = rep.RunID, rep.Closed, rep.Skipped
		fields["settlements"], fields["ingest_complete"] = rep.Settlements, rep.IngestComplete
		if err != nil {
			fields["error"] = err.Error()
			log.Error("job finished with failures", fields)
			return err
		}
	}
	fields["duration_s"] = strconv.FormatFloat(time.Since(start).Seconds(), 'f', 1, 64)
	log.Info("job finished", fields)
	return nil
}

// apiCountSource is the read-only rate-limit Valkey reader for the final API
// sample (§8.2 step 4). Without APICOUNT_VALKEY_URL, or with
// APICOUNT_SOURCE=none, the close keeps the last sample.
func apiCountSource() (port.APICountSource, func(), error) {
	raw := strings.TrimSpace(os.Getenv("APICOUNT_VALKEY_URL"))
	if envx.String("APICOUNT_SOURCE", "valkey_ent_d13") == "none" || raw == "" {
		return nil, func() {}, nil
	}
	var opts *redis.Options
	if strings.HasPrefix(raw, "redis://") || strings.HasPrefix(raw, "rediss://") {
		o, err := redis.ParseURL(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("APICOUNT_VALKEY_URL: %w", err)
		}
		opts = o
	} else {
		opts = &redis.Options{Addr: raw}
	}
	client := redis.NewClient(opts)
	return valkey.NewAPICountReader(client, valkey.Invalid(metrics.Sync{}.InvalidValue)), func() { _ = client.Close() }, nil
}

// sqsWatermark implements port.QueueWatermark on gateway-usage-q: drained
// when no message is visible or in flight (§8.6 step 2).
type sqsWatermark struct {
	client *sqs.Client
	url    string
}

func (w sqsWatermark) Drained(ctx context.Context) (bool, error) {
	out, err := w.client.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: aws.String(w.url),
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameApproximateNumberOfMessages,
			sqstypes.QueueAttributeNameApproximateNumberOfMessagesNotVisible},
	})
	if err != nil {
		return false, err
	}
	for _, k := range []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameApproximateNumberOfMessages,
		sqstypes.QueueAttributeNameApproximateNumberOfMessagesNotVisible} {
		n, err := strconv.Atoi(out.Attributes[string(k)])
		if err != nil {
			return false, fmt.Errorf("queue attribute %s: %w", k, err)
		}
		if n > 0 {
			return false, nil
		}
	}
	return true, nil
}

// queueWatermark builds the watermark from GATEWAY_USAGE_QUEUE_URL; without
// it the close does not wait and records ingest_complete false.
func queueWatermark(ctx context.Context) (port.QueueWatermark, error) {
	url := strings.TrimSpace(os.Getenv("GATEWAY_USAGE_QUEUE_URL"))
	if url == "" {
		return nil, nil
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(envx.String("AWS_REGION", "ap-south-1")))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	var opts []func(*sqs.Options)
	if ep := os.Getenv("AWS_ENDPOINT_URL"); ep != "" {
		opts = append(opts, func(o *sqs.Options) { o.BaseEndpoint = &ep })
	}
	return sqsWatermark{client: sqs.NewFromConfig(cfg, opts...), url: url}, nil
}
