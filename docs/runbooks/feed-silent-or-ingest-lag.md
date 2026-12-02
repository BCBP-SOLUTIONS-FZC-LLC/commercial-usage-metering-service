# Feed silent or ingest lag

Alerts: `UsageMeteringFeedSilent` (SEV-2, AI team and Commercial), `UsageMeteringIngestLag` (SEV-2), `UsageMeteringDLQNotEmpty` (SEV-3). LLD §20.5.

The AI team owns the usage feed (CD-11): their forwarder publishes Gateway trace spans to `gateway-usage-q`, and `ingest` counts them.

1. **Look at the queue:** depth and age of `gateway-usage-q`, and its DLQ contents. In the DLQ, look for a schema change or content fields.
2. **Depth zero while the Gateway has traffic:** the AI team's collector or forwarder has stopped. Page the AI team on-call. Records are buffered on their side, and totals fill in when the feed drains.
3. **Depth growing:** scale `ingest` (the HPA scales on lag up to 6 replicas; raise `ingest.autoscaling.maxReplicas` if it is pinned), and check database latency.
4. **DLQ redrive:** only after the cause is understood. Records are idempotent per `(month, call_id)` (UE-1), so a redrive never double-counts.

Note: `UsageMeteringDLQNotEmpty` covers the envelope consumers' queues (api, `SQS_QUEUE_DEPTH_INTERVAL`). The `gateway-usage-q` DLQ is not sampled yet (B-68): check it in the SQS console or with `aws sqs get-queue-attributes`.

Note: `UsageMeteringFeedSilent` renders only once `prometheusRule.gatewayTrafficExpr` names the AI team's Gateway traffic metric (`gen_ai_server_request_duration_seconds`, `_count`; see `values.yaml`). It stays unset in an environment where Prometheus does not yet scrape the Gateway's admin `/metrics`.

## Content in the feed

`UsageMeteringContentInFeed` (SEV-2, Security): records carried prompt or answer fields. They were rejected to the DLQ and never stored (USG-INV-10). Page Security and the AI team to fix the forwarder. Purge the DLQ messages once Security has what it needs; never redrive them.
