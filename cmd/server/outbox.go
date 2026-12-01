package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/glue"

	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/envx"
)

// Producer settings (LLD §12).
const (
	envTopicARN = "SNS_TOPIC_USAGE_EVENTS_ARN"
	envRegistry = "GLUE_REGISTRY"
)

// producerMissing lists what the outbox runner needs outside dev: in
// staging and prod a missing topic or registry is a deployment error.
func producerMissing(appEnv string) []string {
	if envx.DevLike(appEnv) {
		return nil
	}
	return envx.Missing(envTopicARN, envRegistry)
}

// noopPublisher discards envelopes: dev only, with no SNS configured.
type noopPublisher struct{}

func (noopPublisher) Publish(context.Context, events.Envelope[json.RawMessage]) error { return nil }
func (noopPublisher) PublishBatch(context.Context, []events.Envelope[json.RawMessage]) error {
	return nil
}

// newOutboxRunner builds the runner that publishes outbox_events to SNS
// usage-events, Glue-framed (LLD §7.2.1, §7.4). It runs on the usage_system
// pool: outbox_events has no RLS and the runner reads every tenant's rows.
func newOutboxRunner(ctx context.Context, pool *pgcommon.Pool, log postgres.Log) (*outbox.Runner, error) {
	topic := strings.TrimSpace(os.Getenv(envTopicARN))
	var pub events.Publisher = noopPublisher{}
	if topic == "" {
		log.Warn("outbox: no SNS topic configured (dev); events are marked published without being sent", nil)
	} else {
		codec, err := topicCodec(ctx)
		if err != nil {
			return nil, err
		}
		snsEnv := eventcfg.LoadSNS()
		snsEnv.TopicARN = topic
		p, err := events.NewSNSPublisher(eventcfg.SNSConfigFromEnv(snsEnv, log), events.WithCodec(codec))
		if err != nil {
			return nil, fmt.Errorf("SNS publisher: %w", err)
		}
		pub = p
	}
	env := eventcfg.LoadOutbox()
	eventcfg.LogWarningsTo(log, env.Warnings)
	return outbox.NewRunner(eventcfg.RunnerConfigFromEnv(env, pool, pub, log))
}

// topicCodec frames payloads for Glue registry GLUE_REGISTRY, or sends plain
// JSON when no registry is configured (dev).
func topicCodec(ctx context.Context) (events.Codec, error) {
	registry := strings.TrimSpace(os.Getenv(envRegistry))
	if registry == "" {
		return events.NoopCodec{}, nil
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(envx.String("AWS_REGION", "ap-south-1")))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	var opts []func(*glue.Options)
	if ep := os.Getenv("AWS_ENDPOINT_URL"); ep != "" {
		opts = append(opts, func(o *glue.Options) { o.BaseEndpoint = &ep })
	}
	return eventbus.NewGlueCodec(ctx, glue.NewFromConfig(awsCfg, opts...), registry)
}
