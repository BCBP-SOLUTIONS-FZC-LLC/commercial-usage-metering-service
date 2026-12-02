# Hand-off to the AI team: the usage feed is consumed as a platform envelope

**Draft, not sent.** From: Commercial (Usage & Metering). To: AI team; cc Platform (platform-events), Finance.
Re: your reply of 2 December 2026 on usage feed v1 (`reply-to-commercial-usage-feed-review.md`).

We now consume `gateway-usage-q` with platform-events v2.4.0's batch consumer and its inbox, instead of our own SQS loop. This narrows what we accept on the queue. Please check the three points below against your forwarder before the feed is switched on. Nothing is deployed anywhere yet.

## 1. What we need from the message

| Requirement | Detail |
|---|---|
| **A platform envelope** | The SQS message body is the platform-events envelope: `id`, `type`, `source`, `time`, `tenant_id`, `data`. SNS raw message delivery must be on for our subscription (the library cannot parse SNS's own wrapper). |
| **`id` is a UUID** | Any UUID version (platform-events' publisher uses v7). We claim it in our inbox for dedup. A message whose `id` is not a UUID is dead-lettered with reason `invalid`, with no retry. |
| **`type` = `ModelCallCompleted`** | Unchanged from your proposal. The `EventType` message attribute carries the same value, for our subscription filter. |
| **`tenant_id` on the envelope** | Optional. When set, every record in `data` must carry the same `tenant_id`, or the message is dead-lettered (`invalid`). |
| **`data`** | One usage record (your Part 3 fields), or `{"records":[…]}`, or an array of records. One record per call is what you described; the other two forms still work. Plain JSON or Glue-framed; the library unwraps Glue. |

## 2. What we no longer accept

These go to the dead-letter queue and are not counted:

- A message body that is a bare record or a bare array (no envelope).
- An envelope nested inside another envelope's `data`.

Our earlier decoder tolerated both while the format was open. Your v1 description (envelope with the record as `data`) already matches what we now require, so we expect no change on your side. Please confirm.

## 3. What did not change

- The record fields, their validation and the content ban (a field named `prompt`, `completion`, `messages` or `content`, at any depth, is rejected and alerts).
- `payer` stays optional on our side until you tell us the feed is live; keep `INGEST_REQUIRE_PAYER` off until then.
- `call_id` stays the idempotency key for a call. We also dedupe on it per month, so a record republished under a new envelope `id` is still counted once.
- Delivery is at least once. A repeated envelope `id` is skipped by our inbox.

## 4. What we ask you to do

1. **Confirm** the forwarder publishes envelopes with a UUID `id` and `type = ModelCallCompleted` (we expect the platform-events publisher already does this; we have not run your forwarder against our consumer).
2. **Run one real forwarder message through our filter.** Your earlier test set the `EventType` attribute by hand. We need one message published by the forwarder to arrive on a queue subscribed with the policy `EventType = ModelCallCompleted` and raw delivery on. Until then the filter is untested end to end.
3. **Tell us** if any message can reach `gateway-usage-q` that is not a `ModelCallCompleted` envelope (another type on `gateway-events`, a test message). We would filter it out rather than dead-letter it.

## 5. What we have done (for your information)

- Verified against unit tests and a Postgres-backed test of the inbox claim (duplicates, repeats within one batch, a failed batch leaving no claim, a non-UUID id). The consumer itself has not run against a real queue or your forwarder.
- Lag and "drained" now come from the consumer's poll results, so a reachable but empty queue is distinguished from an unreachable SQS.

## 6. Still open from earlier notes

The eight `backend` values and the inference-profile question (Product's choice of Bedrock ids), the rerank billing unit (Finance and Billing), registry framing of the events, and your Worker Pool re-pin before the feed goes live.
