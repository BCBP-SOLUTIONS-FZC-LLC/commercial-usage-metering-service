package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// ReconDeps wires the reconciliation (UM-O2, UM-O3). Every store call runs on
// the sysPool: the tables are global and usage_events is read across tenants.
type ReconDeps struct {
	Tx       port.TxRunner
	Store    port.ReconStore
	Source   port.ReconSource
	Audit    port.AuditEnqueuer // optional
	IDs      port.IDGenerator
	Observer port.ReconObserver // optional
}

// ReconConfig is §8.11's configuration.
type ReconConfig struct {
	Columns    domain.CURColumns      // RECON_CSV_COLUMNS
	ModelMap   map[string]string      // PROVIDER_MODEL_MAP: provider model id → backend
	Thresholds domain.ReconThresholds // RECON_DELTA_PCT / RECON_DELTA_TOKENS
	Bucket     string                 // RECON_SOURCE_BUCKET: the only bucket a source_ref may name
	RunTimeout time.Duration          // RECON_RUN_TIMEOUT, 10 min
	Now        func() time.Time
	// Spawn runs a started run in the background; tests run it inline.
	Spawn func(func())
}

// ReconService starts and reports reconciliation runs.
type ReconService struct {
	d   ReconDeps
	cfg ReconConfig
	sem chan struct{} // bounds the runs executing at once in this process
}

// maxConcurrentRecons bounds the reconciliations a process runs together: each
// holds a parsed export in memory, and UM-O2 runs in the api beside tenant traffic.
const maxConcurrentRecons = 2

// NewReconService wires it.
func NewReconService(d ReconDeps, cfg ReconConfig) *ReconService {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.RunTimeout <= 0 {
		cfg.RunTimeout = 10 * time.Minute
	}
	if cfg.Spawn == nil {
		cfg.Spawn = func(f func()) { go f() }
	}
	if cfg.Thresholds == (domain.ReconThresholds{}) {
		cfg.Thresholds = domain.ReconThresholds{Pct: 2, Tokens: 1_000_000}
	}
	return &ReconService{d: d, cfg: cfg, sem: make(chan struct{}, maxConcurrentRecons)}
}

// ReconRequest is UM-O2's body.
type ReconRequest struct {
	Month      string
	Provider   string
	SourceKind string
	SourceRef  string
	Reason     string
	OperatorID string
}

// ProviderBedrock is the only provider in Phase 1 (§8.11).
const ProviderBedrock = "bedrock"

// Start is UM-O2: validate, record the run as running, and run it in the
// background (202). Errors: domain.ErrReasonRequired, ErrInvalidMonth (the
// month must have ended), ErrInvalidSource, ErrRunExists.
func (s *ReconService) Start(ctx context.Context, req ReconRequest) (string, error) {
	if strings.TrimSpace(req.Reason) == "" {
		return "", domain.ErrReasonRequired
	}
	now := s.cfg.Now()
	month, err := ParseMonth(req.Month, now)
	if err != nil || req.Month == "" || !month.Before(domain.MonthStart(now)) {
		return "", domain.ErrInvalidMonth
	}
	if req.Provider != ProviderBedrock || (req.SourceKind != domain.SourceCUR && req.SourceKind != domain.SourceManual) {
		return "", fmt.Errorf("%w: provider must be bedrock and source_kind cur or manual", domain.ErrInvalidSource)
	}
	if err := s.checkRef(req.SourceRef); err != nil {
		return "", err
	}
	run := port.NewReconRun{RunID: s.d.IDs.NewEventID(), Month: month, Provider: req.Provider, SourceKind: req.SourceKind,
		SourceRef: req.SourceRef, RequestedBy: req.OperatorID, Reason: strings.TrimSpace(req.Reason), StaleAfter: s.staleAfter()}
	var id string
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		id, err = s.d.Store.StartRun(ctx, run)
		return err
	}); err != nil {
		return "", err
	}
	run.RunID = id
	s.cfg.Spawn(func() {
		s.sem <- struct{}{}
		defer func() { <-s.sem }()
		_ = s.executeSafe(context.WithoutCancel(ctx), run)
	})
	return id, nil
}

// checkRef accepts only s3://<RECON_SOURCE_BUCKET>/<key>.
func (s *ReconService) checkRef(ref string) error {
	rest, ok := strings.CutPrefix(ref, "s3://")
	bucket, key, _ := strings.Cut(rest, "/")
	if !ok || s.cfg.Bucket == "" || bucket != s.cfg.Bucket || key == "" || strings.Contains(key, "..") {
		return fmt.Errorf("%w: source_ref must be s3://%s/<key>", domain.ErrInvalidSource, s.cfg.Bucket)
	}
	return nil
}

// executeSafe is Execute in a background goroutine: a panic fails the run
// instead of the api process.
func (s *ReconService) executeSafe(ctx context.Context, run port.NewReconRun) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = s.fail(ctx, run, fmt.Errorf("panic: %v", r))
		}
	}()
	return s.Execute(ctx, run)
}

