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

// SyncObserver records the worker's metrics (LLD §11.2). Methods may be
// no-ops.
type SyncObserver interface {
	CeilingRead(outcome string) // ok | error
	RenderApply(target domain.RenderTarget, outcome string)
	RenderLatency(target domain.RenderTarget, d time.Duration)
	QuotaEvent(eventType string, resource domain.Resource)
	APISample(ok bool)
	Gauges(g port.SyncGauges)
}

// SyncConfig configures the worker (LLD §12).
type SyncConfig struct {
	RenderEnabled  bool          // FEATURE_LIMIT_RENDER
	QuotaEvents    bool          // FEATURE_QUOTA_EVENTS
	WarningPct     int           // QUOTA_WARNING_PCT
	Debounce       time.Duration // RENDER_DEBOUNCE
	BatchMax       int           // RENDER_BATCH_MAX
	AckTimeout     time.Duration // RENDER_ACK_TIMEOUT
	AckPoll        time.Duration // status poll interval (1 s, §8.4 step 5)
	ResyncInterval time.Duration // RESYNC_INTERVAL
	ENTReadRPS     int           // RESYNC_RPS: every ENT-I1 read of the worker
	SyncPassBudget time.Duration // bounds one pass of sync requests (default 10 s)
	OverdueAfter   time.Duration // PERIOD_OVERDUE_AFTER, for periods_overdue (default 65 min)
	Now            func() time.Time
	Sleep          func(ctx context.Context, d time.Duration) error
}

