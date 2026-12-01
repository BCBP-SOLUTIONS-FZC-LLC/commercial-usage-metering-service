package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// SettleConfig configures UM-I2 (LLD §8.7, §12).
type SettleConfig struct {
	DrawdownEnabled bool          // FEATURE_ADDON_DRAWDOWN
	MaxIngestLag    time.Duration // SETTLEMENT_MAX_INGEST_LAG
	ProgressStale   time.Duration // a consumer not heard from for this long is not counted
	EntRefreshAge   time.Duration // ENT-I1 refresh when the read is older (60 s)
	Now             func() time.Time
}

// SettleDeps are UM-I2's collaborators, on the app pool with the tenant
// bound (RLS admits only that tenant's rows).
type SettleDeps struct {
	Tx           port.TxRunner
	Store        port.CloseStore
	Settlements  port.SettlementStore
	Sync         port.SyncStore
	Progress     port.IngestProgress
	Entitlements port.EntitlementsClient
	Observer     CloseObserver
}

// SettleResult is UM-I2's 200 body (§5.4).
type SettleResult struct {
	TenantID          string    `json:"tenant_id"`
	PeriodStart       time.Time `json:"period_start"`
	TokensSettled     int64     `json:"tokens_settled"`
	SettledThisPeriod int64     `json:"settled_this_period"`
	DrawdownID        *string   `json:"drawdown_id"`
	RequestID         *string   `json:"request_id"`
}

// SettlementService is UM-I2: settle the add-on consumption so far this
// period before Entitlements expires a pack (§8.7).
type SettlementService struct {
	d   SettleDeps
	cfg SettleConfig
}

// NewSettlementService wires the service.
func NewSettlementService(d SettleDeps, cfg SettleConfig) *SettlementService {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.MaxIngestLag <= 0 {
		cfg.MaxIngestLag = 120 * time.Second
	}
	if cfg.ProgressStale <= 0 {
		cfg.ProgressStale = 2 * time.Minute
	}
	if cfg.EntRefreshAge <= 0 {
		cfg.EntRefreshAge = 60 * time.Second
	}
	return &SettlementService{d: d, cfg: cfg}
}

