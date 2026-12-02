# Request to platform-events: what we need to drop our last direct AWS use

**Delivered in platform-events v2.4.0 (2 Dec 2026); adopted here (CHANGELOG, LLD change B-73).** Originally a draft request. From: Commercial (Usage & Metering). To: the platform-events team.
Library version checked: `platform-events/v2` v2.3.0 (the latest release).

Outbox publishing, the envelope consumers (inbox dedup, DLQ forwarding), the DLQ publisher and the audit outbox already go through platform-events. Three things in this service still use the AWS SDK directly because v2.3.0 has no equivalent. Each is a small, contained piece of code on our side that we would delete once the library offers it.

## 1. Usage-feed consumer (`internal/adapter/inbound/feed`, SQS SDK)

We receive up to 10 messages per poll and count them in **one transaction** (counter rows are updated once per tenant and batch, not once per message). `events.NewSQSConsumer` calls a handler per message, which would turn each batch into up to 10 transactions on the same counter rows. We also need two signals the consumer does not give:

| Need | Why | Suggested shape |
|---|---|---|
| **Batch handler** | One transaction per poll; per-message outcome (ack, forward to DLQ, retry) | `WithBatchHandler(func(ctx, []Envelope[json.RawMessage]) []Result)`, or `NewSQSBatchConsumer` |
| **Poll observer, including empty receives** | A confirmed empty receive is how we know the queue is drained. UM-I2 answers `503 INGEST_BEHIND` from it (LLD §8.7 step 2). Faking "drained" from idleness would be wrong when SQS itself is unreachable | `WithPollObserver(func(received int, oldestSentAt time.Time, err error))` |
| **The SQS `SentTimestamp` per message** | Lag = now − oldest sent time (the `ingest_lag_seconds` metric, the HPA and the alert) | on `Envelope` or in the source-message context (`SourceMessageFromContext` already carries the queue URL and body) |
| **Health** | `/readyz` pings SQS | an exported `Consumer.Health(ctx) error`, or the queue stats below |

Also: the feed's bodies are the platform envelope with the usage record as `data` (the AI team's v1 record). We would drop support for bare-record and array bodies.

## 2. Queue-empty check in the close job (`cmd/jobs`, SQS `GetQueueAttributes`)

Before closing a period the job checks that `gateway-usage-q` has no visible and no in-flight messages. The library samples depth internally (`WithQueueDepthMetrics`) but exports nothing we can call.

Suggested: `events.QueueStats(ctx, queueURL) (visible, inFlight, delayed int, err error)`, on a client built from the same `SQSConfig` (region, endpoint override).

## 3. Glue schema registry encoder (`internal/adapter/outbound/eventbus/glue_codec.go`, Glue SDK)

`GlueDecodeCodec` is decode-only; its `Encode` always fails. We produce `usage-events` with a `ValidatingCodec(GlueCodec)` of our own: it resolves the schema version id (`GetSchemaByDefinition`) once per event type at startup and prepends the 18-byte header. This is the framing the AI team is also waiting for ("registry framing waits for the platform's encoder").

Suggested: a library `GlueCodec` with `NewGlueCodec(ctx, GlueClient, registryName)` and `Encode`, sharing `GlueDecodeCodec`'s header handling. Our implementation is a starting point; we are glad to contribute it.

## Outcome

v2.4.0 added `NewSQSBatchConsumer`, `inbox.Store.ProcessBatch`, `WithPollObserver`, `SourceMessage.SentTimestamp`, `QueueInspector` (`Stats`, `Health`) and `GlueCodec`. All three pieces are replaced; the exceptions in arch-lint, the guard script and the hook are removed.
