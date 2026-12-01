package feed

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// SQSAPI is the part of the SQS client the consumer uses.
type SQSAPI interface {
	ReceiveMessage(ctx context.Context, in *sqs.ReceiveMessageInput, opts ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error)
	DeleteMessageBatch(ctx context.Context, in *sqs.DeleteMessageBatchInput, opts ...func(*sqs.Options)) (*sqs.DeleteMessageBatchOutput, error)
	GetQueueAttributes(ctx context.Context, in *sqs.GetQueueAttributesInput, opts ...func(*sqs.Options)) (*sqs.GetQueueAttributesOutput, error)
}

// DLQ forwards a message to its queue's dead-letter queue (platform-events).
type DLQ interface {
	SendToDLQ(ctx context.Context, sourceQueueURL string, body []byte, attrs map[string]string, reason string) error
}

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

// Config configures the consumer.
type Config struct {
	QueueURL   string        // GATEWAY_USAGE_QUEUE_URL
	Workers    int           // receive loops; default 2
	WaitTime   time.Duration // long poll; default 20 s
	Visibility time.Duration // visibility while a batch is processed; default 60 s
	Policy     domain.IngestPolicy
	Now        func() time.Time
	ErrorPause time.Duration // after a receive or batch error; default 1 s
}

// Consumer receives gateway-usage-q in batches of up to 10 (LLD §8.1).
type Consumer struct {
	cfg    Config
	sqs    SQSAPI
	dlq    DLQ
	ingest Ingester
	obs    Observer
	log    Logger

	stop context.CancelFunc
	done sync.WaitGroup
}

// NewConsumer builds a consumer.
func NewConsumer(cfg Config, client SQSAPI, dlq DLQ, ingest Ingester, obs Observer, log Logger) *Consumer {
	if cfg.Workers <= 0 {
		cfg.Workers = 2
	}
	if cfg.WaitTime <= 0 {
		cfg.WaitTime = 20 * time.Second
	}
	if cfg.Visibility <= 0 {
		cfg.Visibility = 60 * time.Second
	}
	if cfg.ErrorPause <= 0 {
		cfg.ErrorPause = time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Consumer{cfg: cfg, sqs: client, dlq: dlq, ingest: ingest, obs: obs, log: log}
}

// Start runs the receive loops until Stop.
func (c *Consumer) Start(ctx context.Context) {
	ctx, c.stop = context.WithCancel(ctx)
	for i := 0; i < c.cfg.Workers; i++ {
		c.done.Add(1)
		go func() {
			defer c.done.Done()
			for ctx.Err() == nil {
				if err := c.Poll(ctx); err != nil && ctx.Err() == nil {
					pause(ctx, c.cfg.ErrorPause)
				}
			}
		}()
	}
}

// Stop ends the loops and waits for in-flight batches.
func (c *Consumer) Stop() {
	if c.stop != nil {
		c.stop()
	}
	c.done.Wait()
}

// Health reports whether SQS is reachable (the ingest /readyz, LLD §11.6).
func (c *Consumer) Health(ctx context.Context) error {
	_, err := c.sqs.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl:       aws.String(c.cfg.QueueURL),
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameApproximateNumberOfMessages},
	})
	return err
}

// ErrBatch is returned by Poll when the batch could not be committed; its
// messages stay on the queue and are redelivered.
var ErrBatch = errors.New("feed: batch not committed")

// Poll receives one batch and processes it.
func (c *Consumer) Poll(ctx context.Context) error {
	out, err := c.sqs.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:                    aws.String(c.cfg.QueueURL),
		MaxNumberOfMessages:         10,
		WaitTimeSeconds:             int32(c.cfg.WaitTime / time.Second),
		VisibilityTimeout:           int32(c.cfg.Visibility / time.Second),
		MessageSystemAttributeNames: []sqstypes.MessageSystemAttributeName{sqstypes.MessageSystemAttributeNameSentTimestamp},
	})
	if err != nil {
		if ctx.Err() == nil {
			c.log.Warn("feed: receive failed", map[string]interface{}{"error": err.Error()})
		}
		return err
	}
	if len(out.Messages) == 0 {
		c.obs.Lag(0) // drained: no lag (UM-I2 reads it, §8.7 step 2)
		return nil
	}
	return c.process(context.WithoutCancel(ctx), out.Messages)
}

