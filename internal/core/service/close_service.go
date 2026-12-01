package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// CloseObserver records the close jobs' metrics (LLD §11.2). May be no-ops.
type CloseObserver interface {
	PeriodClosed(d time.Duration)
	Settlement(kind domain.SettlementKind, outcome string, tokens int64)
	LateBeyondWindow(n int64)
}

// CloseConfig configures the close jobs (LLD §12).
type CloseConfig struct {
	DrawdownEnabled bool          // FEATURE_ADDON_DRAWDOWN
	IngestGrace     time.Duration // PERIOD_CLOSE_INGEST_GRACE
	MaxWait         time.Duration // PERIOD_CLOSE_MAX_WAIT
	OverdueAfter    time.Duration // PERIOD_OVERDUE_AFTER (catch-up)
	EntMaxAge       time.Duration // CLOSE_ENT_MAX_AGE
	EntWait         time.Duration // CLOSE_ENT_WAIT
	Concurrency     int           // CLOSE_CONCURRENCY
	LateWindow      time.Duration // LATE_RECORD_REVISION_WINDOW
	PollEvery       time.Duration // watermark poll (10 s)
	Now             func() time.Time
	Sleep           func(ctx context.Context, d time.Duration) error
}

func (c *CloseConfig) defaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&c.IngestGrace, 2*time.Minute)
	def(&c.MaxWait, 30*time.Minute)
	def(&c.OverdueAfter, 65*time.Minute)
	def(&c.EntMaxAge, 5*time.Minute)
	def(&c.EntWait, 60*time.Second)
	def(&c.LateWindow, 336*time.Hour)
	def(&c.PollEvery, 10*time.Second)
	if c.Concurrency <= 0 {
		c.Concurrency = 8
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Sleep == nil {
		c.Sleep = sleepCtx
	}
}

// CloseDeps are the close jobs' collaborators. APICount and Watermark may be
// nil: no final sample, no watermark wait (ingest_complete false).
type CloseDeps struct {
	Tx           port.TxRunner
	Store        port.CloseStore
	Settlements  port.SettlementStore
	Limits       port.SyncStore // SaveEffectiveLimits for the ENT-I1 refresh
	Entitlements port.EntitlementsClient
	APICount     port.APICountSource
	Watermark    port.QueueWatermark
	Publisher    port.EventPublisher
	IDs          port.IDGenerator
	Observer     CloseObserver
	Audit        port.AuditEnqueuer // optional: AL-5 job entries (§10.6)
}

// CloseService runs period-close, period-close-catchup and
// late-usage-reclose (LLD §8.6, §9.4).
type CloseService struct {
	d   CloseDeps
	cfg CloseConfig

	mu          sync.Mutex
	entDeadline time.Time // one CLOSE_ENT_WAIT per run, shared by every tenant
}

// NewCloseService wires the service.
func NewCloseService(d CloseDeps, cfg CloseConfig) *CloseService {
	cfg.defaults()
	return &CloseService{d: d, cfg: cfg}
}

// CloseReport summarises one run.
type CloseReport struct {
	RunID          string
	Closed         int
	Skipped        int
	Settlements    int
	IngestComplete bool
}