func (c *SyncConfig) defaults() {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Sleep == nil {
		c.Sleep = sleepCtx
	}
	if c.Debounce <= 0 {
		c.Debounce = 2 * time.Second
	}
	if c.BatchMax <= 0 {
		c.BatchMax = 500
	}
	if c.AckTimeout <= 0 {
		c.AckTimeout = 30 * time.Second
	}
	if c.AckPoll <= 0 {
		c.AckPoll = time.Second
	}
	if c.ResyncInterval <= 0 {
		c.ResyncInterval = 15 * time.Minute
	}
	if c.ENTReadRPS <= 0 {
		c.ENTReadRPS = 20
	}
	if c.OverdueAfter <= 0 {
		c.OverdueAfter = 65 * time.Minute
	}
	if c.SyncPassBudget <= 0 {
		c.SyncPassBudget = 10 * time.Second
	}
	c.WarningPct = warnPctOrDefault(c.WarningPct)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// SyncDeps are the worker's collaborators. Renderer, Ceilings and APICount
// may be nil: nothing is rendered, checked or sampled.
type SyncDeps struct {
	Tx           port.TxRunner
	Store        port.SyncStore
	Entitlements port.EntitlementsClient
	Renderer     port.LimitRenderer
	Ceilings     port.TokenCeilingReader
	APICount     port.APICountSource
	Publisher    port.EventPublisher
	IDs          port.IDGenerator
	Observer     SyncObserver
	Audit        port.AuditEnqueuer // optional: the full resync's AL-5 entry (§10.6)
}

// SyncService is the worker's limit path (LLD §8.2, §8.4, §8.4.1, §8.9). It
// runs in the single active worker (leader), so the rendered configuration
// has one author.
type SyncService struct {
	d     SyncDeps
	cfg   SyncConfig
	quota quotaEvaluator

	mu            sync.Mutex
	tenantRetry   map[string]retryState
	targetRetry   map[domain.RenderTarget]retryState
	lastENTRead   time.Time
	removeBackoff time.Time
}

type retryState struct {
	failures int
	next     time.Time
}

// NewSyncService wires the service.
func NewSyncService(d SyncDeps, cfg SyncConfig) *SyncService {
	cfg.defaults()
	return &SyncService{
		d: d, cfg: cfg,
		quota:       quotaEvaluator{store: d.Store, pub: d.Publisher, ids: d.IDs, warnPct: cfg.WarningPct, events: cfg.QuotaEvents},
		tenantRetry: map[string]retryState{},
		targetRetry: map[domain.RenderTarget]retryState{},
	}
}

// backoff doubles from base to max with each consecutive failure.
func backoff(failures int, base, maxWait time.Duration) time.Duration {
	d := base
	for i := 1; i < failures && d < maxWait; i++ {
		d *= 2
	}
	if d > maxWait {
		d = maxWait
	}
	return d
}

// waitENTRead spaces ENT-I1 reads at RESYNC_RPS (§8.4 step 1).
func (s *SyncService) waitENTRead(ctx context.Context) error {
	gap := time.Second / time.Duration(s.cfg.ENTReadRPS)
	s.mu.Lock()
	wait := s.lastENTRead.Add(gap).Sub(s.cfg.Now())
	s.mu.Unlock()
	if wait > 0 {
		if err := s.cfg.Sleep(ctx, wait); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.lastENTRead = s.cfg.Now()
	s.mu.Unlock()
	return nil
}

// ── Sync: ENT-I1 read and desired state (§8.4 steps 1–3) ──────────────────

// ProcessSyncRequests syncs the tenants whose request has waited at least
// RENDER_DEBOUNCE, skipping those in backoff. It returns how many it synced.
func (s *SyncService) ProcessSyncRequests(ctx context.Context) (int, error) {
	var ids []string
	err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		ids, err = s.d.Store.SyncRequests(ctx, s.cfg.Now().Add(-s.cfg.Debounce), 100)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("sync requests: %w", err)
	}
	var errs []error
	n := 0
	// A pass is bounded, so the single leader loop also renders, checks and
	// samples during an Entitlements outage.
	deadline := s.cfg.Now().Add(s.cfg.SyncPassBudget)
	for _, id := range ids {
		if ctx.Err() != nil || !s.cfg.Now().Before(deadline) {
			break
		}
		if err := s.SyncTenant(ctx, id); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// SyncTenant re-reads ENT-I1 for one tenant and rebuilds its desired state
// (§8.4 steps 2–3), re-evaluates its open counters against the new limits
// (§8.3), then checks its token ceiling (§8.4.1 step 1).
//
//   - 404 NOT_FOUND: unknown to Entitlements; nothing rendered, an existing
//     render left as is until the purge. The request is cleared.
//   - Unavailable, rejected or invalid: the request stays, retried with
//     backoff 1 s → 30 s; the last acknowledged configuration stays
//     (USG-INV-6). A rejection is this service's defect and alerts through
//     the client's client_error count.
func (s *SyncService) SyncTenant(ctx context.Context, tenantID string) error {
	started := s.cfg.Now()
	if err := s.waitENTRead(ctx); err != nil {
		return err
	}
	e, err := s.d.Entitlements.EffectiveLimits(ctx, tenantID)
	switch {
	case errors.Is(err, domain.ErrTenantUnknown):
		s.clearRetry(tenantID)
		return s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			return s.d.Store.ClearSyncRequest(ctx, tenantID, started)
		})
	case err != nil:
		until := s.failTenant(tenantID)
		// The request moves to the end of its backoff, so failing tenants
		// never hold the oldest slots.
		if derr := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			return s.d.Store.DeferSyncRequest(ctx, tenantID, until)
		}); derr != nil {
			err = errors.Join(err, derr)
		}
		return fmt.Errorf("ENT-I1 %s: %w", tenantID, err)
	}
	s.clearRetry(tenantID)

	now := s.cfg.Now()
	var evs []evaluated
	err = s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		evs = nil
		t, err := s.d.Store.LockTenantForSync(ctx, tenantID)
		if err != nil {
			return fmt.Errorf("lock tenant: %w", err)
		}
		if !t.Exists {
			return nil // purged meanwhile
		}
		if e.Version < t.EntitlementVersion {
			// TM-1, USG-INV-7: a read older than the one applied is discarded.
			return s.d.Store.ClearSyncRequest(ctx, tenantID, started)
		}
		if err := s.d.Store.SaveEffectiveLimits(ctx, e); err != nil {
			return fmt.Errorf("save effective limits: %w", err)
		}
		if t.State == domain.MeteringOffboarded || e.State == domain.EntitlementOffboarded {
			// Rendering stopped (§8.9); the removal pass takes the entries out.
			return s.d.Store.ClearSyncRequest(ctx, tenantID, started)
		}
		p, err := s.d.Store.OpenPeriod(ctx, tenantID, now)
		if err != nil {
			return fmt.Errorf("open period: %w", err)
		}
		covered, err := s.d.Store.CoveredAddonTokens(ctx, tenantID, p.Period.Start)
		if err != nil {
			return fmt.Errorf("covered add-on tokens: %w", err)
		}
		frozen := t.State == domain.MeteringSuspended || !e.State.Renders()
		for _, d := range domain.DesiredState(e, covered) {
			if d.Target == domain.TargetGatewayModelTier && d.Tier == "" {
				continue // no model_tier in ENT-I1: never render a default (USG-INV-6)
			}
			if err := s.d.Store.SaveDesired(ctx, tenantID, e.Version, d, frozen, now); err != nil {
				return fmt.Errorf("save desired %s: %w", d.Target, err)
			}
		}
		if evs, err = s.reevaluate(ctx, e, p); err != nil {
			return err
		}
		return s.d.Store.ClearSyncRequest(ctx, tenantID, started)
	})
	if err != nil {
		return fmt.Errorf("sync %s: %w", tenantID, err)
	}
	s.observeEvents(evs)
	// §8.4.1 step 1: a ceiling check after every desired-state rebuild.
	return s.CheckCeilings(ctx, []string{tenantID}, false)
}

