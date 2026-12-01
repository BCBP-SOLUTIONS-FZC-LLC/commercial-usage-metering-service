# Usage & Metering — Hand-off to Retrieval & Generation (AI team): `usage-rag-q` cannot decode `TenantQuotaRestored`

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | AI team — Retrieval & Generation |
| Date | 1 December 2026 |
| Checked | `llm-retrieval-generation` `origin/main` @ `7d72479`; eventcommon 0.4.0, the version pinned in your `uv.lock` |
| Our side | Usage & Metering LLD rev 0.5 (approved), §7.2.1 and §7.2.3. The producer is built on branch `feat/usage-metering-p3-p8` (P3) |
| Severity | **High** once automatic resumption is live; hidden today |

## The ask

Add `glue=True` to the `usage-rag-q` `QueueSpec` in `src/rag/infrastructure/events/runtime.py`, as `membership-rag-q` already has:

```python
QueueSpec("usage-rag-q", "usage_queue_url", c.CONSUMER_QUOTA_RESUME, h.quota_resume, glue=True),
```

**Done when** a Glue-framed `TenantQuotaRestored` reaches `quota_resume` with its payload decoded. We can send you a sample message from our local stack for a test fixture.

**Needed by:** before you redrive `usage-rag-q-dlq` after the Worker Pool ships (HLD §8.6.1), and in any case before our api publishes in staging.

## What happens today

- **Our side.** Every event on SNS `usage-events` goes out in the platform-events envelope, with `data` Glue-framed against registry `usage-events`. The schema name is the event type, so this one is `TenantQuotaRestored`.
  - The envelope carries `dataschema`, and `data` is a base64 JSON string: header `0x03 0x00` plus a 16-byte version id, then the JSON.
  - Sources: HLD v0.73 §9.3, our LLD §7.2.1, and our code (`internal/adapter/outbound/eventbus/glue_codec.go`, wired in `cmd/server/outbox.go`).
- **Your side.** `QueueSpec.glue` defaults to `False` (`runtime.py:38`), and the `usage-rag-q` spec (`runtime.py:61`) doesn't set it. So the consumer is built with `codec=None` (`runtime.py:99`).
- **eventcommon 0.4.0.** When a message has a `dataschema` and no codec is configured, `consumer/sqs.py` raises (around line 1366: "message has schema_id … but no Codec is configured").

**Result:** every `TenantQuotaRestored` fails to decode. It returns to the queue and is parked in `usage-rag-q-dlq` after five receives. Your handler (`quota_resume`, `consumers.py:271`) never sees it.

## Why nobody has noticed

HLD §8.6.1 already has the `usage-rag-q` consumer refusing the event until the Worker Pool's workflow client exists. Those messages land in the DLQ either way, and a person can still resume a run. The failure only shows when the Worker Pool ships and you redrive the DLQ: the redriven messages fail to decode the same way, and suspended runs never resume automatically.

## What already matches

- **Payload.** Your handler reads `tenant_id` and `resource`, and only acts on token resources (`TOKEN_QUOTA_RESOURCES`, which includes `llm_tokens`). Both fields are required in our schema.
- **Schema.** As of 1 December, our `TenantQuotaRestored` schema also requires `limit` (nullable), `period_start` and `cause`, matching HLD §9.4 and your LLD.
- **`cause`.** It keeps the HLD values `window_reset | limit_raised`. A conversion reset is sent as `window_reset` with `detail: "conversion"`, so you need no enum change (our LLD §7.2.3).
- **Envelope.** `tenant_id`, `subject` (the tenant), `source: commercial-usage-metering`, a UUID v7 `id` and `specversion: "1"`.
- **Ordering.** Events are published ordered per tenant, and a repeat of the same restore can arrive (at-least-once delivery), which your handler already ignores.

## Contract reference

- Event contract: `api/asyncapi.yaml` in `commercial-usage-metering-service`, also served by the api at `GET /asyncapi`.
- JSON schema: `internal/adapter/outbound/eventbus/schemas/tenant_quota_restored.json`.
