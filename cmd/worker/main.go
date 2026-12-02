// Package main is the worker process (LLD §3): two replicas, one active,
// elected on a Postgres advisory lock. The active worker re-reads ENT-I1 for
// tenants that need it, renders the ingress API limits and the Gateway model
// tier (behind FEATURE_LIMIT_RENDER), reads the ENT-D13 token ceiling back,
// emits the restores, samples the ingress API counters and runs the periodic
// resync (§8.2, §8.4, §8.4.1, §8.9). It serves /livez and /readyz on
// HTTP_PORT (readiness never depends on holding the lease, §11.6) and
// /metrics on METRICS_PORT.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgmetrics"

	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/entitlementsclient"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres/syspool"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/ratelimitconfig"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/valkey"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/envx"
)

var buildVersion = "dev"

const (
	serviceName  = "commercial-usage-metering"
	drainTimeout = 30 * time.Second
)

// required: the cross-tenant DSN (LLD §12).
var required = []string{"DATABASE_SYSTEM_URL"}

func main() {
	if missing := envx.Missing(required...); len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "startup aborted: required env vars not set: %s\n", strings.Join(missing, ", "))
		os.Exit(1)
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "worker: "+err.Error())
		os.Exit(1)
	}
}

// intervals of the leader loop (LLD §8.2, §8.4, §8.4.1, §12).
type intervals struct {
	sync, render, ceiling, restore, sample, resync, gauges time.Duration
}

func loadIntervals() intervals {
	return intervals{
		sync:    time.Second,
		render:  time.Second,
		ceiling: envx.Duration("CEILING_CHECK_INTERVAL", 60*time.Second),
		restore: 5 * time.Second,
		sample:  envx.Duration("API_COUNT_SAMPLE_INTERVAL", 60*time.Second),
		resync:  envx.Duration("RESYNC_INTERVAL", 15*time.Minute),
		gauges:  15 * time.Second,
	}
}

