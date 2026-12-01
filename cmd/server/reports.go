package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/s3source"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/envx"
)

// curColumns reads RECON_CSV_COLUMNS (JSON {date, model, tokens[],
// token_unit}); unset gives Finance's approved layout (FN-A, B-55).
func curColumns() (domain.CURColumns, error) {
	cols := domain.DefaultCURColumns
	if v := strings.TrimSpace(os.Getenv("RECON_CSV_COLUMNS")); v != "" {
		cols = domain.CURColumns{}
		if err := json.Unmarshal([]byte(v), &cols); err != nil {
			return cols, fmt.Errorf("RECON_CSV_COLUMNS must be {date, model, tokens[], token_unit}: %w", err)
		}
		if cols.Date == "" || cols.Model == "" || len(cols.Tokens) == 0 {
			return cols, fmt.Errorf("RECON_CSV_COLUMNS needs date, model and tokens")
		}
		if cols.TokenUnit == 0 {
			cols.TokenUnit = 1
		}
	}
	return cols, nil
}

// reportServices wires UM-O2, UM-O3 and UM-O6 on the sysPool: the
// reconciliation and report tables are global, and the run reads every
// tenant's usage_events (LLD §4.2.10, §4.2.11, §8.11). Runs an api restart
// interrupted are marked failed here, so they can be started again.
func reportServices(ctx context.Context, sysPool *pgcommon.Pool, s3c *s3.Client, audit *postgres.AuditEnqueuer, log postgres.Log) (*service.ReconService, *service.TrialReportService, error) {
	cols, err := curColumns()
	if err != nil {
		return nil, nil, err
	}
	modelMap, err := envx.StringMap("PROVIDER_MODEL_MAP")
	if err != nil {
		return nil, nil, err
	}
	tx := postgres.NewTxRunner(sysPool)
	recon := service.NewReconService(service.ReconDeps{
		Tx: tx, Store: postgres.ReconStore{}, Source: s3source.New(s3c), Audit: audit, IDs: eventbus.IDs{}, Observer: metrics.Recon{},
	}, service.ReconConfig{
		Columns: cols, ModelMap: modelMap,
		Thresholds: domain.ReconThresholds{Pct: envx.Float("RECON_DELTA_PCT", 2), Tokens: int64(envx.Int("RECON_DELTA_TOKENS", 1_000_000))},
		Bucket:     strings.TrimSpace(os.Getenv("RECON_SOURCE_BUCKET")),
		RunTimeout: envx.Duration("RECON_RUN_TIMEOUT", 10*time.Minute),
	})
	if n, err := recon.FailStale(ctx); err != nil {
		log.Warn("reconciliation: stale-run sweep failed", map[string]interface{}{"error": err.Error()})
	} else if n > 0 {
		log.Warn("reconciliation: runs interrupted by a restart marked failed", map[string]interface{}{"runs": n})
	}
	reports := service.NewTrialReportService(tx, postgres.TrialReportStore{}, nil, eventbus.IDs{}, nil)
	return recon, reports, nil
}

// newS3Client is the reconciliation bucket reader; AWS_ENDPOINT_URL (floci
// in dev) switches to path-style addressing.
func newS3Client(cfg aws.Config) *s3.Client {
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		if ep := os.Getenv("AWS_ENDPOINT_URL"); ep != "" {
			o.BaseEndpoint, o.UsePathStyle = &ep, true
		}
	})
}
