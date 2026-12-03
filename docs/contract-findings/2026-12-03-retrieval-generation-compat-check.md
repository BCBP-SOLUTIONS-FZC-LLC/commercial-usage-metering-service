# Usage & Metering vs Retrieval & Generation: compatibility check

| Field | Value |
|---|---|
| Date | 3 December 2026 |
| Checked | this service `2820489`; `llm-retrieval-generation` `99db4f5` (main, includes PR #32); eventcommon 0.4.0 |
| Method | read-only code and docs review; nothing was run end to end |
| LLD | rev-0.6-pending B-80 |

## Result

| Touchpoint | Verdict |
|---|---|
| Usage feed record (R&G `src/usage_feed/record.py`, `app.py`) against our decoder and validation (`feed/decode.go`, `usage_record.go`) | Compatible on the code read; not run end to end |
| Dedupe on `call_id` (UE-1) and the envelope UUID `id` | Compatible |
| `TenantQuotaRestored` on `usage-rag-q`: envelope, Glue, type, payload | Compatible; `glue=True` merged (`runtime.py:66`) |
| ENT-D13 and `quota:*` keys (USG-INV-12) | Compatible: R&G touches none (its Valkey is its own retrieval cache) |
| HTTP APIs | None either way (R&G calls ENT-I1, Tender and IAM, never us) |
| Queues, topic, subscriptions, filters, Helm | Unverified: neither repo provisions them |

The Glue-framed sample we pinned (`internal/adapter/outbound/eventbus/testdata/tenant_quota_restored_glue_envelope.json`) is byte-identical to R&G's `tests/data/tenant_quota_restored_glue_envelope.json`; their consumer test feeds it to `quota_resume`.

## Open items

- **Raw delivery.** Our consumer needs raw SNS delivery on `gateway-usage-q`; a wrapped body is dead-lettered. R&G's `scripts/usage-feed-e2e.sh` subscribed with `RawMessageDelivery=false` (corrected to `true` in R&G PR #33, not yet rerun against floci). Provisioning is B-70.
- **`usage-rag-q` subscription** (`EventType = TenantQuotaRestored`, raw) is Platform's; the R&G LLD still calls the queue "proposed".
- **Worker Pool.** Without a workflow client R&G raises `WORKFLOW_ENGINE_UNAVAILABLE`, the message retries and parks in the DLQ (LLD §18.6).
- **Feed gating.** The feed stays off until the Worker Pool re-pin (`engine-v1.3.2` or later) lands; until then long-form calls carry no `x-payer` and R&G's forwarder drops them. `INGEST_REQUIRE_PAYER` stays off. Production Gateway routes must set `preserveXRequestID` for `call_id` to be the request id.
- `usage_reported=false` (rerank, or a stream without a usage chunk) is counted as 0 tokens, as agreed (B-71).
- R&G's `max_receive_count=3` (consumer-level; eventcommon forwards when the count exceeds it) is not the SQS redrive of 5 (§7.1).

## Fixed with this check

- Our CHANGELOG and the 2026-12-03 follow-up now say PR #32 is merged.
- In R&G, [PR #33](https://github.com/BCBP-SOLUTIONS-FZC-LLC/llm-retrieval-generation/pull/33) (open): the e2e script uses raw delivery; the LLD names the topic `usage-events`, not `usage.events`. The e2e script has not been rerun against floci.
