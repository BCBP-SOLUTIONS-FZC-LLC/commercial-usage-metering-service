# Usage & Metering — Hand-off to Billing: `UsagePeriodClosed` Is Built (BL-OQ-24)

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Billing |
| Date | 1 December 2026 |
| Checked | `commercial-billing-service` `origin/main` @ `d0d7578`: `api/asyncapi.yaml`, `internal/adapters/consumer/consumer.go`, `internal/adapters/postgres/consumer_repositories.go`, `eventbus/schemas/usage_period_closed.json`, `test/contract/`, `deploy/helm/values.yaml` |
| Our side | Usage & Metering LLD rev 0.5 §7.2.4, as built in phase P5 (branch `feat/usage-metering-p3-p8`, commit `d290a0a`). The contract is `api/asyncapi.yaml` `UsagePeriodClosedPayload` in `commercial-usage-metering-service` |
| Severity | Low. Your consumer is off (`USAGE_BILLING_CONSUMER_ENABLED: "false"`), and your upsert already handles everything below |
| Status | **Answered, 1 Dec 2026:** B-1 to B-5 done in Billing LLD rev 0.79 (branch `docs/usage-period-closed-bl-oq-24`, not yet merged). BL-OQ-24 closed; contract test vendors our schema at `d290a0a` (identical to ours); upsert orders by `revision`, then envelope time. Reply: `2026-12-01-billing-usage-period-closed-reply.md` |

## Summary

| # | Ask | Needed by |
|---|---|---|
| B-1 | Close BL-OQ-24: our LLD exists, is approved, and the event is built | Before `USAGE_BILLING_CONSUMER_ENABLED=true` |
| B-2 | Correct "one per tenant per UTC month" in your AsyncAPI and LLD | Same |
| B-3 | Add the contract test your LLD and ours both mention, against our `api/asyncapi.yaml` | Same |
| B-4 | Optional: also compare `revision` in the upsert | Any time |
| B-5 | Note that `limits` can be `{}` | Same as B-1 |

## B-1 — BL-OQ-24 can close

**What the LLDs say.**
- Your LLD (rev 0.78, line 13 and the §16.1 register) and `billing-open-items.md` still have BL-OQ-24 open: "`UsagePeriodClosed` contract unverified until the Usage & Metering LLD exists".
- Our LLD rev 0.5 was approved on 30 November. §7.2.4 lists the fields as "Confirmed for Billing (BL-OQ-24)".

**What we checked against your `main`, all OK:**
- Your required fields are a subset of ours: `tenant_id`, `period_start`, `period_end`, `tokens_total`, `api_requests_total`, `limits`. `addon_consumed` is optional for you and always present from us.
- The types match:
  - RFC 3339 timestamps;
  - integers ≥ 0;
  - `limits` always an object, so your `jsonb NOT NULL` holds;
  - `plan_code` nullable.
- The upsert keys on `(tenant_id, period_start)`, so the two parts of a conversion month get separate rows.

## B-2 — More than one event per tenant per month

Your `api/asyncapi.yaml` and LLD say "one per tenant per UTC month". As built, a tenant can produce more:

| Case | Events |
|---|---|
| Normal month | One: `period_kind: "monthly"`, `revision: 1` |
| Trial → paid conversion (`FEATURE_CONVERSION_RESET=true`, Product's P-6, on in both Usage & Metering and Entitlements) | Two, with different `period_start`. The trial part is `monthly`, from the 1st to `converted_at`. The paid part is `conversion_split`, from `converted_at` to the next 1st |
| Late records or a correction after the close (within 14 days) | The same `period_start` again with `revision` + 1 and a newer envelope `time` |

**Your upsert already does the right thing:**
- the two conversion parts are different keys;
- a revision replaces the row because its envelope `time` is newer (`consumer_repositories.go:128-147`).

**Ask.** Please correct the text, so nobody later adds a "one per month" check.

## B-3 — Contract test

Both LLDs say Billing's contract test runs against our `api/asyncapi.yaml`, but `test/contract/` has no `UsagePeriodClosed` case yet.

**Ask.** Add one that validates a sample of each case in B-2 against your `usage_period_closed.json` and your decoder. Here is a sample from our side (revision 1, worked example from our LLD §8.5):

```json
{
  "tenant_id": "aaaaaaaa-0000-4000-8000-000000000001",
  "period_start": "2026-11-01T00:00:00Z",
  "period_end": "2026-12-01T00:00:00Z",
  "tokens_total": 5400000,
  "api_requests_total": 1934110,
  "addon_consumed": 400000,
  "limits": {
    "llm_token_quota_monthly": 6000000,
    "base_token_quota": 5000000,
    "api_request_budget_monthly": 2500000,
    "api_rate_limit_rps": 50,
    "model_tier": "standard",
    "entitlement_version": 44
  },
  "period_kind": "monthly",
  "revision": 1,
  "tokens_platform": 120440,
  "is_trial": false,
  "plan_code": "pro",
  "ingest_complete": true,
  "close_run_id": "0193f1e2-0000-7000-8000-000000000001"
}
```

The envelope is platform-events and Glue-framed: registry `usage-events`, schema name `UsagePeriodClosed`, `source: commercial-usage-metering`. Your consumer already decodes that.

## B-4 — Optional: order revisions by `revision` too

**How it works today.** Your upsert keeps the row with the newer envelope `time`. Our envelope `time` is the enqueue time in the producing process:
- the CronJob for a late re-close;
- the api for an operator correction (P6).

**The risk.** Two revisions minutes or days apart cannot realistically invert, but clock skew between pods could in principle. If `revision` is present, comparing it first (`EXCLUDED.revision > current`, then `time`) removes the doubt. This is your call; nothing breaks without it.

## B-5 — `limits` can be `{}`

If a tenant's period closes before Usage & Metering ever read its entitlements (Entitlements unreachable at a first close), we send `"limits": {}`. The keys are absent rather than `null`, because `null` means unlimited (our LLD §7.2.4, our pending revision B-43).

Please store it as is, and don't read missing keys as unlimited.

## What happens next

**On our side:**
- We register the `UsagePeriodClosed` schema in Glue `usage-events` before you enable the consumer. This is P8 (CI registration).
- We don't send `UsagePeriodClosed` in a shared environment until Audit Log has filtered it out of `usage-audit-q` there (their D-33).
- We will tell you when both are done per environment.

**On your side:**
- Close BL-OQ-24 (B-1).
- Fix the "one per month" text (B-2).
- Add the contract test (B-3).
- Then set `USAGE_BILLING_CONSUMER_ENABLED=true` when you choose.
