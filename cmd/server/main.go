// Package main is the composition root of the api process (LLD §3): HTTP
// routes, the low-volume consumers, the outbox runner and the audit drainer.
// Built: health endpoints, metrics, graceful shutdown (P0); the usage_app
// pool behind /readyz (P1); the outbox runner on the usage_system pool (P3);
// the consumers (P4); UM-I2 (P5); the tenant, internal and operator routes
// and the AL-5 drainer (P6).
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/gin-gonic/gin"

	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres/syspool"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"

	// Registers the Swagger spec with the swag runtime for the UI handler.
	_ "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/docs/swagger"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/auditoutbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgmetrics"
)

// buildVersion is injected with -ldflags at build time.
var buildVersion = "dev"

const (
	serviceName      = "commercial-usage-metering"
	requestTimeout   = 30 * time.Second
	httpDrainTimeout = 30 * time.Second
	poolOpenTimeout  = 15 * time.Second
	poolDrainTimeout = 10 * time.Second
)

func main() {
	appEnv := resolveAppEnv()
	validateRequiredEnv()
	if missing := producerMissing(appEnv); len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "startup aborted: producer env vars not set: %s\n", strings.Join(missing, ", "))
		os.Exit(1)
	}
	if missing := consumerMissing(appEnv); len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "startup aborted: consumer queue URLs not set: %s\n", strings.Join(missing, ", "))
		os.Exit(1)
	}
	if !isDevLikeAppEnv(appEnv) {
		gin.SetMode(gin.ReleaseMode)
	}

	log, err := logger.NewLogger(loggerEnv(appEnv))
	if err != nil {
		panic("init logger: " + err.Error())
	}

	cfg := gincommon.Config{
		Logger:         log,
		ServiceName:    envOr("SERVICE_NAME", serviceName),
		BuildVersion:   envOr("BUILD_VERSION", buildVersion),
		Domain:         "commercial",
		Environment:    appEnv,
		RequestTimeout: requestTimeout,
	}

	shutdownTracing, err := gincommon.InitTracingWithConfig(gincommon.TracingConfig{
		ServiceName:  cfg.ServiceName,
		BuildVersion: cfg.BuildVersion,
		Domain:       cfg.Domain,
		Environment:  cfg.Environment,
		Logger:       log,
	})
	if err != nil {
		panic("init tracing: " + err.Error())
	}

	// Metrics: this service's Tier 3 set, and platform_db_* pool metrics,
	// with the service identity labels.
	_ = gincommon.ObservabilityMiddlewares(cfg)
	metrics.Register()
	// platform_outbox_pending_events, platform_queue_depth, platform_dlq_depth
	// (UsageMeteringOutboxBacklog, UsageMeteringDLQNotEmpty): without
	// InitMetrics every platform-events recording is a no-op.
	evWarnings, err := events.InitMetrics(events.MetricsIdentityFromLabels(gincommon.MetricsConstLabels()), gincommon.MetricsRegisterer())
	for _, w := range evWarnings {
		log.Warn("platform-events metric disabled", map[string]interface{}{"metric": w.Metric, "error": w.Error()})
	}
	if err != nil {
		log.Error("init platform-events metrics", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	pgWarnings, err := pgmetrics.InitWithIdentity(pgmetrics.IdentityFromLabels(gincommon.MetricsConstLabels()), gincommon.MetricsRegisterer())
	for _, w := range pgWarnings {
		log.Warn("platform-pgcommon metric disabled", map[string]interface{}{"metric": w.Metric, "error": w.Error()})
	}
	if err != nil {
		log.Error("init platform-pgcommon metrics", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}

	// usage_app pool (RLS). A route binds its path tenant with port.WithTenant;
	// a context without one binds none, and RLS admits no row.
	openCtx, cancelOpen := context.WithTimeout(context.Background(), poolOpenTimeout)
	pool, err := postgres.NewAppPool(openCtx, port.TenantFrom, log)
	cancelOpen()
	if err != nil {
		log.Error("open app pool", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}

	// usage_system pool: the outbox runner reads every tenant's outbox rows.
	openCtx, cancelOpen = context.WithTimeout(context.Background(), poolOpenTimeout)
	sysPool, err := syspool.New(openCtx, postgres.EnvStatementTimeout, 5*time.Second, log)
	cancelOpen()
	if err != nil {
		log.Error("open system pool", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	runner, err := newOutboxRunner(context.Background(), sysPool, log)
	if err != nil {
		log.Error("outbox runner", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	go func() {
		if err := runner.Start(context.Background()); err != nil {
			log.Error("outbox runner stopped", map[string]interface{}{"error": err.Error()})
		}
	}()

	// The low-volume consumers (LLD §3, §7.3.2, §7.3.3), on the sysPool.
	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(envOr("AWS_REGION", "ap-south-1")))
	if err != nil {
		log.Error("load AWS config", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	var sqsOpts []func(*sqs.Options)
	if ep := os.Getenv("AWS_ENDPOINT_URL"); ep != "" {
		sqsOpts = append(sqsOpts, func(o *sqs.Options) { o.BaseEndpoint = &ep })
	}
	consumerCtx, stopConsumers := context.WithCancel(context.Background())
	defer stopConsumers()
	consumers, err := startConsumers(consumerCtx, sysPool, sqs.NewFromConfig(awsCfg, sqsOpts...), log)
	if err != nil {
		log.Error("consumers", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}

	// AL-5 through platform-audit (LLD §10.6): entries are enqueued on the
	// app pool in the business transaction; the drainer runs on the sysPool.
	if err := postgres.InitAuditMetrics(log); err != nil {
		log.Error("init platform-audit metrics", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	auditCtx, cancelAudit := context.WithTimeout(context.Background(), poolOpenTimeout)
	auditSetup, err := postgres.NewAuditFromEnv(auditCtx, pool, log)
	cancelAudit()
	if err != nil {
		log.Error("platform-audit", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	// AL-5 go-live gate: log whether Audit Log admits this service (never fatal).
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if res, err := auditSetup.Probe(ctx, log); err != nil {
			log.Warn("AL-5 admission probe", map[string]interface{}{"result": string(res), "error": err.Error()})
		}
	}()
	auditRunner, err := auditSetup.NewRunner(sysPool, log)
	if err != nil {
		log.Error("audit runner", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	go func() {
		if err := auditRunner.Start(context.Background()); err != nil && !errors.Is(err, auditoutbox.ErrRunnerStopped) {
			log.Error("audit runner stopped", map[string]interface{}{"error": err.Error()})
		}
	}()

	ent, err := newEntitlementsClient()
	if err != nil {
		log.Error("entitlements client", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	usage, operator, err := usageConfigs(pool, sysPool, ent, auditSetup.Enqueuer)
	if err != nil {
		log.Error("usage routes", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	operator.Recon, operator.Reports, err = reportServices(context.Background(), sysPool, newS3Client(awsCfg), auditSetup.Enqueuer, log)
	if err != nil {
		log.Error("reconciliation and reports", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}
	docsEnabled, docsToken := envBool("DOCS_ENABLED", isDevLikeAppEnv(appEnv)), os.Getenv("DOCS_AUTH_TOKEN")
	if docsEnabled && docsToken == "" && !isDevLikeAppEnv(appEnv) {
		fmt.Fprintln(os.Stderr, "startup aborted: DOCS_ENABLED is true in a non-dev environment without DOCS_AUTH_TOKEN (the Swagger UI would be open)")
		os.Exit(1)
	}
	router := httpadapter.NewRouter(httpadapter.RouterConfig{
		GinConfig:  cfg,
		Settlement: settlementConfig(pool, ent),
		Usage:      usage,
		Operator:   operator,
		Readiness: map[string]httpadapter.Pinger{
			"postgres":        postgres.Pinger{Pool: pool},
			"postgres_system": postgres.Pinger{Pool: sysPool},
		},
		Docs: httpadapter.DocsConfig{
			Enabled:   docsEnabled,
			AuthToken: docsToken,
		},
	})

	srv := &http.Server{
		Addr:              ":" + envOr("HTTP_PORT", "8080"),
		Handler:           router.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      35 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", gincommon.MetricsHandler())
	metricsServer := &http.Server{
		Addr:              ":" + envOr("METRICS_PORT", "9090"),
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	log.Info("service starting", map[string]interface{}{
		"service": cfg.ServiceName, "version": cfg.BuildVersion, "env": appEnv, "addr": srv.Addr,
	})
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", map[string]interface{}{"error": err.Error()})
		}
	}()
	go func() {
		if err := metricsServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("metrics server error", map[string]interface{}{"error": err.Error()})
		}
	}()

	<-quit
	log.Info("shutdown signal received: draining", nil)

	ctx, cancel := context.WithTimeout(context.Background(), httpDrainTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Error("HTTP shutdown error", map[string]interface{}{"error": err.Error()})
	}
	if err := metricsServer.Shutdown(ctx); err != nil {
		log.Error("metrics shutdown error", map[string]interface{}{"error": err.Error()})
	}
	for _, c := range consumers { // in-flight messages finish or are redelivered
		if err := c.Stop(); err != nil {
			log.Error("consumer stop error", map[string]interface{}{"error": err.Error()})
		}
	}
	stopConsumers()
	if err := runner.Stop(); err != nil { // flushes what it claimed
		log.Error("outbox runner stop error", map[string]interface{}{"error": err.Error()})
	}
	if err := auditRunner.Stop(ctx); err != nil { // releases what it claimed
		log.Error("audit runner stop error", map[string]interface{}{"error": err.Error()})
	}
	poolCtx, cancelPool := context.WithTimeout(context.Background(), poolDrainTimeout)
	defer cancelPool()
	for _, p := range []*pgcommon.Pool{pool, sysPool} {
		if err := p.DrainAndClose(poolCtx); err != nil {
			log.Error("pool drain error", map[string]interface{}{"error": err.Error()})
		}
	}
	shutdownTracing()
	if err := gincommon.Shutdown(log); err != nil {
		log.Error("logger/tracer flush error", map[string]interface{}{"error": err.Error()})
	}
}