// Close is period-close (catchup false) or period-close-catchup (true):
// mark ended periods closing, take the final API sample, wait for the ingest
// watermark, close each tenant in one transaction, report the drawdowns,
// and ask the worker for the new month's render and restores (§8.6). Every
// step is resumable from usage_periods.status.
func (s *CloseService) Close(ctx context.Context, catchup bool) (CloseReport, error) {
	start := s.cfg.Now()
	s.mu.Lock()
	s.entDeadline = start.Add(s.cfg.EntWait)
	s.mu.Unlock()
	rep := CloseReport{RunID: s.d.IDs.NewEventID()}
	job, month := "period-close", domain.MonthStart(start).AddDate(0, -1, 0).Format("2006-01")
	// §8.6 step 7: period-close's target is the month it closed; the
	// catch-up's is the run (it closes whatever is overdue, B-48).
	target := auditTarget{"usage_period", month}
	if catchup {
		job, month, target = "period-close-catchup", "", auditTarget{"job_run", rep.RunID}
	}
	counts := func(extra map[string]any) map[string]any {
		m := map[string]any{"run_id": rep.RunID, "closed": rep.Closed, "skipped": rep.Skipped,
			"settlements": rep.Settlements, "ingest_complete": rep.IngestComplete}
		if month != "" {
			m["month"] = month
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	// A run that stops early still writes its entry (§10.6: every run).
	aborted := func(step string, err error) (CloseReport, error) {
		return rep, errors.Join(err, s.auditRun(ctx, job, target, counts(map[string]any{"aborted_at": step, "failures": 1})))
	}
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		_, err := s.d.Store.MarkClosing(ctx, start, rep.RunID)
		return err
	}); err != nil {
		return aborted("mark_closing", fmt.Errorf("mark closing: %w", err))
	}
	before := start
	if catchup {
		before = start.Add(-s.cfg.OverdueAfter) // only overdue periods
	}
	keys, err := s.closingKeys(ctx, before)
	if err != nil {
		return aborted("closing_periods", err)
	}
	if len(keys) > 0 {
		s.finalSample(ctx, keys)
		rep.IngestComplete = s.waitWatermark(ctx, keys)
	}

	var mu sync.Mutex
	var errs []error
	sem := make(chan struct{}, s.cfg.Concurrency)
	var wg sync.WaitGroup
	for _, k := range keys {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(k port.PeriodKey) {
			defer func() { <-sem; wg.Done() }()
			closed, err := s.closeOne(ctx, k, rep.RunID, rep.IngestComplete)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				errs = append(errs, fmt.Errorf("close %s %s: %w", k.TenantID, k.PeriodStart.Format(time.RFC3339), err))
			case closed:
				rep.Closed++
			default:
				rep.Skipped++
			}
		}(k)
	}
	wg.Wait()

	n, err := s.SettlePending(ctx, "")
	rep.Settlements = n
	if err != nil {
		errs = append(errs, err)
	}
	if err := s.auditRun(ctx, job, target, counts(map[string]any{"failures": len(errs)})); err != nil {
		errs = append(errs, err)
	}
	if rep.Closed > 0 {
		// §8.6 steps 5–6: the worker renders the new month, reads the
		// ceilings back and emits the window_reset restores.
		if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			_, err := s.d.Store.RequestSyncAll(ctx, s.cfg.Now())
			return err
		}); err != nil {
			errs = append(errs, fmt.Errorf("request new-month sync: %w", err))
		}
	}
	return rep, errors.Join(errs...)
}

func (s *CloseService) closingKeys(ctx context.Context, before time.Time) ([]port.PeriodKey, error) {
	var out []port.PeriodKey
	var after port.PeriodKey
	for {
		var page []port.PeriodKey
		if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			var err error
			page, err = s.d.Store.ClosingPeriods(ctx, before, after, 500)
			return err
		}); err != nil {
			return nil, fmt.Errorf("closing periods: %w", err)
		}
		out = append(out, page...)
		if len(page) < 500 {
			return out, nil
		}
		after = page[len(page)-1]
	}
}

// finalSample reads each closing period's month counter before the keys
// expire (§8.2 step 4). A failed read leaves the last sample: the API
// totals' known loss (§9.5).
func (s *CloseService) finalSample(ctx context.Context, keys []port.PeriodKey) {
	if s.d.APICount == nil {
		return
	}
	byMonth := map[time.Time][]port.PeriodKey{}
	for _, k := range keys {
		m := domain.MonthStart(k.PeriodStart)
		byMonth[m] = append(byMonth[m], k)
	}
	now := s.cfg.Now()
	for month, ks := range byMonth {
		ids := make([]string, len(ks))
		for i, k := range ks {
			ids[i] = k.TenantID
		}
		counts, err := s.d.APICount.Read(ctx, ids, month)
		if err != nil {
			continue
		}
		for _, k := range ks {
			n, ok := counts[k.TenantID]
			if !ok {
				continue
			}
			_ = s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
				return s.d.Store.SetFinalSample(ctx, k, n, now)
			})
		}
	}
}

