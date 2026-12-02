# Reply to the AI team: usage feed v1 and the provider model map

**Draft, not sent.** From: Commercial (Usage & Metering). To: AI team; cc Finance, Product.
Re: your usage record v1 and your note on the `backend` values.

We reviewed the record (your Part 3) against LLD §7.3.1 and the ingest decoder as built. Most of it fits. One thing would lose usage, and four proposals need our answer.

## 1. One change we need: `backend` must not be empty

Your record says an embedding call records `backend = ""` when the provider names no model. Ingest requires a non-empty `backend`; an empty one goes to the DLQ at once. That call's `tokens_in` would never be counted against the tenant.

Please send a non-empty fallback for embeddings, the virtual name (`embed`), as you already do for chat (`draft`) and rerank (`rerank`). Reconciliation still reports it as `unmapped_model`, which is the outcome you describe.

## 2. Your four proposals

| Proposal | Our answer |
|---|---|
| Topic `gateway-events` | Accepted. Our queue is `gateway-usage-q` either way (our draft name for the topic was `model-gateway-usage`). The topic name is configuration only. |
| Event type `ModelCallCompleted`, `EventType` message attribute | Accepted. Because `gateway-events` may carry other event types, we will put an SNS filter `EventType = ModelCallCompleted` on `gateway-usage-q`. Please do not publish other types without that attribute set. |
| `usage_reported` (boolean) | Accepted. Ingest ignores unknown fields today, so sending it is safe now. We will read it so a rerank or a stream with no usage chunk is not counted as "zero tokens reported". Until we ship that, treat it as informational. |
| `residency` kept in the record | Yes, keep it. We store it. |

## 3. Things that already match

- `payer` required, with no guessing: this is our `INGEST_REQUIRE_PAYER=true` rule. We keep it off until your `x-payer` release is tagged and the Worker Pool is re-pinned, then turn it on. Your go-live order (merge, tag, switch the feed on last) is the one we want.
- `call_id` as a v4 UUID passed through unchanged, and `tenant_id` as a UUID.
- Envelope with the record as `data`; plain JSON until the registry encoder exists.
- `residency`, `capability` (empty is fine) and `correlation_id` as free text.

## 4. Questions back to you

1. **Task classes.** You send seven `model_profile` values: `draft`, `extract`, `embed`, `rerank`, `judge`, `refine-query`, `refine-instruction`. Please send the mapping from each to a task class (our `TASK_CLASS_MAP` is empty until you publish it; unmapped values are stored as `unknown`).
2. **Rerank.** We have no token count for it, so it contributes nothing to a tenant's tokens. If Finance needs rerank reconciled, the billing unit has to come from Finance and Billing; we are asking them.
3. **Gateway traffic metric.** Which metric name shows Gateway request volume? We need it for the "feed silent" alert.
4. **`correlation_id` for long-form calls.** The platform id with `run:section:attempt` in a separate field works for us if you send that field. We store `correlation_id` as text and do not parse it.

## 5. The `backend` values

We agree with your reading: the right-hand side of our map stays open until Product fixes the exact Bedrock ids and the region check is done. Our `unmapped_model` handling makes the gap safe. Two points for Finance and Product:

- Your list does not include Claude Haiku or Nova Micro, and the proposed tier table names `bge-m3` and `bge-reranker-v2-m3`, which are self-hosted and not on the Bedrock invoice. Each unlisted id would show as `unmapped_model` until added.
- If an inference-profile id (`apac.…`) or an ARN is configured, `backend` carries it exactly, and it needs its own key in `PROVIDER_MODEL_MAP`. Keys may end in `*` (suffix wildcard only).

Please send the values as soon as the routes exist, with the confirmation from a real Bedrock call.
