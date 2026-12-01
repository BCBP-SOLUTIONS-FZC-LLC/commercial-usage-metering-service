// Package main is the composition root of the api process (LLD §3): HTTP
// routes, the low-volume consumers, the outbox runner and the audit drainer.
// Built so far: the HTTP surface, health endpoints, metrics, graceful
// shutdown (P0), the usage_app pool behind /readyz (P1), and the outbox runner
// on the usage_system pool publishing usage-events (P3). Each later phase adds
// its dependencies here.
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

	"github.com/gin-gonic/gin"

	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres/syspool"

	// Registers the Swagger spec with the swag runtime for the UI handler.
	_ "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/docs/swagger"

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
	pgWarnings, err := pgmetrics.InitWithIdentity(pgmetrics.IdentityFromLabels(gincommon.MetricsConstLabels()), gincommon.MetricsRegisterer())
	for _, w := range pgWarnings {
		log.Warn("platform-pgcommon metric disabled", map[string]interface{}{"metric": w.Metric, "error": w.Error()})
	}
	if err != nil {
		log.Error("init platform-pgcommon metrics", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}

	// usage_app pool (RLS). No tenant is bound until the tenant routes arrive
	// (P6): a context without one binds none, and RLS admits no row.
	openCtx, cancelOpen := context.WithTimeout(context.Background(), poolOpenTimeout)
	pool, err := postgres.NewAppPool(openCtx, nil, log)
	cancelOpen()
	if err != nil {
		log.Error("open app pool", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}

	// usage_system pool: the outbox runner reads every tenant's outbox rows.
	openCtx, cancelOpen = context.WithTimeout(context.Background(), poolOpenTimeout)
	sysPool, err := syspool.New(openCtx, postgres.StatementTimeout(postgres.EnvStatementTimeout, 5*time.Second), log)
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

	router := httpadapter.NewRouter(httpadapter.RouterConfig{
		GinConfig: cfg,
		Readiness: map[string]httpadapter.Pinger{
			"postgres":        postgres.Pinger{Pool: pool},
			"postgres_system": postgres.Pinger{Pool: sysPool},
		},
		Docs: httpadapter.DocsConfig{
			Enabled:   envBool("DOCS_ENABLED", isDevLikeAppEnv(appEnv)),
			AuthToken: os.Getenv("DOCS_AUTH_TOKEN"),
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
	if err := runner.Stop(); err != nil { // flushes what it claimed
		log.Error("outbox runner stop error", map[string]interface{}{"error": err.Error()})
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