// Settle runs §8.7 steps 2–3 for the tenant ctx is bound to. Errors:
// domain.ErrSettlementDisabled, ErrTenantNotMetered, ErrIngestBehind and
// ErrEntitlementsUnavailable (Entitlements keeps the pack and retries).
//
// A settlement left pending by an earlier attempt is reported first, with
// its own request_id; N is then computed under the tenant lock against
// everything reported, so a new attempt never reports a token twice
// (USG-INV-8).
func (s *SettlementService) Settle(ctx context.Context, tenantID string) (SettleResult, error) {
	if !s.cfg.DrawdownEnabled {
		return SettleResult{}, domain.ErrSettlementDisabled
	}
	now := s.cfg.Now()
	var t port.TenantSync
	var lag time.Duration
	var fresh, unclosed bool
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		if t, err = s.d.Sync.LockTenantForSync(ctx, tenantID); err != nil {
			return err
		}
		if unclosed, err = s.d.Store.HasUnclosedEnded(ctx, tenantID, now); err != nil {
			return err
		}
		lag, fresh, err = s.d.Progress.IngestLag(ctx, now.Add(-s.cfg.ProgressStale))
		return err
	}); err != nil {
		return SettleResult{}, err
	}
	// Lag first: a tenant whose first usage is still queued must not answer
	// TENANT_NOT_METERED, which Entitlements reads as settled. An ended period
	// not yet closed (month boundary, conversion) has its add-on usage
	// unreported until its close: settling only the open period would let
	// Entitlements expire the pack first (B-42).
	if !fresh || lag > s.cfg.MaxIngestLag || unclosed {
		return SettleResult{}, domain.ErrIngestBehind
	}
	if !t.Exists {
		return SettleResult{}, domain.ErrTenantNotMetered
	}
	if _, err := settlePending(ctx, s.d.Tx, s.d.Settlements, s.d.Entitlements, s.d.Observer, tenantID); err != nil {
		return SettleResult{}, fmt.Errorf("%w: earlier settlement still pending: %v", domain.ErrEntitlementsUnavailable, err)
	}

	var key port.PeriodKey
	var readAt *time.Time
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		p, err := s.d.Sync.OpenPeriod(ctx, tenantID, now)
		if err != nil {
			return err
		}
		key = port.PeriodKey{TenantID: tenantID, PeriodStart: p.Period.Start}
		snap, err := s.d.Store.Snapshot(ctx, key)
		readAt = snap.ReadAt
		return err
	}); err != nil {
		return SettleResult{}, err
	}
	if readAt == nil || now.Sub(*readAt) > s.cfg.EntRefreshAge {
		e, err := s.d.Entitlements.EffectiveLimits(ctx, tenantID)
		switch {
		case errors.Is(err, domain.ErrTenantUnknown):
			return SettleResult{}, domain.ErrTenantNotMetered
		case err != nil:
			return SettleResult{}, fmt.Errorf("%w: ENT-I1: %v", domain.ErrEntitlementsUnavailable, err)
		}
		if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error { return s.d.Sync.SaveEffectiveLimits(ctx, e) }); err != nil {
			return SettleResult{}, err
		}
	}

	res := SettleResult{TenantID: tenantID, PeriodStart: key.PeriodStart.UTC()}
	var pending *port.Settlement
	if err := s.d.Tx.RunInTx(ctx, func(ctx context.Context) error {
		pending = nil
		if err := s.d.Store.LockTenant(ctx, tenantID); err != nil {
			return err
		}
		snap, err := s.d.Store.Snapshot(ctx, key)
		if err != nil {
			return err
		}
		in := snap.Inputs
		res.SettledThisPeriod = in.S
		if !in.LimitKnown {
			return nil // no ENT-I1 read yet: nothing to settle against
		}
		acc, err := (domain.AddonInputs{V: in.Limits.TokenQuota, Bal: in.Limits.AddonBalance, S: in.S, Sc: in.Sc,
			U: max(0, in.UsedTenant+in.LateTokens+in.Corrections)}).Account()
		if err != nil || acc.Unsettled == 0 {
			return err
		}
		st := port.Settlement{TenantID: tenantID, PeriodStart: key.PeriodStart, Seq: snap.NextSeq, Kind: domain.SettlementPackExpiry,
			Tokens: acc.Unsettled, RequestID: domain.SettlementRequestID(tenantID, key.PeriodStart, domain.SettlementPackExpiry, snap.NextSeq)}
		if err := s.d.Store.InsertSettlement(ctx, st); err != nil {
			return err
		}
		pending = &st
		return nil
	}); err != nil {
		return SettleResult{}, err
	}
	if pending == nil {
		return res, nil // tokens_settled 0: no ENT-I3 call
	}
	rid := pending.RequestID
	res.RequestID = &rid
	dr, err := s.d.Entitlements.RecordDrawdown(ctx, domain.Drawdown{TenantID: tenantID, PeriodStart: key.PeriodStart, Tokens: pending.Tokens, RequestID: rid})
	if err != nil {
		final := errors.Is(err, domain.ErrEntitlementsRejected)
		_ = s.d.Tx.RunInTx(context.WithoutCancel(ctx), func(ctx context.Context) error {
			return s.d.Settlements.FailSettlement(ctx, *pending, err.Error(), final)
		})
		outcome := "retry"
		if final {
			outcome = "failed"
		}
		s.d.Observer.Settlement(pending.Kind, outcome, 0)
		return SettleResult{}, fmt.Errorf("%w: ENT-I3: %v", domain.ErrEntitlementsUnavailable, err)
	}
	if err := s.d.Tx.RunInTx(context.WithoutCancel(ctx), func(ctx context.Context) error {
		return s.d.Settlements.RecordSettlement(ctx, *pending, dr)
	}); err != nil {
		return SettleResult{}, err
	}
	s.d.Observer.Settlement(pending.Kind, "recorded", pending.Tokens)
	res.TokensSettled = pending.Tokens
	res.SettledThisPeriod += pending.Tokens
	id := dr.DrawdownID
	res.DrawdownID = &id
	return res, nil
}