// reevaluate applies §8.3 to the open period's counters after a limit change:
// tokens against L = V + Sc, API requests against the budget.
func (s *SyncService) reevaluate(ctx context.Context, e domain.EffectiveLimits, p port.Period) ([]evaluated, error) {
	counters, err := s.d.Store.Counters(ctx, e.TenantID, p.Period.Start)
	if err != nil {
		return nil, fmt.Errorf("counters: %w", err)
	}
	plan := domain.PlanInfo{PlanCode: e.PlanCode, IsTrial: e.TrialProfile != nil}
	var out []evaluated
	for _, c := range counters {
		limit := e.APIBudget
		if c.Key.Resource == domain.ResourceLLMTokens {
			if limit, err = tokenLimit(ctx, s.d.Store, e.TokenQuota, c.Key); err != nil {
				return nil, err
			}
		}
		evs, err := s.quota.evaluate(ctx, c.Key, c.State, c.UsedTenant, limit, p.Period, plan)
		if err != nil {
			return nil, err
		}
		out = append(out, evs...)
	}
	return out, nil
}

func (s *SyncService) observeEvents(evs []evaluated) {
	for _, e := range evs {
		s.d.Observer.QuotaEvent(e.Type, e.Resource)
	}
}

func (s *SyncService) failTenant(id string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.tenantRetry[id]
	r.failures++
	r.next = s.cfg.Now().Add(backoff(r.failures, time.Second, 30*time.Second))
	s.tenantRetry[id] = r
	return r.next
}

func (s *SyncService) clearRetry(id string) {
	s.mu.Lock()
	delete(s.tenantRetry, id)
	s.mu.Unlock()
}

// Resync asks for a sync of every tenant whose desired state is older than
// RESYNC_INTERVAL (§8.4 step 1): the backstop for a lost event and drift.
func (s *SyncService) Resync(ctx context.Context) (int, error) {
	n := 0
	now := s.cfg.Now()
	err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		if n, err = s.d.Store.RequestResync(ctx, now.Add(-s.cfg.ResyncInterval), now); err != nil || n == 0 || s.d.Audit == nil {
			return err
		}
		// One commercial.cross_tenant_job.ran per run that requested a
		// re-read (§10.6), in the same transaction; a run with nothing due
		// writes none (B-49).
		runID := s.d.IDs.NewEventID()
		return s.d.Audit.Enqueue(ctx, domain.AuditEntry{
			TenantID: domain.PlatformTenantID, EntryType: domain.AuditCrossTenantJobRan, Action: "resync.completed",
			SourceEventType: domain.AuditSourceJobRan, TargetType: "job_run", TargetID: runID, OccurredAt: now,
			Metadata: map[string]any{"job": "resync", "run_id": runID, "tenants_requested": n}, KeyParts: []string{"resync", runID},
		})
	})
	return n, err
}

// ── Render and acknowledge (§8.4 steps 4–5) ───────────────────────────────

// LeaderStarted marks applies a previous leader left unacknowledged as
// superseded; their rows are still unacknowledged, so they are sent again
// (the configuration API upserts).
func (s *SyncService) LeaderStarted(ctx context.Context) error {
	return s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		_, err := s.d.Store.SupersedeOpenApplies(ctx)
		return err
	})
}