// process validates every message, sends rejects to the DLQ, ingests the rest
// in one transaction, and deletes what is settled. A message is deleted only
// after its records committed or it reached the DLQ (LLD §8.1).
func (c *Consumer) process(ctx context.Context, msgs []sqstypes.Message) error {
	now := c.cfg.Now()
	var records []domain.UsageRecord
	var accepted, settled []sqstypes.Message
	oldest := now
	for _, m := range msgs {
		if sent := sentAt(m); !sent.IsZero() && sent.Before(oldest) {
			oldest = sent
		}
		recs, reason := c.validate(aws.ToString(m.Body), now)
		if reason != "" {
			c.obs.Rejected(reason)
			if err := c.dlq.SendToDLQ(ctx, c.cfg.QueueURL, []byte(aws.ToString(m.Body)), nil, string(reason)); err != nil {
				// Not settled: redelivered, and the queue's own redrive policy
				// moves it to the DLQ in the end.
				c.log.Error("feed: DLQ forward failed", map[string]interface{}{"reason": string(reason), "error": err.Error()})
				continue
			}
			c.log.Warn("feed: record rejected to DLQ", map[string]interface{}{"reason": string(reason), "message_id": aws.ToString(m.MessageId)})
			settled = append(settled, m)
			continue
		}
		records = append(records, recs...)
		accepted = append(accepted, m)
	}
	c.obs.Lag(now.Sub(oldest))

	var batchErr error
	if len(records) > 0 {
		if _, err := c.ingest.IngestBatch(ctx, records); err != nil {
			c.obs.BatchFailed()
			c.log.Error("feed: batch not committed; messages will be redelivered",
				map[string]interface{}{"messages": len(accepted), "error": err.Error()})
			batchErr = errors.Join(ErrBatch, err)
		} else {
			settled = append(settled, accepted...)
		}
	}
	c.deleteAll(ctx, settled)
	return batchErr
}

func (c *Consumer) validate(body string, now time.Time) ([]domain.UsageRecord, domain.RejectReason) {
	raws, err := Decode([]byte(body))
	if err != nil {
		return nil, reasonOr(err, domain.RejectDecode)
	}
	out := make([]domain.UsageRecord, 0, len(raws))
	for _, raw := range raws {
		r, err := c.cfg.Policy.Validate(raw, now)
		if err != nil {
			return nil, reasonOr(err, domain.RejectInvalid)
		}
		out = append(out, r)
	}
	return out, ""
}

func (c *Consumer) deleteAll(ctx context.Context, msgs []sqstypes.Message) {
	for start := 0; start < len(msgs); start += 10 {
		end := min(start+10, len(msgs))
		entries := make([]sqstypes.DeleteMessageBatchRequestEntry, 0, end-start)
		for i, m := range msgs[start:end] {
			entries = append(entries, sqstypes.DeleteMessageBatchRequestEntry{Id: aws.String(strconv.Itoa(i)), ReceiptHandle: m.ReceiptHandle})
		}
		out, err := c.sqs.DeleteMessageBatch(ctx, &sqs.DeleteMessageBatchInput{QueueUrl: aws.String(c.cfg.QueueURL), Entries: entries})
		if err != nil {
			// Redelivered; the (month, call_id) key makes the retry a no-op (UE-1).
			c.log.Warn("feed: delete failed; messages will be redelivered", map[string]interface{}{"error": err.Error()})
			continue
		}
		if len(out.Failed) > 0 {
			c.log.Warn("feed: some deletes failed; they will be redelivered", map[string]interface{}{"failed": len(out.Failed)})
		}
	}
}

func reasonOr(err error, def domain.RejectReason) domain.RejectReason {
	if r := domain.RejectReasonOf(err); r != "" {
		return r
	}
	return def
}

func sentAt(m sqstypes.Message) time.Time {
	ms, err := strconv.ParseInt(m.Attributes[string(sqstypes.MessageSystemAttributeNameSentTimestamp)], 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func pause(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
