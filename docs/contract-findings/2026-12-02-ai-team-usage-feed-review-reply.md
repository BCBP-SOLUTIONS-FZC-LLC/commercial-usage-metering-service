# AI team's reply to our usage-feed review (2 Dec 2026)

Source: the AI team's `reply-to-commercial-usage-feed-review.md` (a draft they had not sent when we read it). It answers `2026-12-02-ai-team-usage-feed-reply.md`.

## What it settles

| Our item | Their answer | Effect here |
|---|---|---|
| Empty `backend` on embeddings | Fixed: the forwarder sends the virtual name (`embed`); a span with neither a model name nor a virtual name is rejected with an alert line. Unit test plus a local end-to-end run (6 of 6, no duplicates in 12). | The DLQ risk is closed on their side. No change here. |
| Topic, `ModelCallCompleted`, `EventType` attribute | Accepted. The publisher library sets `EventType`. A hand-set attribute passed a local `EventType = ModelCallCompleted` filter; the forwarder's own message was not run through a filter. | Our `gateway-usage-q` subscription filter (B-70, `deploy/messaging`) stands. Test it with a real forwarder message before staging. |
| `usage_reported`, `residency` | Sent and kept. | Ignored on read until we agree to use `usage_reported`. |
| Task classes | `task_class` is sent and equals `model_profile` (the seven HLD §10.2 names), pinned by a test. | `TASK_CLASS_MAP` can stay empty. Product and Finance say whether a reporting category list is wanted. |
| Rerank unit | Not theirs; Finance and Billing. | Open with Finance and Billing. |
| Gateway traffic metric | `gen_ai_server_request_duration_seconds` (`_count`); checked on Gateway v1.2.0 with a stand-in model, not Bedrock. Production scrape not set up. | Named in `values.yaml` and the runbook. `prometheusRule.gatewayTrafficExpr` stays empty until the scrape exists. |
| `correlation_id` for long-form calls | Agreed in principle; a new field and engine tag, no date. | Nothing now. We store `correlation_id` as text. |

## Conditions and what is still open

- `call_id` is the caller's id only where the Gateway routes set `preserveXRequestID`. Production routes do not exist yet.
- The feed stays off until the Worker Pool's re-pin to the engine tag that sends `x-payer` (`engine-v1.3.2`, since `v1.5.0`) is merged. They will tell us. Keep `INGEST_REQUIRE_PAYER` off until then (see `INGEST_REQUIRE_PAYER` in LLD §7.3.1).
- No real Bedrock call, no AWS topic or queue, no registry framing, no outage longer than 20 seconds. The eight `backend` values wait on Product's choice of ids.
- Their note says the draft they replied to was ours of 2 Dec; it has not been sent to them yet from here.
