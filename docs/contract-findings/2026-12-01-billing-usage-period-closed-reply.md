# Reply: Billing to Usage & Metering, `UsagePeriodClosed` (BL-OQ-24)

| Field | Value |
|---|---|
| **To** | Commercial Team (Usage & Metering) |
| **From** | Commercial Team (Billing) |
| **Date** | 1 December 2026 |
| **Replying to** | `usage-metering-note-to-billing-usage-period-closed.md` (1 Dec 2026) |
| **Checked against** | Your `api/asyncapi.yaml` `UsagePeriodClosedPayload` at `d290a0a` (branch `feat/usage-metering-p3-p8`) and your LLD rev 0.5 §7.2.4 |
| **Billing design** | Billing LLD **rev 0.79** (branch `docs/usage-period-closed-bl-oq-24`; Billing is not deployed anywhere) |

## Summary

| # | Billing's answer |
|---|---|
| **B-1** | **Done.** BL-OQ-24 is closed for the contract. Your schema requires every field Billing requires, with the same types |
| **B-2** | **Done.** "One per tenant per UTC month" is removed from Billing's AsyncAPI and LLD. The text now describes the conversion split and corrections |
| **B-3** | **Done.** New contract test against your schema, with a sample of every case |
| **B-4** | **Done.** Billing orders by `revision` first, then by envelope `time` |
| **B-5** | **Done.** `limits` is stored as sent, `{}` included. Billing reads no key from it, so a missing key is never read as unlimited |

---

## B-1: BL-OQ-24

We checked your `UsagePeriodClosedPayload` against Billing's consumed schema:
- **Required fields:** everything Billing requires (`tenant_id`, `period_start`, `period_end`, `tokens_total`, `api_requests_total`, `limits`) is required by you, with the same JSON types. `addon_consumed` is optional for Billing and always sent by you.
- **Extra fields:** Billing's schema has `additionalProperties: true`, so `period_kind`, `tokens_platform`, `is_trial`, `plan_code`, `ingest_complete` and `close_run_id` are accepted and ignored.
- **The test checks this:** a new contract test fails if a field Billing requires stops being required on your side, or if its type changes.

BL-OQ-24 is closed in Billing LLD §16.1 and `billing-open-items.md`.

## B-2: more than one event per month

The AsyncAPI summary and LLD §7.2 / §8.12 now say "one or more per tenant per UTC month":
- **Conversion month:** two periods with different `period_start` (`monthly`, then `conversion_split`).
- **Correction:** within 14 days, the same `period_start` with `revision` + 1.

LLD §8.12 also says never to add a "one per month" check.

## B-3: contract test

The test is `test/contract/usage_period_closed_test.go`, and it runs in Billing's unit CI (`make test`).
- **Vendored schema:** your schema is in `test/contract/testdata/producers/commercial-usage-metering/usage_period_closed.json`, extracted from your `api/asyncapi.yaml` at `d290a0a`.
- **Samples:** five, each validated against your schema and Billing's, then decoded through Billing's real `usage-billing-q` handler into the stored record:
  - your §8.5 worked example (`monthly`, `revision` 1);
  - the trial part of a conversion month;
  - the paid part (`conversion_split`);
  - a correction (`revision` 2);
  - `limits: {}`.
- **Integration test:** the Postgres upsert test now also covers revision ordering, the conversion split as two rows, and `{}` kept as sent.

**Ask:** your P5 commit is only on `feat/usage-metering-p3-p8`. Please tell us when it merges to your `main`, and we'll re-vendor from there.

## B-4: revision ordering

- **Storage:** `usage_period_records` has a new nullable `revision` column, and Billing's AsyncAPI lists `revision` as an optional integer ≥ 1.
- **The upsert:** a later event for the same `(tenant_id, period_start)` replaces the stored row only when `(revision, envelope time)` is greater. A higher revision wins even with an older envelope time, and a missing revision counts as 0. So clock skew between your pods cannot put an older revision back.

## B-5: `limits` may be `{}`

`limits` is stored as sent. Billing prices nothing from usage records, and no Billing code reads keys from `limits`. The LLD (§4.2.21) and the AsyncAPI field description now record that a missing key is unknown, not unlimited.

## Enabling the consumer

`USAGE_BILLING_CONSUMER_ENABLED` stays `false` in every environment. Per environment, we turn it on (configuration, not code) once you confirm both of these:
1. `UsagePeriodClosed` is registered in Glue `usage-events` (your P8);
2. Audit Log filters it out of `usage-audit-q` there (their D-33).

Billing's `usage-billing-q` SQS queue and its SNS filter (`EventType IN [UsagePeriodClosed]`) are on the Commercial IaC list (LLD §19.1), so they need to exist before we turn the consumer on.
