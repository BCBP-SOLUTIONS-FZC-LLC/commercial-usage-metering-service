package main

import (
	"os"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/entitlementsclient"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/envx"
)

// defaultSettlementCaller is SETTLEMENT_CALLER_PRINCIPAL's default (LLD §12):
// Entitlements' API and reconciler pods share this ServiceAccount.
const defaultSettlementCaller = "cluster.local/ns/commercial/sa/commercial-entitlements"

// settlementConfig wires UM-I2 on the app pool: the route binds its path
// tenant, so RLS admits only that tenant's rows (LLD §4.3, §8.7).
func settlementConfig(pool *pgcommon.Pool, ent *entitlementsclient.Client) *httpadapter.SettlementConfig {
	tx := postgres.NewTxRunner(pool)
	svc := service.NewSettlementService(service.SettleDeps{
		Tx: tx, Store: postgres.CloseStore{}, Settlements: postgres.CloseStore{}, Sync: postgres.SyncStore{},
		Progress: postgres.IngestProgressStore{}, Entitlements: ent, Observer: metrics.Close{},
	}, service.SettleConfig{
		DrawdownEnabled: envx.Bool("FEATURE_ADDON_DRAWDOWN", false),
		MaxIngestLag:    envx.Duration("SETTLEMENT_MAX_INGEST_LAG", 120*time.Second),
	})
	return &httpadapter.SettlementConfig{
		Settler:         svc,
		Idempotency:     service.NewIdempotency(tx, postgres.IdempotencyStore{}),
		CallerPrincipal: envx.String("SETTLEMENT_CALLER_PRINCIPAL", defaultSettlementCaller),
	}
}

// newEntitlementsClient is ENT-I1 and ENT-I3 for the api (UM-I2 and the
// re-close of a corrected period).
func newEntitlementsClient() (*entitlementsclient.Client, error) {
	return entitlementsclient.New(entitlementsclient.Config{
		BaseURL: os.Getenv("ENTITLEMENTS_BASE_URL"), Timeout: envx.Duration("ENTITLEMENTS_TIMEOUT", 2*time.Second),
		DrawdownTimeout: envx.Duration("ENTITLEMENTS_DRAWDOWN_TIMEOUT", 12*time.Second),
		ServiceToken:    os.Getenv("ENTITLEMENTS_SERVICE_TOKEN"), Observe: metrics.ObserveEntitlementsRequest,
	})
}
