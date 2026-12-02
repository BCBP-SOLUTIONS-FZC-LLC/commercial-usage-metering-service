package feed

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// Ingester counts one batch of validated records in one transaction.
type Ingester interface {
	IngestBatch(ctx context.Context, records []domain.UsageRecord) (service.IngestResult, error)
}

// Observer records the feed's metrics (LLD §11.2). Methods may be no-ops.
type Observer interface {
	Rejected(reason domain.RejectReason)
	Lag(d time.Duration)
	BatchFailed()
}

// Logger is the structured logger.
type Logger interface {
	Info(msg string, fields map[string]interface{})
	Warn(msg string, fields map[string]interface{})
	Error(msg string, fields map[string]interface{})
}

// Config configures the handler.
type Config struct {
	Policy domain.IngestPolicy
	Now    func() time.Time
}

// Queue is the queue's name; it is also the inbox's consumer name (LLD §7.4).
const Queue = "gateway-usage-q"

// ErrBatch marks a batch that could not be committed; its messages stay on
// the queue and are redelivered.
var ErrBatch = errors.New("feed: batch not committed")

// Handler is the usage feed's platform-events batch handler (LLD §7.3.1,
// §8.1). Each receive (up to 10 envelopes) is validated, the envelope ids are
// claimed in the inbox, and the records of the unseen ones are counted in the
// same transaction; a message is deleted only after that commit, or after it
// reached the DLQ. Rejected messages are dead-lettered per message and never
// held back by their neighbours.
type Handler struct {
	cfg    Config
	inbox  port.BatchInbox
	ingest Ingester
	obs    Observer
	log    Logger
}

// NewHandler returns the batch handler.
func NewHandler(cfg Config, inbox port.BatchInbox, ingest Ingester, obs Observer, log Logger) *Handler {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Handler{cfg: cfg, inbox: inbox, ingest: ingest, obs: obs, log: log}
}

// PollObserver is the events.PollObserver: a confirmed empty receive is the
// "drained" signal (UM-I2 reads it, §8.7 step 2), a non-empty one reports the
// age of the oldest message, and a failed receive says nothing about the
// queue (SQS may be unreachable), so it records nothing.
func (h *Handler) PollObserver(received int, oldestSentAt time.Time, err error) {
	switch {
	case err != nil:
	case received == 0:
		h.obs.Lag(0)
	case !oldestSentAt.IsZero():
		h.obs.Lag(max(0, h.cfg.Now().Sub(oldestSentAt)))
	}
}

type accepted struct {
	pos  int // position in the received batch
	recs []domain.UsageRecord
}

// HandleBatch is the events.BatchHandler.
func (h *Handler) HandleBatch(ctx context.Context, batch []events.BatchItem) ([]events.BatchResult, error) {
	now := h.cfg.Now()
	results := make([]events.BatchResult, len(batch))
	var ok []accepted
	for i, item := range batch {
		recs, reason := h.validate(item.Envelope, now)
		if reason != "" {
			results[i] = h.deadLetter(item, reason)
			continue
		}
		ok = append(ok, accepted{pos: i, recs: recs})
	}

	for len(ok) > 0 {
		err := h.ingestAccepted(ctx, batch, ok)
		var invalid *port.InvalidEventIDsError
		switch {
		case err == nil:
			for _, a := range ok {
				results[a.pos] = events.BatchAck()
			}
			return results, nil
		case errors.As(err, &invalid):
			// Not UUIDs: dead-letter those, count the rest.
			bad := map[int]bool{}
			for _, j := range invalid.Indexes {
				bad[j] = true
				results[ok[j].pos] = h.deadLetter(batch[ok[j].pos], domain.RejectInvalid)
			}
			rest := ok[:0:0]
			for j, a := range ok {
				if !bad[j] {
					rest = append(rest, a)
				}
			}
			ok = rest
		default:
			h.obs.BatchFailed()
			h.log.Error("feed: batch not committed", map[string]interface{}{"messages": len(ok), "error": err.Error()})
			if len(ok) == 1 {
				results[ok[0].pos] = events.BatchRetry(errors.Join(ErrBatch, err))
				return results, nil
			}
			// One poison message must not take its neighbours down: retrying the
			// whole receive would redeliver all of them together, and after
			// SQS_MAX_RECEIVE_COUNT dead-letter the good ones with the bad one.
			// Isolate it: apply each message on its own; only a message that
			// fails alone is retried (and, if it keeps failing, dead-lettered).
			for _, a := range ok {
				if err := h.ingestAccepted(ctx, batch, []accepted{a}); err != nil {
					results[a.pos] = events.BatchRetry(errors.Join(ErrBatch, err))
					continue
				}
				results[a.pos] = events.BatchAck()
			}
			return results, nil
		}
	}
	return results, nil
}

// ingestAccepted claims the envelope ids of items and counts the records of
// the unseen ones, in one transaction.
func (h *Handler) ingestAccepted(ctx context.Context, batch []events.BatchItem, items []accepted) error {
	evs := make([]port.InboxEvent, len(items))
	for j, a := range items {
		e := batch[a.pos].Envelope
		evs[j] = port.InboxEvent{ID: e.ID, Type: e.Type}
	}
	return h.inbox.ProcessBatchOnce(ctx, evs, func(ctx context.Context, fresh []int) error {
		var records []domain.UsageRecord
		for _, j := range fresh {
			records = append(records, items[j].recs...)
		}
		if len(records) == 0 {
			return nil
		}
		_, err := h.ingest.IngestBatch(ctx, records)
		return err
	})
}

func (h *Handler) deadLetter(item events.BatchItem, reason domain.RejectReason) events.BatchResult {
	h.obs.Rejected(reason)
	h.log.Warn("feed: record rejected to DLQ", map[string]interface{}{"reason": string(reason), "message_id": item.Source.MessageID})
	return events.BatchDeadLetter(string(reason))
}

func (h *Handler) validate(env events.Envelope[json.RawMessage], now time.Time) ([]domain.UsageRecord, domain.RejectReason) {
	raws, err := DecodeEnvelope(env)
	if err != nil {
		return nil, reasonOr(err, domain.RejectDecode)
	}
	out := make([]domain.UsageRecord, 0, len(raws))
	for _, raw := range raws {
		r, err := h.cfg.Policy.Validate(raw, now)
		if err != nil {
			return nil, reasonOr(err, domain.RejectInvalid)
		}
		out = append(out, r)
	}
	return out, ""
}

func reasonOr(err error, def domain.RejectReason) domain.RejectReason {
	if r := domain.RejectReasonOf(err); r != "" {
		return r
	}
	return def
}
