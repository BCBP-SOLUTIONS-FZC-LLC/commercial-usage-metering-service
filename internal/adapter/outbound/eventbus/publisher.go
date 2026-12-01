package eventbus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// SystemActor is the actor of every produced event: they are all
// system-originated (LLD §7.2.1, UM-b; Audit D-30).
const SystemActor = "00000000-0000-0000-0000-0000000000c1"

// TraceIDFunc returns the trace id of ctx, or "".
type TraceIDFunc func(ctx context.Context) string

// Publisher implements port.EventPublisher: it validates the payload against
// its schema, wraps it in a platform-events envelope (LLD §7.2.1) and inserts
// it into outbox_events in the transaction carried by ctx, ordered by tenant
// (LLD §7.4). The outbox runner publishes it later.
type Publisher struct {
	validator *Validator
	process   string // user agent suffix: api | ingest | worker | job
	traceID   TraceIDFunc
}

var _ port.EventPublisher = (*Publisher)(nil)

// NewPublisher builds a publisher for a process ("api", "ingest", "worker", "job").
func NewPublisher(v *Validator, process string, traceID TraceIDFunc) *Publisher {
	if traceID == nil {
		traceID = func(context.Context) string { return "" }
	}
	return &Publisher{validator: v, process: process, traceID: traceID}
}

// ErrNoTx: Enqueue was called outside a transaction (LLD §7.4).
var ErrNoTx = errors.New("eventbus: enqueue needs the business transaction")

// Enqueue validates and enqueues ev with envelope id id.
func (p *Publisher) Enqueue(ctx context.Context, id string, ev domain.Event) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return ErrNoTx
	}
	payload, err := json.Marshal(ev.Payload)
	if err != nil {
		return fmt.Errorf("eventbus: marshal %s: %w", ev.Type, err)
	}
	if err := p.validator.Validate(ev.Type, payload); err != nil {
		return err
	}
	opts := []events.EnvelopeOpt{
		events.WithTenantID(ev.TenantID),
		events.WithSubject(ev.TenantID),
		events.WithActor(SystemActor),
		events.WithIPAddress("system"),
		events.WithUserAgent(domain.EventSource + "/" + p.process),
		events.WithSchemaVersion(SpecVersion),
	}
	if t := p.traceID(ctx); t != "" {
		opts = append(opts, events.WithTraceID(t), events.WithCorrelationID(t))
	}
	env := events.NewEnvelope(ev.Type, domain.EventSource, json.RawMessage(payload), opts...)
	env.ID = id
	// Ordered per tenant, so a tenant's warning, exceeded and restored reach
	// consumers in the order they were decided.
	return outbox.EnqueueOrdered(ctx, tx, env, ev.TenantID)
}

// SpecVersion is the envelope specversion (LLD §7.2.1, as Billing §7.3.1).
const SpecVersion = "1"

// IDs implements port.IDGenerator: UUID v7 envelope ids (LLD §7.2.1).
type IDs struct{}

var _ port.IDGenerator = IDs{}

// NewEventID returns a new UUID v7.
func (IDs) NewEventID() string { return uuidV7() }