// waitWatermark is §8.6 step 2: gateway-usage-q drained at least
// PERIOD_CLOSE_INGEST_GRACE after the latest boundary, or give up after
// PERIOD_CLOSE_MAX_WAIT. It reports whether the watermark was reached.
func (s *CloseService) waitWatermark(ctx context.Context, keys []port.PeriodKey) bool {
	if s.d.Watermark == nil {
		return false
	}
	var boundary time.Time
	for _, k := range keys {
		m := domain.MonthlyPeriodFor(k.PeriodStart).End
		if m.After(s.cfg.Now()) {
			m = s.cfg.Now()
		}
		if m.After(boundary) {
			boundary = m
		}
	}
	deadline := boundary.Add(s.cfg.MaxWait)
	for {
		now := s.cfg.Now()
		if !now.Before(boundary.Add(s.cfg.IngestGrace)) {
			if drained, err := s.d.Watermark.Drained(ctx); err == nil && drained {
				return true
			}
		}
		if !now.Before(deadline) {
			return false
		}
		if err := s.cfg.Sleep(ctx, s.cfg.PollEvery); err != nil {
			return false
		}
	}
}

// refreshLimits re-reads ENT-I1 for a tenant whose last read is older than
// CLOSE_ENT_MAX_AGE, retrying for up to CLOSE_ENT_WAIT; after that the
// close uses the read it has (§8.6 step 3, §9.5).
func (s *CloseService) refreshLimits(ctx context.Context, tenantID string, readAt *time.Time) {
	if readAt != nil && s.cfg.Now().Sub(*readAt) <= s.cfg.EntMaxAge {
		return
	}
	// The wait is per run: with Entitlements down, the first tenants use it
	// up and the rest close at once with the read they have (§9.5, B-40).
	s.mu.Lock()
	deadline := s.entDeadline
	s.mu.Unlock()
	for wait := time.Second; ; wait = min(wait*2, 15*time.Second) {
		e, err := s.d.Entitlements.EffectiveLimits(ctx, tenantID)
		if err == nil {
			_ = s.d.Tx.RunInTx(ctx, func(ctx context.Context) error { return s.d.Limits.SaveEffectiveLimits(ctx, e) })
			return
		}
		if errors.Is(err, domain.ErrTenantUnknown) || errors.Is(err, domain.ErrEntitlementsRejected) ||
			!s.cfg.Now().Add(wait).Before(deadline) {
			return
		}
		if s.cfg.Sleep(ctx, wait) != nil {
			return
		}
	}
}

// closeOne closes one period in one transaction (§8.6 step 3). It reports
// false when the period was already closed or is gone.
func (s *CloseService) closeOne(ctx context.Context, k port.PeriodKey, runID string, ingestComplete bool) (bool, error) {
	started := s.cfg.Now()
	var pre port.CloseSnapshot
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		pre, err = s.d.Store.Snapshot(ctx, k)
		return err
	}); err != nil {
		return false, err
	}
	if !pre.Found || pre.Status == domain.PeriodClosed {
		return false, nil
	}
	s.refreshLimits(ctx, k.TenantID, pre.ReadAt)

	closed := false
	err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		closed = false
		if err := s.d.Store.LockTenant(ctx, k.TenantID); err != nil {
			return err
		}
		snap, err := s.d.Store.Snapshot(ctx, k)
		if err != nil || !snap.Found || snap.Status == domain.PeriodClosed {
			return err
		}
		in := snap.Inputs
		in.Revision, in.DrawdownEnabled, in.IngestComplete, in.RunID, in.ClosedAt = 1, s.cfg.DrawdownEnabled, ingestComplete, runID, s.cfg.Now()
		if err := s.saveRevision(ctx, in, snap.NextSeq, domain.SettlementPeriodClose); err != nil {
			return err
		}
		if err := s.d.Store.ArmWindowReset(ctx, k); err != nil {
			return err
		}
		closed = true
		return nil
	})
	if err == nil && closed {
		s.d.Observer.PeriodClosed(s.cfg.Now().Sub(started))
	}
	return closed, err
}

