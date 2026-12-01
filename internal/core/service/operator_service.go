package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// QueryService serves UM-T1, UM-I1, UM-O1 and UM-O7 (LLD §5.3, §5.4). The
// tenant views run on the app pool with the tenant bound; UM-O7 runs on the
// sysPool (cross-tenant), through a service built with that pool.
type QueryService struct {
	tx         port.TxRunner
	store      port.QueryStore
	warnPct    int
	now        func() time.Time
	staleAfter time.Duration
	progress   port.IngestProgress
}

// NewQueryService wires it. progress may be nil (no freshness lag).
func NewQueryService(tx port.TxRunner, store port.QueryStore, progress port.IngestProgress, warnPct int, now func() time.Time) *QueryService {
	if now == nil {
		now = time.Now
	}
	return &QueryService{tx: tx, store: store, progress: progress, warnPct: warnPct, now: now, staleAfter: 2 * time.Minute}
}

// View is UM-T1 / UM-I1: the open period's usage. domain.ErrTenantNotMetered
// when the tenant has no open period yet, or no ENT-I1 read (the UI shows
// zero usage and Entitlements' limits).
func (s *QueryService) View(ctx context.Context, tenantID string) (domain.UsageView, error) {
	now := s.now()
	var in domain.UsageViewInputs
	var found bool
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		if in, found, err = s.store.ViewInputs(ctx, tenantID, now); err != nil || !found {
			return err
		}
		if s.progress != nil {
			lag, ok, err := s.progress.IngestLag(ctx, now.Add(-s.staleAfter))
			if err != nil {
				return err
			}
			if ok {
				in.IngestLag = &lag
			}
		}
		return nil
	})
	if err != nil {
		return domain.UsageView{}, err
	}
	if !found || !in.LimitKnown {
		// No ENT-I1 read yet: never show the tenant "unlimited" (USG-INV-6);
		// the UI reads limits from ENT-T1 (§5.4, B-53).
		return domain.UsageView{}, domain.ErrTenantNotMetered
	}
	in.Now, in.WarningPct = now, s.warnPct
	return domain.BuildUsageView(in), nil
}

// ParseMonth reads a YYYY-MM month that is not in the future.
func ParseMonth(raw string, now time.Time) (time.Time, error) {
	if raw == "" {
		return domain.MonthStart(now), nil
	}
	m, err := time.Parse("2006-01", raw)
	if err != nil || m.After(domain.MonthStart(now)) {
		return time.Time{}, domain.ErrInvalidMonth
	}
	return m.UTC(), nil
}

// MonthView is UM-O1. domain.ErrPeriodNotFound when the tenant has no
// period in the month.
func (s *QueryService) MonthView(ctx context.Context, tenantID string, month time.Time) (port.MonthView, error) {
	var v port.MonthView
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		v, err = s.store.MonthView(ctx, tenantID, month)
		return err
	})
	if err == nil && len(v.Periods) == 0 {
		return v, domain.ErrPeriodNotFound
	}
	return v, err
}

// SyncDrift is UM-O7.
func (s *QueryService) SyncDrift(ctx context.Context, limit int) ([]port.DriftRow, error) {
	var rows []port.DriftRow
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		rows, err = s.store.SyncDrift(ctx, limit)
		return err
	})
	return rows, err
}

// CorrectionInput is UM-O4's body (§5.4).
type CorrectionInput struct {
	// ID is the correction_id; empty: a new random one. The handler passes
	// domain.CorrectionID(tenant, Idempotency-Key).
	ID           string
	Month        time.Time
	PeriodStart  *time.Time // optional: picks the conversion_split part of a month (B-46)
	Resource     domain.Resource
	Delta        int64
	Reason       string
	ShortfallRef *string
	FindingID    *string
	OperatorID   string
}

// CorrectionResult is UM-O4's 201 body.
type CorrectionResult struct {
	CorrectionID    string `json:"correction_id"`
	AppliedRevision *int   `json:"applied_revision"`
}

// OperatorService runs UM-O4 and UM-O5 on the app pool with the tenant
// bound (LLD §5.4, §8.12, §10.4, §10.6).
type OperatorService struct {
	tx        port.TxRunner
	queries   port.QueryStore
	closeSt   port.CloseStore
	lifecycle port.LifecycleStore
	sync      port.SyncStore
	closer    *CloseService
	audit     port.AuditEnqueuer
	ids       port.IDGenerator
	now       func() time.Time
}

// OperatorDeps wires the operator service.
type OperatorDeps struct {
	Tx        port.TxRunner
	Queries   port.QueryStore
	Close     port.CloseStore
	Lifecycle port.LifecycleStore
	Sync      port.SyncStore
	Closer    *CloseService // re-close and settlement of a corrected closed period
	Audit     port.AuditEnqueuer
	IDs       port.IDGenerator
	Now       func() time.Time
}

// NewOperatorService wires it.
func NewOperatorService(d OperatorDeps) *OperatorService {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &OperatorService{tx: d.Tx, queries: d.Queries, closeSt: d.Close, lifecycle: d.Lifecycle, sync: d.Sync,
		closer: d.Closer, audit: d.Audit, ids: d.IDs, now: d.Now}
}

