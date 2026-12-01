package main

import (
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/entitlementsclient"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/envx"
)

// defaultInternalReaders is INTERNAL_READ_PRINCIPALS' default (LLD §5.2).
const defaultInternalReaders = "cluster.local/ns/commercial/sa/commercial-entitlements,cluster.local/ns/billing/sa/commercial-billing"

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// usageConfigs wires UM-T1, UM-I1 and the operator routes. The tenant
// routes and UM-O1, O4, O5 run on the app pool with the path tenant bound
// (RLS); UM-O7 spans tenants and runs on the sysPool (LLD §4.3, §10.3).
func usageConfigs(pool, sysPool *pgcommon.Pool, ent *entitlementsclient.Client, audit *postgres.AuditEnqueuer) (*httpadapter.UsageConfig, *httpadapter.OperatorConfig, error) {
	validator, err := eventbus.NewValidator()
	if err != nil {
		return nil, nil, err
	}
	warnPct := envx.Int("QUOTA_WARNING_PCT", domain.DefaultWarningPct)
	tx := postgres.NewTxRunner(pool)
	views := service.NewQueryService(tx, postgres.QueryStore{}, postgres.IngestProgressStore{}, warnPct, nil)
	drift := service.NewQueryService(postgres.NewTxRunner(sysPool), postgres.QueryStore{}, nil, warnPct, nil)

	lateWindow := envx.Duration("LATE_RECORD_REVISION_WINDOW", 336*time.Hour)
	closeStore := postgres.CloseStore{LateWindow: lateWindow}
	closer := service.NewCloseService(service.CloseDeps{
		Tx: tx, Store: closeStore, Settlements: closeStore, Limits: postgres.SyncStore{},
		Entitlements: ent, Publisher: eventbus.NewPublisher(validator, "api", gincommon.SpanTraceID),
		IDs: eventbus.IDs{}, Observer: metrics.Close{}, Audit: audit,
	}, service.CloseConfig{
		DrawdownEnabled: envx.Bool("FEATURE_ADDON_DRAWDOWN", false),
		LateWindow:      lateWindow,
	})
	ops := service.NewOperatorService(service.OperatorDeps{
		Tx: tx, Queries: postgres.QueryStore{}, Close: closeStore, Lifecycle: postgres.LifecycleStore{},
		Sync: postgres.SyncStore{}, Closer: closer, Audit: audit, IDs: eventbus.IDs{},
	})
	return &httpadapter.UsageConfig{
			Views:              views,
			InternalPrincipals: splitList(envx.String("INTERNAL_READ_PRINCIPALS", defaultInternalReaders)),
		}, &httpadapter.OperatorConfig{
			Months: views, Drift: drift, Ops: ops,
			Idempotency: service.NewIdempotency(tx, postgres.IdempotencyStore{}),
		}, nil
}