// saveRevision computes and stores a revision, its settlement (N > 0) and
// its UsagePeriodClosed, in the caller's transaction.
func (s *CloseService) saveRevision(ctx context.Context, in domain.CloseInputs, seq int, kind domain.SettlementKind) error {
	t, err := domain.ComputeClose(in)
	if err != nil {
		return err
	}
	if err := s.d.Store.SaveTotals(ctx, t); err != nil {
		return err
	}
	if t.Unsettled > 0 {
		if err := s.d.Store.InsertSettlement(ctx, port.Settlement{
			TenantID: in.TenantID, PeriodStart: in.Period.Start, Seq: seq, Kind: kind, Tokens: t.Unsettled,
			RequestID: domain.SettlementRequestID(in.TenantID, in.Period.Start, kind, seq),
		}); err != nil {
			return fmt.Errorf("insert settlement: %w", err)
		}
	}
	if err := s.d.Publisher.Enqueue(ctx, s.d.IDs.NewEventID(), domain.PeriodClosedEvent(t)); err != nil {
		return fmt.Errorf("enqueue UsagePeriodClosed: %w", err)
	}
	return nil
}

// SettlePending reports pending settlements through ENT-I3, each with its
// stored request_id (§8.6 step 4, USG-INV-8). A non-retryable 4xx makes it
// failed; anything else leaves it pending for the next run. tenantID ""
// covers every tenant. It returns how many were recorded.
func (s *CloseService) SettlePending(ctx context.Context, tenantID string) (int, error) {
	if !s.cfg.DrawdownEnabled {
		return 0, nil
	}
	return settlePending(ctx, s.d.Tx, s.d.Settlements, s.d.Entitlements, s.d.Observer, tenantID)
}

func settlePending(ctx context.Context, tx port.TxRunner, store port.SettlementStore, ent port.EntitlementsClient, obs CloseObserver, tenantID string) (int, error) {
	var pending []port.Settlement
	if err := tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		pending, err = store.PendingSettlements(ctx, tenantID, 500)
		return err
	}); err != nil {
		return 0, fmt.Errorf("pending settlements: %w", err)
	}
	recorded := 0
	var errs []error
	for _, p := range pending {
		res, err := ent.RecordDrawdown(ctx, domain.Drawdown{TenantID: p.TenantID, PeriodStart: p.PeriodStart, Tokens: p.Tokens, RequestID: p.RequestID})
		var saveErr error
		switch {
		case err == nil:
			saveErr = tx.RunInTx(ctx, func(ctx context.Context) error { return store.RecordSettlement(ctx, p, res) })
			obs.Settlement(p.Kind, "recorded", p.Tokens)
			recorded++
		case errors.Is(err, domain.ErrEntitlementsRejected):
			saveErr = tx.RunInTx(ctx, func(ctx context.Context) error { return store.FailSettlement(ctx, p, err.Error(), true) })
			obs.Settlement(p.Kind, "failed", 0)
			errs = append(errs, fmt.Errorf("settlement %s failed: %w", p.RequestID, err))
		default:
			saveErr = tx.RunInTx(ctx, func(ctx context.Context) error { return store.FailSettlement(ctx, p, err.Error(), false) })
			obs.Settlement(p.Kind, "retry", 0)
			errs = append(errs, fmt.Errorf("settlement %s pending: %w", p.RequestID, err))
		}
		if saveErr != nil {
			errs = append(errs, saveErr)
		}
	}
	return recorded, errors.Join(errs...)
}