// Correct is UM-O4 (§8.12). In one transaction under the tenant lock: the
// correction row; for a closed period the re-close (revision + 1,
// UsagePeriodClosed, a late_reclose settlement if addon_consumed rises);
// and the AL-5 commercial.usage.corrected entry. A period not closed keeps
// the correction for its close; the live counter mirrors the enforcement
// counter, which a correction does not change (B-46). Errors:
// ErrReasonRequired, ErrInvalidCorrection, ErrPeriodNotFound,
// ErrCorrectionBelowZero.
func (s *OperatorService) Correct(ctx context.Context, tenantID string, in CorrectionInput) (CorrectionResult, error) {
	if strings.TrimSpace(in.Reason) == "" {
		return CorrectionResult{}, domain.ErrReasonRequired
	}
	if in.Delta == 0 || (in.Resource != domain.ResourceLLMTokens && in.Resource != domain.ResourceAPIRequests) {
		return CorrectionResult{}, domain.ErrInvalidCorrection
	}
	var res CorrectionResult
	var reclosed bool
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		res, reclosed = CorrectionResult{}, false
		if err := s.closeSt.LockTenant(ctx, tenantID); err != nil {
			return err
		}
		periods, err := s.queries.PeriodsOfMonth(ctx, tenantID, in.Month)
		if err != nil {
			return err
		}
		key, ok := pickPeriod(periods, in.Month, in.PeriodStart)
		if !ok {
			return domain.ErrPeriodNotFound
		}
		key.TenantID = tenantID
		if in.ID != "" {
			// The same request again (its replay record may be missing):
			// the first answer, before any check that the first one's own
			// effect could now fail. A different request under the same id
			// (a reused Idempotency-Key after 24 h) is refused.
			prev, err := s.queries.Correction(ctx, tenantID, in.ID)
			if err != nil {
				return err
			}
			if prev != nil {
				if !prev.PeriodStart.Equal(key.PeriodStart) || prev.Resource != in.Resource || prev.Delta != in.Delta {
					return ErrIdempotencyKeyReused
				}
				res.CorrectionID, res.AppliedRevision = prev.ID, prev.AppliedRevision
				return nil
			}
		}
		snap, err := s.closeSt.Snapshot(ctx, key)
		if err != nil {
			return err
		}
		total := snap.Inputs.UsedTenant + snap.Inputs.LateTokens + snap.Inputs.Corrections
		if in.Resource == domain.ResourceAPIRequests {
			total = snap.Inputs.APIRequests + snap.Inputs.APICorrections
		}
		if total+in.Delta < 0 {
			return domain.ErrCorrectionBelowZero
		}
		id := in.ID
		if id == "" {
			id = s.ids.NewEventID()
		}
		c := domain.Correction{ID: id, TenantID: tenantID, PeriodStart: key.PeriodStart, Month: in.Month,
			Resource: in.Resource, Delta: in.Delta, Reason: strings.TrimSpace(in.Reason), ShortfallRef: in.ShortfallRef,
			FindingID: in.FindingID, OperatorID: in.OperatorID}
		inserted, applied, err := s.queries.InsertCorrection(ctx, c)
		if err != nil {
			return err
		}
		res.CorrectionID = c.ID
		if !inserted {
			// The same request again: answer as the first did, no new effect.
			res.AppliedRevision = applied
			return nil
		}
		if snap.Status == domain.PeriodClosed {
			rev, done, err := s.closer.RecloseInTx(ctx, key, c.ID)
			if err != nil {
				return fmt.Errorf("re-close: %w", err)
			}
			if done {
				res.AppliedRevision, reclosed = &rev, true
			}
		}
		meta := map[string]any{"month": in.Month.Format("2006-01"), "resource": string(in.Resource), "delta": in.Delta,
			"reason": c.Reason, "correction_id": c.ID}
		if in.ShortfallRef != nil {
			meta["shortfall_ref"] = *in.ShortfallRef
		}
		if in.FindingID != nil {
			meta["reconciliation_finding_id"] = *in.FindingID
		}
		return s.audit.Enqueue(ctx, domain.AuditEntry{
			TenantID: tenantID, EntryType: domain.AuditUsageCorrected, Action: "usage.corrected", SourceEventType: domain.AuditSourceUsageCorrected, ActorUser: in.OperatorID,
			TargetType: "usage_correction", TargetID: c.ID, OccurredAt: s.now(), Metadata: meta, KeyParts: []string{"correction", c.ID},
		})
	})
	if err != nil {
		return CorrectionResult{}, err
	}
	if reclosed {
		// The late_reclose settlement, if any, is reported now; a failure
		// leaves it pending for the hourly catch-up (USG-INV-8).
		_, _ = s.closer.SettlePending(context.WithoutCancel(ctx), tenantID)
	}
	return res, nil
}

// pickPeriod is the calendar-month period of the month, or the one starting
// at periodStart when given (the conversion_split part).
func pickPeriod(periods []port.Period, month time.Time, start *time.Time) (port.PeriodKey, bool) {
	for _, p := range periods {
		if p.Period.Start.IsZero() {
			continue
		}
		if (start != nil && p.Period.Start.Equal(*start)) || (start == nil && p.Period.Start.Equal(month)) {
			return port.PeriodKey{PeriodStart: p.Period.Start}, true
		}
	}
	return port.PeriodKey{}, false
}

// LimitSync is UM-O5: request an ENT-I1 re-read, a rebuild and a re-render
// of every target, and a ceiling read-back, for one tenant. The worker does
// it; this answers 202 with the version known now (B-47). It never writes
// the token ceiling (USG-INV-12).
func (s *OperatorService) LimitSync(ctx context.Context, tenantID, reason string) (int64, error) {
	if strings.TrimSpace(reason) == "" {
		return 0, domain.ErrReasonRequired
	}
	var version int64
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		t, err := s.sync.LockTenantForSync(ctx, tenantID)
		if err != nil {
			return err
		}
		if !t.Exists {
			return domain.ErrTenantNotMetered
		}
		version = t.EntitlementVersion
		_, err = s.lifecycle.RequestSync(ctx, tenantID, 0, s.now())
		return err
	})
	return version, err
}