// Execute runs §8.11 steps 1–4 for a started run: parse the export, sum the
// month's usage, write totals, findings and the AL-5 entry in one
// transaction. A failure marks the run failed with its reason; it can be
// started again with the same source.
func (s *ReconService) Execute(ctx context.Context, run port.NewReconRun) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.RunTimeout)
	defer cancel()
	tot, findings, err := s.compute(ctx, run)
	if err == nil {
		over := 0
		for i := range findings {
			findings[i].FindingID = s.d.IDs.NewEventID()
			if findings[i].OverThreshold {
				over++
			}
		}
		err = s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			if err := s.d.Store.CompleteRun(ctx, run.RunID, tot, findings); err != nil {
				return err
			}
			return s.audit(ctx, run, domain.RunCompleted, map[string]any{"ingested_tokens": tot.IngestedTokens,
				"provider_tokens": tot.ProviderTokens, "delta_tokens": tot.DeltaTokens, "findings": len(findings), "over_threshold": over})
		})
		if err == nil {
			if s.d.Observer != nil {
				s.d.Observer.ReconCompleted(run.Provider, tot.DeltaTokens, over)
			}
			return nil
		}
	}
	return s.fail(ctx, run, err)
}

// redactions remove what a storage error can carry that an operator reading
// UM-O3 (and the AL-5 entry) does not need: ARNs, request ids, URLs and
// account ids (an ARN is redacted whole, so its account id goes with it).
var redactions = []*regexp.Regexp{
	regexp.MustCompile(`arn:aws[a-z-]*:[^\s"',]+`),
	regexp.MustCompile(`(?i)request ?id:? ?[A-Za-z0-9-]{8,}`),
	regexp.MustCompile(`https?://[^\s"',]+`),
	regexp.MustCompile(`(?i)(account|acct)[ -]?(id)?:? ?\d{12}\b`),
}

// failureReason is err's text for the run's last_error: redacted and cut.
func failureReason(err error) string {
	// A NUL would make platform-audit drop the AL-5 entry (its rule 9) and
	// Postgres refuse the text.
	reason := strings.ReplaceAll(err.Error(), "\x00", "")
	for _, re := range redactions {
		reason = re.ReplaceAllString(reason, "[redacted]")
	}
	if r := []rune(reason); len(r) > 500 {
		reason = string(r[:500])
	}
	return reason
}

// fail marks the run failed with err as its reason, with its AL-5 entry.
func (s *ReconService) fail(ctx context.Context, run port.NewReconRun, err error) error {
	reason := failureReason(err)
	failErr := s.d.Tx.RunInTx(context.WithoutCancel(ctx), func(ctx context.Context) error {
		if err := s.d.Store.FailRun(ctx, run.RunID, reason); err != nil {
			return err
		}
		return s.audit(ctx, run, domain.RunFailed, map[string]any{"error": reason})
	})
	return errors.Join(err, failErr)
}

func (s *ReconService) compute(ctx context.Context, run port.NewReconRun) (domain.ReconTotals, []domain.ReconFinding, error) {
	body, err := s.d.Source.Open(ctx, run.SourceRef)
	if err != nil {
		return domain.ReconTotals{}, nil, fmt.Errorf("open source: %w", err)
	}
	provider, err := domain.ParseCUR(body, s.cfg.Columns, run.Month)
	_ = body.Close()
	if err != nil {
		return domain.ReconTotals{}, nil, err
	}
	var ingested map[domain.BackendDay]int64
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		ingested, err = s.d.Store.IngestedByBackendDay(ctx, run.Month, s.cfg.RunTimeout)
		return err
	}); err != nil {
		return domain.ReconTotals{}, nil, fmt.Errorf("ingested usage: %w", err)
	}
	tot, findings := domain.Reconcile(provider, ingested, s.cfg.ModelMap, s.cfg.Thresholds)
	return tot, findings, nil
}

// audit writes the run's commercial.cross_tenant_job.ran (§8.11 step 4,
// §10.6) in the run's final transaction.
func (s *ReconService) audit(ctx context.Context, run port.NewReconRun, status string, meta map[string]any) error {
	if s.d.Audit == nil {
		return nil
	}
	meta["job"], meta["run_id"], meta["status"] = "reconciliation", run.RunID, status
	meta["month"], meta["provider"], meta["source_kind"] = run.Month.Format("2006-01"), run.Provider, run.SourceKind
	now := s.cfg.Now()
	return s.d.Audit.Enqueue(ctx, domain.AuditEntry{
		TenantID: domain.PlatformTenantID, EntryType: domain.AuditCrossTenantJobRan, Action: "reconciliation." + status,
		SourceEventType: domain.AuditSourceJobRan, TargetType: "reconciliation_run", TargetID: run.RunID,
		OccurredAt: now, Metadata: meta, KeyParts: []string{"reconciliation", run.RunID, status, now.UTC().Format(time.RFC3339Nano)},
	})
}

// Run is UM-O3.
func (s *ReconService) Run(ctx context.Context, runID string) (domain.ReconRun, error) {
	var r domain.ReconRun
	err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		r, err = s.d.Store.Run(ctx, runID)
		return err
	})
	return r, err
}

// FailStale marks runs an api restart interrupted as failed, so they can be
// started again (run at api start).
func (s *ReconService) FailStale(ctx context.Context) (int, error) {
	n := 0
	err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		n, err = s.d.Store.FailStale(ctx, s.staleAfter())
		return err
	})
	return n, err
}

// staleAfter is how long a run may stay running before it counts as
// interrupted: twice RECON_RUN_TIMEOUT, so an original that timed out has
// already written its failure and cannot overwrite a restart.
func (s *ReconService) staleAfter() time.Duration { return 2 * s.cfg.RunTimeout }