// Reclose is late-usage-reclose (§9.4): every closed period, ended inside
// LATE_RECORD_REVISION_WINDOW, with late records or corrections not in its
// latest revision gets revision + 1, a late_reclose settlement for any rise
// of addon_consumed, and UsagePeriodClosed with the new revision. Late
// records outside the window are only counted.
func (s *CloseService) Reclose(ctx context.Context) (int, error) {
	runID := s.d.IDs.NewEventID()
	since := s.cfg.Now().Add(-s.cfg.LateWindow)
	var keys []port.PeriodKey
	var beyond int64
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		if keys, err = s.d.Store.RecloseCandidates(ctx, since, 1000); err != nil {
			return err
		}
		// late-usage-reclose runs daily: count what arrived since the last run.
		beyond, err = s.d.Store.LateBeyondWindow(ctx, since, 24*time.Hour)
		return err
	}); err != nil {
		return 0, errors.Join(fmt.Errorf("re-close candidates: %w", err), s.auditRun(ctx, "late-usage-reclose",
			auditTarget{"job_run", runID}, map[string]any{"run_id": runID, "aborted_at": "candidates", "failures": 1}))
	}
	s.d.Observer.LateBeyondWindow(beyond)
	n := 0
	var errs []error
	for _, k := range keys {
		done := false
		err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			if err := s.d.Store.LockTenant(ctx, k.TenantID); err != nil {
				return err
			}
			var err error
			_, done, err = s.RecloseInTx(ctx, k, runID)
			return err
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("re-close %s %s: %w", k.TenantID, k.PeriodStart.Format(time.RFC3339), err))
			continue
		}
		if done {
			n++
		}
	}
	if _, err := s.SettlePending(ctx, ""); err != nil {
		errs = append(errs, err)
	}
	if err := s.auditRun(ctx, "late-usage-reclose", auditTarget{"job_run", runID},
		map[string]any{"run_id": runID, "reclosed": n, "beyond_window": beyond, "failures": len(errs)}); err != nil {
		errs = append(errs, err)
	}
	return n, errors.Join(errs...)
}

// RecloseInTx writes the next revision of a closed period in the caller's
// transaction, which must hold the tenant lock (§9.1, §9.4, §8.12): totals,
// a late_reclose settlement for any rise of addon_consumed, and
// UsagePeriodClosed. It reports false when the period is not closed.
func (s *CloseService) RecloseInTx(ctx context.Context, k port.PeriodKey, runID string) (int, bool, error) {
	snap, err := s.d.Store.Snapshot(ctx, k)
	if err != nil || !snap.Found || snap.Status != domain.PeriodClosed || snap.LastTotal == nil {
		return 0, false, err
	}
	in := snap.Inputs
	in.Revision, in.Reclose, in.DrawdownEnabled, in.IngestComplete = snap.Revision+1, true, s.cfg.DrawdownEnabled, true
	in.RunID, in.ClosedAt = runID, s.cfg.Now()
	if err := s.saveRevision(ctx, in, snap.NextSeq, domain.SettlementLateReclose); err != nil {
		return 0, false, err
	}
	return in.Revision, true, nil
}

type auditTarget struct{ typ, id string }

// auditRun writes the AL-5 commercial.cross_tenant_job.ran entry of a job
// run under platform_tenant (§8.6 step 7, §10.6), in its own transaction
// after the run's work (one entry per run, not per tenant). counts must
// hold run_id. A failure is returned, so the job reports it and exits
// non-zero; the run's own changes are already committed.
func (s *CloseService) auditRun(ctx context.Context, job string, t auditTarget, counts map[string]any) error {
	if s.d.Audit == nil {
		return nil
	}
	counts["job"] = job
	runID, _ := counts["run_id"].(string)
	err := s.d.Tx.RunInTx(context.WithoutCancel(ctx), func(ctx context.Context) error {
		return s.d.Audit.Enqueue(ctx, domain.AuditEntry{
			TenantID: domain.PlatformTenantID, EntryType: domain.AuditCrossTenantJobRan, Action: job + ".completed",
			SourceEventType: domain.AuditSourceJobRan, TargetType: t.typ, TargetID: t.id, OccurredAt: s.cfg.Now(), Metadata: counts,
			KeyParts: []string{job, runID},
		})
	})
	if err != nil {
		return fmt.Errorf("audit %s: %w", job, err)
	}
	return nil
}
