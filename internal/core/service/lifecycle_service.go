package service

import (
	"context"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// LifecycleConfig configures the consumers' service (LLD §12).
type LifecycleConfig struct {
	ConversionReset bool // FEATURE_CONVERSION_RESET
	Now             func() time.Time
}

// LifecycleService applies the consumed events (LLD §7.3.2, §7.3.3). Each
// method runs in the inbox transaction carried by ctx, so the event's claim
// and its effect commit together (§7.4). Nothing here calls Entitlements or
// an enforcement point: it records what the worker must do.
type LifecycleService struct {
	tx    port.TxRunner
	store port.LifecycleStore
	cfg   LifecycleConfig
}

// NewLifecycleService wires the service.
func NewLifecycleService(tx port.TxRunner, store port.LifecycleStore, cfg LifecycleConfig) *LifecycleService {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &LifecycleService{tx: tx, store: store, cfg: cfg}
}

// EntitlementsChanged is TenantEntitlementsChanged (§7.3.2): a thin
// invalidation. The event's version only skips work already done; the
// worker re-reads ENT-I1 for the data (HLD §9.3). It reports whether a sync
// was requested.
func (s *LifecycleService) EntitlementsChanged(ctx context.Context, tenantID string, version int64) (bool, error) {
	requested := false
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		purged, err := s.store.IsPurged(ctx, tenantID)
		if err != nil || purged {
			return err
		}
		requested, err = s.store.RequestSync(ctx, tenantID, version, s.cfg.Now())
		return err
	})
	return requested, err
}

// Lifecycle applies TenantConverted, TenantSuspended, TenantReactivated
// (operator) or TenantOffboarded (§7.3.3, §8.8, §8.9). It reports whether
// the event changed anything.
func (s *LifecycleService) Lifecycle(ctx context.Context, ev domain.LifecycleEvent) (bool, error) {
	applied := false
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		applied = false
		purged, err := s.store.IsPurged(ctx, ev.TenantID)
		if err != nil || purged {
			return err
		}
		state, last, err := s.store.LockTenant(ctx, ev.TenantID)
		if err != nil {
			return fmt.Errorf("lock tenant: %w", err)
		}
		d := domain.DecideLifecycle(state, last, ev)
		if !d.Apply {
			return nil // older than the last applied event, or offboarded (TM-2)
		}
		at := domain.DBTime(ev.At)
		if err := s.store.SetLifecycle(ctx, ev.TenantID, d.State, at); err != nil {
			return fmt.Errorf("set lifecycle: %w", err)
		}
		if ev.Kind == domain.LifecycleConverted {
			// The conversion moment is the envelope time, the moment
			// Entitlements resets at too (§8.8, ENT-D13e).
			if err := s.store.SplitAtConversion(ctx, ev.TenantID, at, s.cfg.Now(), s.cfg.ConversionReset); err != nil {
				return fmt.Errorf("conversion: %w", err)
			}
		}
		if d.Sync {
			if _, err := s.store.RequestSync(ctx, ev.TenantID, 0, s.cfg.Now()); err != nil {
				return fmt.Errorf("request sync: %w", err)
			}
		}
		applied = true
		return nil
	})
	return applied, err
}

// Purge applies TenantMembershipsPurged (§15.2): one transaction, financial
// records kept, a tombstone written. A repeat is a no-op.
func (s *LifecycleService) Purge(ctx context.Context, tenantID string) error {
	return s.tx.RunInTx(ctx, func(ctx context.Context) error {
		return s.store.Purge(ctx, tenantID)
	})
}
