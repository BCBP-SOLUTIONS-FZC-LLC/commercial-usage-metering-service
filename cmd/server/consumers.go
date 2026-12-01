package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/consumer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/envx"
)

// consumedQueues are the api process's low-volume queues (LLD §3, §7.3.2,
// §7.3.3) and the env var holding each URL.
var consumedQueues = []struct{ name, env string }{
	{consumer.QueueEntitlementUsage, "ENTITLEMENT_USAGE_QUEUE_URL"},
	{consumer.QueueTenantUsage, "TENANT_USAGE_QUEUE_URL"},
	{consumer.QueueMembershipUsage, "MEMBERSHIP_USAGE_QUEUE_URL"},
}

// consumerMissing lists the queue URLs outside dev: without them the limit
// path and the lifecycle never hear of a change (the resync is only the
// backstop).
func consumerMissing(appEnv string) []string {
	if envx.DevLike(appEnv) {
		return nil
	}
	keys := make([]string, len(consumedQueues))
	for i, q := range consumedQueues {
		keys[i] = q.env
	}
	return envx.Missing(keys...)
}

// sqsAPI is what the consumers and the DLQ publisher need from the SQS
// client main.go builds (only main.go imports the SDK).
type sqsAPI interface {
	events.SQSClientLike
	events.DLQClientLike
}

// startConsumers starts one platform-events SQS consumer per configured
// queue: Glue-decoding (every producer publishes Glue-framed outside dev),
// DLQ forwarding at SQS_MAX_RECEIVE_COUNT (§7.4), and an inbox per queue on
// the usage_system pool. A queue whose URL is unset is skipped (dev).
func startConsumers(ctx context.Context, sysPool *pgcommon.Pool, client sqsAPI, log postgres.Log) ([]events.Consumer, error) {
	dlq, err := events.NewSQSDLQPublisherWithClient(events.DLQConfig{ConsumerName: serviceName, Logger: log}, client)
	if err != nil {
		return nil, fmt.Errorf("DLQ publisher: %w", err)
	}
	svc := service.NewLifecycleService(postgres.NewTxRunner(sysPool), postgres.LifecycleStore{}, service.LifecycleConfig{
		ConversionReset: envx.Bool("FEATURE_CONVERSION_RESET", true),
	})
	base := eventcfg.LoadSQS()
	eventcfg.LogWarningsTo(log, base.Warnings)
	if base.MaxReceiveCount == 0 {
		base.MaxReceiveCount = envx.Int("SQS_MAX_RECEIVE_COUNT", 4)
	}

	var started []events.Consumer
	for _, q := range consumedQueues {
		url := strings.TrimSpace(os.Getenv(q.env))
		if url == "" {
			log.Warn(q.env+" unset: consumer disabled", map[string]interface{}{"queue": q.name})
			continue
		}
		if _, err := dlq.ResolveDLQ(ctx, url); err != nil {
			return started, fmt.Errorf("%s has no usable DLQ (RedrivePolicy): %w", q.name, err)
		}
		inbox, err := postgres.NewIdempotencyRepository(sysPool, q.name)
		if err != nil {
			return started, err
		}
		h := consumer.New(q.name, inbox, svc, dlq, log)
		env := base
		env.QueueURL = url
		opts := append(eventcfg.SQSConsumerOptions(env),
			events.WithConsumerCodec(events.GlueDecodeCodec{}),
			events.WithDLQForwarding(dlq))
		c, err := events.NewSQSConsumerWithClient(eventcfg.SQSConfigFromEnv(env, log), client, h.Handle, opts...)
		if err != nil {
			return started, fmt.Errorf("consumer %s: %w", q.name, err)
		}
		go func(name string) {
			if err := c.Start(ctx); err != nil {
				log.Error("consumer stopped", map[string]interface{}{"queue": name, "error": err.Error()})
			}
		}(q.name)
		started = append(started, c)
		log.Info("consumer started", map[string]interface{}{"queue": q.name})
	}
	return started, nil
}