// Render applies one batch of a rendered target and waits for its
// acknowledgement. Only with FEATURE_LIMIT_RENDER; never for gateway_tokens
// (USG-INV-12).
func (s *SyncService) Render(ctx context.Context, target domain.RenderTarget) error {
	if !s.cfg.RenderEnabled || s.d.Renderer == nil || !target.Rendered() {
		return nil
	}
	s.mu.Lock()
	r := s.targetRetry[target]
	s.mu.Unlock()
	if r.next.After(s.cfg.Now()) {
		return nil
	}
	var rows []port.SyncRow
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		rows, err = s.d.Store.PendingRenders(ctx, target, s.cfg.BatchMax)
		return err
	}); err != nil {
		return fmt.Errorf("pending renders %s: %w", target, err)
	}
	if len(rows) == 0 {
		return nil
	}
	if !s.d.Renderer.Configured(target) {
		return nil // no configuration API yet: pending, drift reported (UM-OQ-11)
	}
	applyID := s.d.IDs.NewEventID()
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		return s.d.Store.StartApply(ctx, applyID, target, rows)
	}); err != nil {
		return fmt.Errorf("start apply %s: %w", target, err)
	}
	entries := make([]domain.DesiredValueFor, len(rows))
	for i, row := range rows {
		entries[i] = domain.DesiredValueFor{TenantID: row.TenantID, Value: row.Desired}
	}
	revision, err := s.d.Renderer.Apply(ctx, target, applyID, entries)
	if err == nil {
		err = s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			return s.d.Store.SetApplyRevision(ctx, applyID, revision)
		})
	}
	if err == nil {
		err = s.waitActive(ctx, target, revision)
	}
	if err != nil {
		outcome := "failed"
		if errors.Is(err, errAckTimeout) {
			outcome = "timeout"
		}
		s.d.Observer.RenderApply(target, outcome)
		s.failTarget(target)
		if ferr := s.d.Tx.RunInTx(context.WithoutCancel(ctx), func(ctx context.Context) error {
			return s.d.Store.FailApply(ctx, applyID, rows, err.Error())
		}); ferr != nil {
			return errors.Join(err, ferr)
		}
		return fmt.Errorf("render %s: %w", target, err)
	}
	now := s.cfg.Now()
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		return s.d.Store.AckApply(ctx, applyID, rows, now)
	}); err != nil {
		return fmt.Errorf("ack apply %s: %w", target, err)
	}
	s.mu.Lock()
	delete(s.targetRetry, target)
	s.mu.Unlock()
	s.d.Observer.RenderApply(target, "acknowledged")
	for _, row := range rows {
		s.d.Observer.RenderLatency(target, now.Sub(row.DesiredAt))
	}
	return nil
}

var errAckTimeout = errors.New("revision not active on every replica within RENDER_ACK_TIMEOUT")

// waitActive polls the revision until every replica reports it (A-1).
func (s *SyncService) waitActive(ctx context.Context, target domain.RenderTarget, revision string) error {
	deadline := s.cfg.Now().Add(s.cfg.AckTimeout)
	for {
		active, err := s.d.Renderer.Status(ctx, target, revision)
		if err != nil {
			return err
		}
		if active {
			return nil
		}
		if !s.cfg.Now().Before(deadline) {
			return errAckTimeout
		}
		if err := s.cfg.Sleep(ctx, s.cfg.AckPoll); err != nil {
			return err
		}
	}
}

func (s *SyncService) failTarget(t domain.RenderTarget) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.targetRetry[t]
	r.failures++
	r.next = s.cfg.Now().Add(backoff(r.failures, 2*time.Second, time.Minute))
	s.targetRetry[t] = r
}

// ── Token-ceiling read-back (§8.4.1) ──────────────────────────────────────

// CheckCeilings reads the ENT-D13 ceilings back and compares them with the
// expected V + Sc. It writes only this service's own rows: never the
// ceiling (USG-INV-12). tenants nil checks every unmatched row
// (CEILING_CHECK_INTERVAL); otherwise those tenants' rows.
func (s *SyncService) CheckCeilings(ctx context.Context, tenants []string, unmatchedOnly bool) error {
	if s.d.Ceilings == nil {
		return nil
	}
	var rows []port.SyncRow
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		rows, err = s.d.Store.CeilingRows(ctx, tenants, unmatchedOnly, s.cfg.BatchMax)
		return err
	}); err != nil {
		return fmt.Errorf("ceiling rows: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.TenantID
	}
	observed, err := s.d.Ceilings.Read(ctx, ids)
	if err != nil {
		// Skipped, not failed: acked unchanged, token restores held (§9.5).
		s.d.Observer.CeilingRead("error")
		return nil //nolint:nilerr // §9.5: an unreachable Valkey is reported by the metric, not an error
	}
	s.d.Observer.CeilingRead("ok")
	now := s.cfg.Now()
	return s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		for _, r := range rows {
			o, ok := observed[r.TenantID]
			if !ok {
				continue
			}
			matched := domain.CompareCeiling(r.Desired.Limit, o) == domain.CeilingMatch
			if err := s.d.Store.SaveCeilingCheck(ctx, r, o, matched, now); err != nil {
				return fmt.Errorf("save ceiling check %s: %w", r.TenantID, err)
			}
		}
		return nil
	})
}

