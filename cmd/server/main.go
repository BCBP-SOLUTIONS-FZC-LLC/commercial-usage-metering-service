// Package main is the composition root of the api process (LLD §3): HTTP
// routes, the low-volume consumers, the outbox runner and the audit drainer.
// P0 wires the HTTP surface, health endpoints, metrics and graceful shutdown;
// each later phase adds its dependencies here.
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/http"

	// Registers the Swagger spec with the swag runtime for the UI handler.
	_ "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/docs/swagger"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
)

// buildVersion is injected with -ldflags at build time.
var buildVersion = "dev"

const (
	serviceName      = "commercial-usage-metering"
	requestTimeout   = 30 * time.Second
	httpDrainTimeout = 30 * time.Second
)

func main() {
	appEnv := resolveAppEnv()
	validateRequiredEnv()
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

	router := httpadapter.NewRouter(httpadapter.RouterConfig{
		GinConfig: cfg,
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
	shutdownTracing()
	if err := gincommon.Shutdown(log); err != nil {
		log.Error("logger/tracer flush error", map[string]interface{}{"error": err.Error()})
	}
}