func run() error {
	appEnv := envx.AppEnv()
	if !envx.DevLike(appEnv) {
		gin.SetMode(gin.ReleaseMode)
	}
	log, err := logger.NewLogger(envx.LoggerEnv(appEnv))
	if err != nil {
		return fmt.Errorf("init logger: %w", err)
	}
	cfg := gincommon.Config{
		Logger: log, ServiceName: envx.String("SERVICE_NAME", serviceName),
		BuildVersion: envx.String("BUILD_VERSION", buildVersion), Domain: "commercial",
		Environment: appEnv, RequestTimeout: 10 * time.Second,
	}
	shutdownTracing, err := gincommon.InitTracingWithConfig(gincommon.TracingConfig{
		ServiceName: cfg.ServiceName, BuildVersion: cfg.BuildVersion, Domain: cfg.Domain, Environment: appEnv, Logger: log,
	})
	if err != nil {
		return fmt.Errorf("init tracing: %w", err)
	}
	_ = gincommon.ObservabilityMiddlewares(cfg)
	metrics.Register()
	if _, err := pgmetrics.InitWithIdentity(pgmetrics.IdentityFromLabels(gincommon.MetricsConstLabels()), gincommon.MetricsRegisterer()); err != nil {
		return fmt.Errorf("init pgcommon metrics: %w", err)
	}
	ctx := context.Background()

	openCtx, cancelOpen := context.WithTimeout(ctx, 15*time.Second)
	pool, err := syspool.New(openCtx, postgres.EnvStatementTimeout, 5*time.Second, log)
	cancelOpen()
	if err != nil {
		return fmt.Errorf("open system pool: %w", err)
	}

	// The full resync's AL-5 entry (LLD §10.6); the api's drainer delivers it.
	if err := postgres.InitAuditMetrics(log); err != nil {
		return fmt.Errorf("init platform-audit metrics: %w", err)
	}
	auditSetup, err := postgres.NewAuditFromEnv(ctx, pool, log)
	if err != nil {
		return fmt.Errorf("platform-audit: %w", err)
	}

	ent, err := entitlementsclient.New(entitlementsclient.Config{
		BaseURL:      os.Getenv("ENTITLEMENTS_BASE_URL"),
		Timeout:      envx.Duration("ENTITLEMENTS_TIMEOUT", 2*time.Second),
		ServiceToken: os.Getenv("ENTITLEMENTS_SERVICE_TOKEN"),
		Observe:      metrics.ObserveEntitlementsRequest,
	})
	if err != nil {
		return err
	}
	renderer, err := ratelimitconfig.New(ratelimitconfig.Config{
		IngressBaseURL: os.Getenv("RATELIMIT_CONFIG_BASE_URL"),
		GatewayBaseURL: os.Getenv("GATEWAY_CONFIG_BASE_URL"),
	})
	if err != nil {
		return err
	}
	ceilings, apiCount, closeValkey, err := rateLimitReaders()
	if err != nil {
		return err
	}
	defer closeValkey()
	validator, err := eventbus.NewValidator()
	if err != nil {
		return err
	}
	renderEnabled := envx.Bool("FEATURE_LIMIT_RENDER", false)
	syncSvc := service.NewSyncService(service.SyncDeps{
		Tx: postgres.NewTxRunner(pool), Store: postgres.SyncStore{}, Entitlements: ent,
		Renderer: renderer, Ceilings: ceilings, APICount: apiCount,
		Publisher: eventbus.NewPublisher(validator, "worker", gincommon.SpanTraceID), IDs: eventbus.IDs{},
		Observer: metrics.Sync{}, Audit: auditSetup.Enqueuer,
	}, service.SyncConfig{
		RenderEnabled:  renderEnabled,
		QuotaEvents:    envx.Bool("FEATURE_QUOTA_EVENTS", true),
		WarningPct:     envx.Int("QUOTA_WARNING_PCT", domain.DefaultWarningPct),
		Debounce:       envx.Duration("RENDER_DEBOUNCE", 2*time.Second),
		BatchMax:       envx.Int("RENDER_BATCH_MAX", 500),
		AckTimeout:     envx.Duration("RENDER_ACK_TIMEOUT", 30*time.Second),
		ResyncInterval: envx.Duration("RESYNC_INTERVAL", 15*time.Minute),
		ENTReadRPS:     envx.Int("RESYNC_RPS", 20),
		OverdueAfter:   envx.Duration("PERIOD_OVERDUE_AFTER", 65*time.Minute),
	})

	var leading atomic.Bool
	leader := postgres.NewLeader(pool, envx.Duration("LEADER_LEASE_TTL", 15*time.Second), func(l bool) {
		leading.Store(l)
		metrics.SetWorkerLeader(l)
		log.Info("worker leadership changed", map[string]interface{}{"leading": l})
	})

	router := httpadapter.NewRouter(httpadapter.RouterConfig{
		GinConfig: cfg,
		Readiness: map[string]httpadapter.Pinger{"postgres": postgres.Pinger{Pool: pool}},
	})
	srv := &http.Server{Addr: ":" + envx.String("HTTP_PORT", "8080"), Handler: router.Handler(), ReadHeaderTimeout: 5 * time.Second}
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", gincommon.MetricsHandler())
	metricsSrv := &http.Server{Addr: ":" + envx.String("METRICS_PORT", "9090"), Handler: metricsMux, ReadHeaderTimeout: 5 * time.Second}
	for _, s := range []*http.Server{srv, metricsSrv} {
		go func() {
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("http server error", map[string]interface{}{"addr": s.Addr, "error": err.Error()})
			}
		}()
	}

	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = leader.Run(runCtx, func(ctx context.Context) error {
			return lead(ctx, syncSvc, loadIntervals(), log)
		})
	}()
	log.Info("worker started", map[string]interface{}{"render": renderEnabled, "version": cfg.BuildVersion})

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Info("worker: stopping", nil)
	stop()
	<-done // the lease's transaction ends, so the standby takes over
	sdCtx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	_ = srv.Shutdown(sdCtx)
	_ = metricsSrv.Shutdown(sdCtx)
	if err := pool.DrainAndClose(sdCtx); err != nil {
		log.Error("pool drain error", map[string]interface{}{"error": err.Error()})
	}
	shutdownTracing()
	return gincommon.Shutdown(log)
}

// workerLog is the part of the logger the loop uses.
type workerLog interface {
	Info(msg string, fields map[string]interface{})
	Warn(msg string, fields map[string]interface{})
}