// ── Restore (§8.4 step 6, USG-INV-5) ──────────────────────────────────────

// EmitRestores emits TenantQuotaRestored for every restorable counter whose
// enforcement target now admits the tenant: the ingress budget acknowledged
// above used, or the token ceiling read back above used. Held while
// FEATURE_LIMIT_RENDER is off (§12) and for frozen tenants (§8.9).
func (s *SyncService) EmitRestores(ctx context.Context) (int, error) {
	if !s.cfg.RenderEnabled || !s.cfg.QuotaEvents {
		return 0, nil
	}
	now := s.cfg.Now()
	var cands []port.RestoreCandidate
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		cands, err = s.d.Store.RestoreCandidates(ctx, now, 100)
		return err
	}); err != nil {
		return 0, fmt.Errorf("restore candidates: %w", err)
	}
	n := 0
	for _, c := range cands {
		limit, ok := restoreAdmitted(c)
		if !ok {
			continue // held
		}
		emitted := false
		err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			emitted = false
			id := s.d.IDs.NewEventID()
			isNew, err := s.d.Store.CompleteRestore(ctx, c, limit, id)
			if err != nil || !isNew {
				return err
			}
			ev := domain.QuotaRestoredEvent(c.Key.TenantID, c.Key.Resource, limit, c.Current.Period.Start, c.Cause, c.EntVersion, c.Conversion)
			if err := s.d.Publisher.Enqueue(ctx, id, ev); err != nil {
				return fmt.Errorf("enqueue restore: %w", err)
			}
			emitted = true
			return nil
		})
		if err != nil {
			return n, fmt.Errorf("restore %s %s: %w", c.Key.TenantID, c.Key.Resource, err)
		}
		if emitted {
			n++
			s.d.Observer.QuotaEvent(domain.EventTypeQuotaRestored, c.Key.Resource)
		}
	}
	return n, nil
}

// restoreAdmitted is USG-INV-5 for one candidate: no sync pending, the
// target acknowledged the desired value, and that value leaves headroom
// above the open period's used. For tokens the ceiling read back decides,
// and a lower or missing one holds (§8.4.1 step 6). A window reset (month
// rollover or conversion) also needs evidence from after the reset: a
// ceiling read back after it, and for API requests an ingress ack and a
// counter sample after it (B-25, B-28).
func restoreAdmitted(c port.RestoreCandidate) (*int64, bool) {
	if c.TenantFrozen || !c.Target.Acked() || c.Target.Frozen {
		return nil, false
	}
	after := func(t *time.Time) bool {
		return c.ResetAt == nil || (t != nil && t.After(*c.ResetAt))
	}
	fresh := c.Cause != domain.RestoreWindowReset
	limit := c.Target.Desired.ResourceLimit()
	if c.Key.Resource == domain.ResourceLLMTokens {
		o := c.Target.Observed
		if o == nil || !o.Admits(c.CurrentUsed) || domain.CompareCeiling(c.Target.Desired.Limit, *o) == domain.CeilingLower {
			return nil, false
		}
		return limit, fresh || after(c.Target.ObservedAt)
	}
	// A month rollover leaves an unchanged budget unapplied (no new ack); the
	// month-scoped ingress counter restarts by itself, so a fresh sample is
	// the evidence. A conversion also needs the ingress acknowledged after it.
	if !fresh && ((c.Conversion && !after(c.Target.AckedAt)) || !after(c.CurrentSampledAt)) {
		return nil, false
	}
	return limit, limit == nil || *limit > c.CurrentUsed
}

// ── Removal (§8.9, §15.2) ─────────────────────────────────────────────────

