// Package consumer handles the low-volume event queues the api process
// consumes (LLD §3, §7.3.2, §7.3.3): entitlement-usage-q
// (TenantEntitlementsChanged), tenant-usage-q (TenantConverted,
// TenantSuspended, TenantReactivated, TenantOffboarded) and
// membership-usage-q (TenantMembershipsPurged).
//
// Each message is decoded, checked and applied exactly once through the
// inbox (§7.4). A message that can never be applied (undecodable, no tenant,
// no time) goes to the DLQ at once; any other failure is retried. An event
// type this service does not act on is acknowledged, so it never storms.
package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// Queue names; each is also its inbox's consumer name.
const (
	QueueEntitlementUsage = "entitlement-usage-q"
	QueueTenantUsage      = "tenant-usage-q"
	QueueMembershipUsage  = "membership-usage-q"
)

// Lifecycle is the service the handlers call (service.LifecycleService).
type Lifecycle interface {
	EntitlementsChanged(ctx context.Context, tenantID string, version int64) (bool, error)
	Lifecycle(ctx context.Context, ev domain.LifecycleEvent) (bool, error)
	Purge(ctx context.Context, tenantID string) error
}

// Logger is the structured logger the handlers use.
type Logger interface {
	Info(msg string, fields map[string]interface{})
	Warn(msg string, fields map[string]interface{})
}

// Handler is one queue's handler.
type Handler struct {
	queue string
	inbox port.Inbox
	svc   Lifecycle
	dlq   events.DLQPublisher
	log   Logger
}

// New returns the handler of queue. dlq may be nil (dev without a DLQ):
// a rejected message is then left to the queue's own redrive.
func New(queue string, inbox port.Inbox, svc Lifecycle, dlq events.DLQPublisher, log Logger) *Handler {
	return &Handler{queue: queue, inbox: inbox, svc: svc, dlq: dlq, log: log}
}

// errReject marks a message that can never be applied.
type errReject struct{ reason, detail string }

func (e errReject) Error() string { return e.reason + ": " + e.detail }

func reject(reason, format string, a ...any) error {
	return errReject{reason: reason, detail: fmt.Sprintf(format, a...)}
}

// Handle is the events.Handler of the queue.
func (h *Handler) Handle(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	err := h.handle(ctx, env)
	var rej errReject
	if errors.As(err, &rej) {
		return h.toDLQ(ctx, env, rej)
	}
	return err
}

func (h *Handler) handle(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	switch {
	case domain.IsEntitlementsChanged(env.Type):
		return h.entitlementsChanged(ctx, env)
	case env.Type == domain.EventTypeMembershipsPurged:
		tenant, _, err := h.tenantOf(env)
		if err != nil {
			return err
		}
		return h.once(ctx, env, func(ctx context.Context) error { return h.svc.Purge(ctx, tenant) })
	default:
		if _, known := domain.LifecycleKindOf(env.Type, ""); known || env.Type == domain.EventTypeTenantReactivated {
			return h.lifecycle(ctx, env)
		}
		h.log.Info("consumer: event type not acted on; acknowledged",
			map[string]interface{}{"queue": h.queue, "event_type": env.Type, "event_id": env.ID})
		return h.once(ctx, env, func(context.Context) error { return nil })
	}
}

// entitlementsChanged is §7.3.2: a sync request unless this version is done.
func (h *Handler) entitlementsChanged(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	tenant, raw, err := h.tenantOf(env)
	if err != nil {
		return err
	}
	var p struct {
		Version *int64 `json:"version"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Version == nil || *p.Version < 1 {
		return reject("invalid", "version must be an integer ≥ 1")
	}
	return h.once(ctx, env, func(ctx context.Context) error {
		_, err := h.svc.EntitlementsChanged(ctx, tenant, *p.Version)
		return err
	})
}

// lifecycle is §7.3.3. The envelope time is the moment applied, and the
// conversion moment (§8.8); reason and export_s3_key are never read.
func (h *Handler) lifecycle(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	tenant, raw, err := h.tenantOf(env)
	if err != nil {
		return err
	}
	var p struct {
		Source string `json:"source"`
	}
	_ = json.Unmarshal(raw, &p) // tenantOf already decoded the object
	kind, act := domain.LifecycleKindOf(env.Type, p.Source)
	if !act {
		// Billing's TenantReactivated arrives through Entitlements (§7.3.3).
		return h.once(ctx, env, func(context.Context) error { return nil })
	}
	if env.Timestamp.IsZero() {
		return reject("invalid", "%s without an envelope time", env.Type)
	}
	ev := domain.LifecycleEvent{Kind: kind, TenantID: tenant, At: env.Timestamp}
	return h.once(ctx, env, func(ctx context.Context) error {
		_, err := h.svc.Lifecycle(ctx, ev)
		return err
	})
}

// tenantOf decodes data and returns its tenant_id, which must be a UUID and
// agree with the envelope's tenant_id when that is set.
func (h *Handler) tenantOf(env events.Envelope[json.RawMessage]) (string, json.RawMessage, error) {
	if env.ID == "" {
		return "", nil, reject("invalid", "envelope without id")
	}
	var p struct {
		TenantID string `json:"tenant_id"`
	}
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return "", nil, reject("decode", "data is not a JSON object: %v", err)
	}
	tenant, err := domain.ValidTenantID(p.TenantID)
	if err != nil {
		return "", nil, reject("invalid", "%v", err)
	}
	if et := strings.TrimSpace(env.TenantID); et != "" && !strings.EqualFold(et, tenant) {
		return "", nil, reject("invalid", "data tenant_id differs from the envelope's")
	}
	return tenant, env.Payload, nil
}

func (h *Handler) once(ctx context.Context, env events.Envelope[json.RawMessage], fn func(ctx context.Context) error) error {
	dup, err := h.inbox.ProcessOnce(ctx, env.ID, env.Type, fn)
	if err != nil {
		return err
	}
	if dup {
		h.log.Info("consumer: duplicate event skipped",
			map[string]interface{}{"queue": h.queue, "event_type": env.Type, "event_id": env.ID})
	}
	return nil
}

// toDLQ forwards a message that can never be applied. Without the source
// message or a DLQ publisher it is returned as an error, so the queue's own
// redrive policy dead-letters it instead of losing it.
func (h *Handler) toDLQ(ctx context.Context, env events.Envelope[json.RawMessage], rej errReject) error {
	fields := map[string]interface{}{"queue": h.queue, "event_type": env.Type, "event_id": env.ID, "reason": rej.reason, "detail": rej.detail}
	src, ok := events.SourceMessageFromContext(ctx)
	if h.dlq == nil || !ok {
		h.log.Warn("consumer: message rejected; left to the queue's redrive", fields)
		return rej
	}
	if err := h.dlq.SendToDLQ(ctx, src.QueueURL, src.Body, src.Attributes, rej.reason); err != nil {
		return fmt.Errorf("forward to DLQ: %w", err)
	}
	h.log.Warn("consumer: message rejected to the DLQ", fields)
	return nil
}