// lead is the active worker's loop: one goroutine, so the rendered
// configuration has one author and one order (§3).
func lead(ctx context.Context, s *service.SyncService, iv intervals, log workerLog) error {
	if err := s.LeaderStarted(ctx); err != nil {
		log.Warn("worker: superseding open applies failed", map[string]interface{}{"error": err.Error()})
	}
	type job struct {
		name  string
		every time.Duration
		next  time.Time
		run   func(context.Context) error
	}
	jobs := []*job{
		{name: "sync", every: iv.sync, run: func(ctx context.Context) error { _, err := s.ProcessSyncRequests(ctx); return err }},
		{name: "render_ingress", every: iv.render, run: func(ctx context.Context) error { return s.Render(ctx, domain.TargetIngressAPI) }},
		{name: "render_model_tier", every: iv.render, run: func(ctx context.Context) error { return s.Render(ctx, domain.TargetGatewayModelTier) }},
		{name: "ceiling_check", every: iv.ceiling, run: func(ctx context.Context) error { return s.CheckCeilings(ctx, nil, true) }},
		{name: "restore", every: iv.restore, run: func(ctx context.Context) error { _, err := s.EmitRestores(ctx); return err }},
		{name: "remove", every: iv.restore, run: s.RemoveStopped},
		{name: "api_sample", every: iv.sample, run: s.SampleAPI},
		{name: "resync", every: iv.resync, run: func(ctx context.Context) error { _, err := s.Resync(ctx); return err }},
		{name: "gauges", every: iv.gauges, run: s.RefreshGauges},
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-tick.C:
			for _, j := range jobs {
				if now.Before(j.next) {
					continue
				}
				j.next = now.Add(j.every)
				if err := runJob(ctx, j.run); err != nil && ctx.Err() == nil {
					log.Warn("worker: "+j.name+" failed", map[string]interface{}{"error": err.Error()})
				}
			}
		}
	}
}

// runJob runs one periodic job and turns a panic into an error: a bug in one
// job (a nil map, an unexpected value from a dependency) must not kill the
// leader and every other job with it. The loop logs it and the job runs again
// at its next interval.
func runJob(ctx context.Context, run func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return run(ctx)
}

// errNoReadCredential is reported until the read-only credential for the
// rate-limit Valkey is issued (§18.3): the check counts outcome=error and
// raises no mismatch.
var errNoReadCredential = errors.New("APICOUNT_VALKEY_URL not set: no read-only rate-limit Valkey credential")

type unavailableReader struct{}

func (unavailableReader) Read(context.Context, []string) (map[string]domain.ObservedCeiling, error) {
	return nil, errNoReadCredential
}

type unavailableCounts struct{}

func (unavailableCounts) Read(context.Context, []string, time.Time) (map[string]int64, error) {
	return nil, errNoReadCredential
}

// rateLimitReaders builds the read-only rate-limit Valkey readers (§18.3).
// APICOUNT_SOURCE=none turns API sampling off; the ceiling read-back always
// runs and reports errors until APICOUNT_VALKEY_URL is set.
func rateLimitReaders() (port.TokenCeilingReader, port.APICountSource, func(), error) {
	source := envx.String("APICOUNT_SOURCE", "valkey_ent_d13")
	if source != "valkey_ent_d13" && source != "none" {
		return nil, nil, nil, fmt.Errorf("APICOUNT_SOURCE %q: want valkey_ent_d13 or none", source)
	}
	raw := strings.TrimSpace(os.Getenv("APICOUNT_VALKEY_URL"))
	if raw == "" {
		var counts port.APICountSource = unavailableCounts{}
		if source == "none" {
			counts = nil
		}
		return unavailableReader{}, counts, func() {}, nil
	}
	opts, err := valkeyOptions(raw)
	if err != nil {
		return nil, nil, nil, err
	}
	client := redis.NewClient(opts)
	invalid := valkey.Invalid(metrics.Sync{}.InvalidValue)
	ceilings := valkey.NewCeilingReader(client, envx.String("CEILING_UNLIMITED_SENTINEL", "unlimited"), invalid)
	var counts port.APICountSource
	if source == "valkey_ent_d13" {
		counts = valkey.NewAPICountReader(client, invalid)
	}
	return ceilings, counts, func() { _ = client.Close() }, nil
}

// valkeyOptions accepts redis://, rediss:// or host:port. A bare host:port
// is not handed to redis.ParseURL, which would read "redis:6379" as a URL
// with no host and dial localhost (the Entitlements EC-3 defect).
func valkeyOptions(raw string) (*redis.Options, error) {
	if strings.HasPrefix(raw, "redis://") || strings.HasPrefix(raw, "rediss://") {
		opts, err := redis.ParseURL(raw)
		if err != nil {
			return nil, fmt.Errorf("APICOUNT_VALKEY_URL: %w", err)
		}
		return opts, nil
	}
	if !strings.Contains(raw, ":") || strings.Contains(raw, "/") {
		return nil, fmt.Errorf("APICOUNT_VALKEY_URL %q: want redis://user:pass@host:port or host:port", raw)
	}
	return &redis.Options{Addr: raw}, nil
}