// RemoveStopped takes offboarded and purged tenants out of the rendered
// targets (LimitRenderer.Remove) and drops their read-back rows. Removal is
// a write, so it needs FEATURE_LIMIT_RENDER; the read-back rows go either
// way.
func (s *SyncService) RemoveStopped(ctx context.Context) error {
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		_, err := s.d.Store.DropCheckRows(ctx)
		return err
	}); err != nil {
		return fmt.Errorf("drop check rows: %w", err)
	}
	if !s.cfg.RenderEnabled || s.d.Renderer == nil || s.inRemoveBackoff() {
		return nil
	}
	var rows []port.SyncRow
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		rows, err = s.d.Store.RemovalRows(ctx, 100)
		return err
	}); err != nil {
		return fmt.Errorf("removal rows: %w", err)
	}
	// One failing target must not hold back the others: skip the rest of its
	// rows this pass, carry on with the other targets, and report the failures.
	failedTargets := map[domain.RenderTarget]bool{}
	var failures []error
	for _, r := range rows {
		if failedTargets[r.Target] {
			continue
		}
		rev, err := s.d.Renderer.Remove(ctx, r.Target, r.TenantID)
		if errors.Is(err, port.ErrTargetNotConfigured) {
			continue
		}
		if err == nil {
			err = s.waitActive(ctx, r.Target, rev)
		}
		if err != nil {
			s.d.Observer.RenderApply(r.Target, "failed")
			s.setRemoveBackoff(s.cfg.Now().Add(30 * time.Second))
			failedTargets[r.Target] = true
			failures = append(failures, fmt.Errorf("remove %s from %s: %w", r.TenantID, r.Target, err))
			continue
		}
		if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			return s.d.Store.DeleteSyncRow(ctx, r.TenantID, r.Target)
		}); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *SyncService) inRemoveBackoff() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removeBackoff.After(s.cfg.Now())
}

func (s *SyncService) setRemoveBackoff(t time.Time) {
	s.mu.Lock()
	s.removeBackoff = t
	s.mu.Unlock()
}

// ── API sampling (§8.2) ───────────────────────────────────────────────────

// SampleAPI reads the ingress counters of every active tenant with a finite
// API budget, raises the API counters (never lowers them) and evaluates
// them (§8.3). A failed read skips the page (§9.5).
func (s *SyncService) SampleAPI(ctx context.Context) error {
	if s.d.APICount == nil {
		return nil
	}
	now := s.cfg.Now()
	month := domain.MonthStart(now)
	after := ""
	for {
		var page []port.SampleTenant
		if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
			var err error
			page, err = s.d.Store.SampleTenants(ctx, after, s.cfg.BatchMax)
			return err
		}); err != nil {
			return fmt.Errorf("sample tenants: %w", err)
		}
		if len(page) == 0 {
			return nil
		}
		after = page[len(page)-1].TenantID
		ids := make([]string, len(page))
		for i, t := range page {
			ids[i] = t.TenantID
		}
		counts, err := s.d.APICount.Read(ctx, ids, month)
		if err != nil {
			s.d.Observer.APISample(false)
		} else {
			for _, t := range page {
				sample, ok := counts[t.TenantID]
				if !ok {
					continue
				}
				if err := s.applySample(ctx, t, sample, now); err != nil {
					return err
				}
				s.d.Observer.APISample(true)
			}
		}
		if len(page) < s.cfg.BatchMax {
			return nil
		}
	}
}

func (s *SyncService) applySample(ctx context.Context, t port.SampleTenant, sample int64, now time.Time) error {
	var evs []evaluated
	err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		evs = nil
		p, err := s.d.Store.OpenPeriod(ctx, t.TenantID, now)
		if err != nil {
			return fmt.Errorf("open period: %w", err)
		}
		key := port.CounterKey{TenantID: t.TenantID, PeriodStart: p.Period.Start, Resource: domain.ResourceAPIRequests}
		c, _, err := s.d.Store.SetAPISample(ctx, key, sample, now)
		if err != nil {
			return fmt.Errorf("set API sample: %w", err)
		}
		budget := t.Budget
		evs, err = s.quota.evaluate(ctx, key, c.State, c.UsedTenant, &budget, p.Period, t.Plan)
		return err
	})
	if err != nil {
		return fmt.Errorf("API sample %s: %w", t.TenantID, err)
	}
	s.observeEvents(evs)
	return nil
}

// ── Gauges ────────────────────────────────────────────────────────────────

// RefreshGauges reads the gauge values from the database (§11.2).
func (s *SyncService) RefreshGauges(ctx context.Context) error {
	var g port.SyncGauges
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		g, err = s.d.Store.Gauges(ctx, s.cfg.Now(), s.cfg.OverdueAfter)
		return err
	}); err != nil {
		return err
	}
	s.d.Observer.Gauges(g)
	return nil
}
