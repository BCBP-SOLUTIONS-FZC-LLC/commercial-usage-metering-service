# Usage & Metering — Hand-off to Platform Edge: Ingress Configuration API, Before First Use

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Platform Edge |
| Date | 1 December 2026 |
| Builds on | Your UM-OQ-11 acceptance and our reply of 30 November 2026 (`usage-metering-reply-to-platform-edge.md`) |
| Our side | Usage & Metering LLD rev 0.5, §18.2 and §18.3. The client is built: `internal/adapter/outbound/ratelimitconfig/client.go` on branch `feat/usage-metering-p3-p8` (phase P4), behind `FEATURE_LIMIT_RENDER`, which is off |
| Severity | Medium. Nothing breaks today. Without PE-3 every apply fails once the flag is on |

## Summary

The agreed contract (PUT tenants, DELETE tenant, GET revision with `active_everywhere`, integer `revision`) is implemented exactly as you accepted it. Before we turn on `FEATURE_LIMIT_RENDER` in any environment, we need four answers.

| # | Ask | Needed by |
|---|---|---|
| PE-3 | How the configuration API authenticates its caller | Before `FEATURE_LIMIT_RENDER=true` anywhere |
| PE-4 | Which error statuses mean "retry" and which mean "don't retry" | Same |
| PE-5 | The exact key and value your rate-limit service writes for the API counter | Before our API sampling runs against your Valkey |
| PE-6 | The base URL per environment | Before staging |

PE-1 (the read-only Valkey principal) is still open from our 30 November reply. Until it is issued, our ceiling check reports `ceiling_reads_total{outcome="error"}` and API sampling is skipped. That is expected and raises no false alert.

## PE-3 — Caller authentication

**Gap.** Neither §18.2 nor your acceptance names a mechanism. HLD v0.73 §11.3 says the configuration API's credentials are held "by this service only". Today our client sends no credential: no `Authorization` header and no client certificate beyond the mesh.

**Options we can build, in our order of preference:**
1. **Mesh identity only.** Your Istio `AuthorizationPolicy` admits only `cluster.local/ns/commercial/sa/commercial-usage-metering` on `/v1/ingress/*`. No change on our side.
2. **Bearer token from OpenBao.** Tell us the path and the header (`Authorization: Bearer …`, or another name). We would read it like our other secrets (LLD §10.5).

**Ask.** Choose one. If it is option 2, give us the OpenBao path per environment.

**Why it matters.** If the API wants a token and we send none, every apply answers `401`. We retry with backoff, `UsageMeteringLimitRenderFailing` fires after five failures, and no API limit changes reach the ingress.

## PE-4 — Error statuses

How our client behaves today:
- Only `202` (PUT, DELETE) or `200` (revision status) counts as success.
- Every other status is a failure. The batch is retried with backoff, from 2 s up to 60 s.
- Redirects are never followed.
- The same `Idempotency-Key` (our apply id) is sent on a retry of the same batch. A new batch gets a new key.

**Ask.** Please confirm, or correct:
- `400` and `422` (a body you reject) mean "don't retry". We would mark the batch failed and alert.
- `409` on a reused `Idempotency-Key` with a different body cannot happen with our key scheme. If it does, we treat it as a defect.
- `5xx` and `429` mean "retry".
- A revision you no longer know (`404` on GET revision) means it was superseded. We would re-send the tenants.

## PE-5 — API counter key, confirmed from your side

We read `quota:usage:{tenant_id}:api_request_budget_monthly:{YYYY-MM}`. The tenant id is a lowercase UUID, the month is UTC, and the value is a decimal integer string. This is the ENT-D13 schema, and you confirmed it on 30 November (UM-OQ-6).

Stock Envoy rate-limit services use their own key format (domain, descriptors, window). So that our sampler isn't reading nothing, please:
- confirm your service writes exactly this key and encoding; and
- send one real example: a key and a value from a dev or staging Valkey. We will add it as a fixture to our contract test.

## PE-6 — Base URLs

Please tell us `RATELIMIT_CONFIG_BASE_URL` per environment. Our client appends `/v1/ingress/...` itself.

## What we will do

- Record your answers in LLD rev 0.6 (§18.2, §18.3).
- Add a contract test against your sample responses and key fixture.
- Keep `FEATURE_LIMIT_RENDER=false` until PE-3, PE-4 and PE-6 are answered and AI-1 has passed on a cluster (LLD §13.4).
