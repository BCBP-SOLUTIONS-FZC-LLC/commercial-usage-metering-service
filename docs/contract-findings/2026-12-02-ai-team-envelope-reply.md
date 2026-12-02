# AI team's reply to our envelope hand-off (2 Dec 2026)

Source: `reply-to-commercial-usage-feed-envelope.md` (a draft they had not sent when we read it). It answers `2026-12-02-handoff-to-ai-team-usage-feed-envelope.md`.

## What it settles

| Our ask | Their answer | Check here |
|---|---|---|
| Envelope, UUID `id`, `type` `ModelCallCompleted` | Yes; `id` is a UUID v7 from the library; `EventType`, `TenantID`, `Source` and `EventID` attributes set by the publisher | Their captured message runs through our path in `TestForwarderMessage_IsAccepted` (fixture `internal/adapter/inbound/feed/testdata/forwarder_message.json`): parsed by `events.Envelope`, decoded, validated, acknowledged |
| Envelope `tenant_id` equals the record's | Always set from the record | Covered (`DecodeEnvelope` tenant check) |
| One record per call, no content fields, no bare or nested bodies | Yes; 13 record fields | Covered |
| Unknown top-level key `correlation_id` | They also send it (omitted when empty); asked us to confirm it is ignored | It is a known envelope field in platform-events (`Envelope.CorrelationID`), so nothing is rejected; the test asserts it parses |
| `usage_reported` | Sent | The decoder ignores unknown record fields (test passes with it present) |
| The `EventType` filter | Run through their forwarder on a local emulator with raw delivery; only `ModelCallCompleted` arrived | Our side of the filter (`deploy/messaging`, B-70) is still untested against real SNS |
| Anything else on the queue | No other publisher on `gateway-events` | — |

## To tell them

- Their sample is accepted by our decoder and batch handler; `correlation_id` at the top level is fine.
- Their Python `eventcommon` 0.4.0 tracks platform-events v2.2.1, and we consume with v2.4.0. The envelope's wire format is shared, and v2.4.0 added no envelope change we know of (its changelog lists the batch consumer, `GlueCodec`, poll observer, `SentTimestamp`, `QueueInspector`); this is not tested against a real forwarder message on a real queue.

## Still open

The eight `backend` values, the inference-profile question, the rerank billing unit, registry framing, AWS provisioning (topic, queue, subscription with raw delivery and the filter, DLQ), and the go-live signal from the AI team. `INGEST_REQUIRE_PAYER` stays off until they say the feed is live.
