// Package http is the inbound HTTP adapter. cmd/server/main.go builds the
// dependencies and passes them in through RouterConfig; all routing and
// middleware wiring lives here.
package http

import (
	"context"
	"crypto/subtle"
	"net/http"

	apispec "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/api"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

// Pinger is a dependency health check (Postgres pool, SQS reachability, …).
type Pinger interface {
	Health(ctx context.Context) error
}

// PingerFunc adapts a function to Pinger.
type PingerFunc func(context.Context) error

// Health calls f.
func (f PingerFunc) Health(ctx context.Context) error { return f(ctx) }

// DocsConfig controls the Swagger UI.
type DocsConfig struct {
	Enabled   bool
	AuthToken string
}

// RouterConfig carries everything the router needs.
type RouterConfig struct {
	GinConfig gincommon.Config
	Docs      DocsConfig

	// Readiness checks, by name (LLD §11.6: the DB pool; for ingest also SQS).
	// The worker's readiness never depends on holding the leader lease.
	Readiness map[string]Pinger
	// Liveness checks (process-level only).
	Liveness map[string]Pinger

	// Settlement enables UM-I2 (api process only).
	Settlement *SettlementConfig
	// Usage enables UM-T1 and UM-I1; Operator UM-O1 to UM-O7.
	Usage    *UsageConfig
	Operator *OperatorConfig
}

// Router wraps a gin.Engine.
type Router struct {
	engine *gin.Engine
}

// Handler returns the http.Handler for an http.Server.
func (r *Router) Handler() http.Handler { return r.engine }

// NewRouter builds the engine with gincommon's observability middlewares and
// the health endpoints and the business routes (LLD §5).
func NewRouter(cfg RouterConfig) *Router {
	engine := gin.New()
	// Route on the escaped path, so an encoded "/" never reaches a route that
	// an Istio path rule would have refused (as Entitlements, UM-OQ-3).
	engine.UseRawPath = true
	// A known path with an unsupported method answers 405, not 404 (LLD §5.5).
	engine.HandleMethodNotAllowed = true
	engine.Use(gincommon.ObservabilityMiddlewares(cfg.GinConfig)...)

	engine.GET("/livez", healthHandler(cfg.Liveness))
	engine.GET("/readyz", healthHandler(cfg.Readiness))
	// The event contract (LLD §7.5); public metadata, served in every environment.
	engine.GET("/asyncapi", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/yaml; charset=utf-8", apispec.AsyncAPISpec)
	})

	if cfg.Settlement != nil {
		engine.POST("/api/v1/internal/tenants/:id/usage/addon-settlements", settlementHandler(*cfg.Settlement))
	}

	registerUsageRoutes(engine, cfg.Usage, cfg.Operator)

	if cfg.Docs.Enabled {
		registerDocsRoutes(engine, cfg.Docs)
	}
	return &Router{engine: engine}
}

// healthHandler answers 200 when every check passes, else 503 naming the
// first failing check. The error text is not returned: it can carry DSNs.
func healthHandler(checks map[string]Pinger) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		for name, p := range checks {
			if p == nil {
				continue
			}
			if err := p.Health(ctx); err != nil {
				gincommon.AbortWithProblem(c, problem.NewServiceUnavailableError("readiness check failed: "+name))
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}

func registerDocsRoutes(engine *gin.Engine, docs DocsConfig) {
	swagger := ginSwagger.WrapHandler(swaggerFiles.Handler)
	engine.GET("/swagger/*any", func(c *gin.Context) {
		// Constant-time: the token must not be recoverable by timing. An empty
		// token leaves the docs open; cmd/server refuses that outside dev.
		if docs.AuthToken != "" && subtle.ConstantTimeCompare([]byte(c.GetHeader("Authorization")), []byte("Bearer "+docs.AuthToken)) != 1 {
			gincommon.AbortWithProblem(c, problem.NewUnauthorizedError("a valid docs token is required"))
			return
		}
		swagger(c)
	})
}
