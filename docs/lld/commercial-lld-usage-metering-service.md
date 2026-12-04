# Usage & Metering Service — Low-Level Design

## Tender Management SaaS Platform — Commercial Domain

| Field | Value |
|---|---|
| Document type | Low-Level Design (LLD) |
| Service | `commercial-usage-metering` (Usage & Metering) |
| Go module | `github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service` (the repository name, as Billing does). Service name, ServiceAccount, pod label, envelope `source` and metric prefix stay `commercial-usage-metering` (CD-17, CD-19) |
| Version | 0.6 |
| Date | 5 December 2026 |
| Status | **Approved** (Commercial TL, 30 Nov 2026; all §16.4 reviews complete), subject only to the implementation and deployment dependencies in §16.6. Not yet built: the repository holds only a README and this LLD |
| Owner | Commercial Team (CD-4); approval authority for this LLD |
| Namespace / service account | `commercial` / `commercial-usage-metering` |
| Base HLD | Commercial Domain HLD **v0.74** (the Notification hand-off, no change to this service's design; rev 0.6), based on v0.73 (`hld-commercial-domain-v0.73.md`; `commercial-hld-docs` PRs #8 (v0.72) and #9, **both merged**): CD-60, CD-61, CD-62 (token-limit authority) and §17.17 (Product and Finance decisions). Everything earlier is unchanged from v0.71 |
| Sibling LLDs | `commercial-lld-entitlements-service.md` **1.41** and its code on `main` @ `75e8bbf` (PRs #15–#27 merged; no release tag yet), `commercial-lld-billing-service.md` **rev 0.78** (and `billing-open-items.md`). IAM: Audit Log LLD 0.39 (AL-5, `platform_tenant`), Realm Provisioner LLD 1.42+ (`tenant-usage-q` filter), Core LLD 2.40+ (`TenantMembershipsPurged`) |
| Repository | `BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service`, `docs/lld/commercial-lld-usage-metering-service.md` (CD-3a) |
| Deployment stage | Phase 1 (MVP) per HLD §16. Not built |

### Revision history

| Rev | Date | Change |
|---|---|---|
| 0.6 | 2026-12-05 | **Notification hand-off (documentation and tests only; no code or contract change).** The hand-off of 2026-12-05 asks nothing of this service, but Notification builds three emails from our events (`usage.quota_warning`, `usage.quota_exceeded`, `usage.quota_restored` on `usage-notification-q`, filter on the `EventType` attribute). §7.2.5 now lists the fields its templates read: `resource` (selects the token add-on link versus the usage page), `period_end`, `threshold_pct`, `plan_code`, and `cause` on a restore. Answer to Notification's question on `TenantQuotaRestored` timing: it is **built** and sent only after every enforcement target admits the tenant again (USG-INV-5); Commercial HLD v0.74 corrects its "to build" status. Notification does not consume `UsagePeriodClosed`. New `test/unit/notification_contract_test.go` pins the event type names, those fields, the absence of personal data (USG-EVT-4) and the `usage-notification-q` subscription in `api/asyncapi.yaml`. Notification, not this service, reads Billing and Entitlements for the billing contact and branding |
| 0.1 | 2026-11-30 | **Initial draft.** First specification of everything HLD §5.3 defers to this LLD: the `usage` schema, the usage-feed ingest contract, the usage API (tenant, internal, operator), quota evaluation and the 80 % / 100 % / restored events, limit and model-tier rendering with enforcement-point acknowledgement, the monthly period close with add-on drawdown, the `UsagePeriodClosed` payload Billing consumes (BL-OQ-24, UM-a), lifecycle handling, reconciliation, metering corrections (ENT-D11), the trial usage data for the trial-cost review (UM-4), configuration, deployment and runbooks. Written against the HLD v0.71 **and the as-built Entitlements and Billing code**; every difference between the documents and the code that affects this service is listed in §1.3 and carried into §16 |
| 0.5 | 2026-11-30 | **Approved.** HLD #8 and #9 merged. The Commercial TL approved UM-D2 to UM-D7 and resolved UM-OQ-4 (topic `entitlement-events`, queue `entitlement-usage-q`; D-5 resolved). All §16.4 reviews are complete. **Checked against Entitlements `main` @ `75e8bbf` (LLD 1.41):** #19, #20, #21 and #22 are merged. #22 also carries the `409` mapping and `TestENTI1_ErrorCodesOnTheWire`. #26 aligned the topic and queue names, so UM-OQ-4 is applied there. #21 documented ENT-I3 as built, so UM-OQ-2 is closed. The UM-I2 key `settle:<addon_id>:<expires_at>:<attempt_at>` matches. The ENT-I3 principal restriction (`usageMeteringCaller`) is in the chart. **Gap found:** Entitlements has not applied P-6: `FEATURE_CONVERSION_RESET` is `"false"` in its Helm values, and ENT-D13e still reads "if Product decides" (§16.6). §16.3, §16.4 and §16.6 are updated |
| 0.4 | 2026-11-30 | **Sign-off cleanup; no design change.** UM-OQ-15 is closed: Entitlements built it, merged in #16 and not yet released. UM-OQ-14 is split: the sentinel write is built (#16), and the AI team still has to read the sentinel. D-11 is resolved in Entitlements. UM-D2 now says *covered* add-on tokens (`Sc`), as §8.5 has since rev 0.2. UM-RISK-6 and A-1 are updated: A-1 is confirmed for the ingress. The base HLD is now v0.73. §16.4 gains a status column and adds Product, IAM Audit Log and IAM AuthZ as approvers. §16.6 is new: it separates the sign-off conditions from the go-live dependencies |
| 0.3 | 2026-11-30 | **Entitlements reply and EN-4 note (30 Nov 2026) applied.** Entitlements 1.30–1.32 merged (#15, #16, #17); 1.33 (#19, ENT-D8) and 1.34 (#20, EN-4) open. **D-3 resolved** by #20: ENT-I1 and ENT-T1 return `addon_balance` exactly as §18.1.1. UM-I2 key is `settle:<addon_id>:<expires_at>:<attempt_at>`. Switch order recorded (§19.2 step 6). **Entitlements fixes noted:** (1) ENT-I3 drawdowns now succeed (Entitlements #21, `9d881ed`, merged, not yet released); `409 CONFLICT` and any `5xx` are retried with the same `request_id` (§18.1.2); before the fix every call failed against the database, so no drawdown was ever recorded and the ENT-I3 contract test must run against a real Entitlements with its database (§18.7). (2) A wrong method on a known Entitlements route now returns `405`, not `404`; this service reads ENT-I1 `404` as "unknown tenant" only when `errorCode` is `NOT_FOUND` (confirmed by Entitlements, pinned by their `TestENTI1_ErrorCodesOnTheWire`, PR #22; an unknown path is `404 ROUTE_NOT_FOUND`), and treats `405` as a defect (§8.4 step 2, §18.1, §20.4). This service's own router answers `405 METHOD_NOT_ALLOWED` the same way (§5.5). **UM-OQ-9 AuthZ half done** (AuthZ LLD 1.55, §10.4); `reason` now required on UM-O5 as on every operator mutation; **Finance reply applied:** UM-OQ-13 source and delivery decided (Bedrock CUR, CSV, Finance Operations, by the 5th; manual export as contingency only; unmapped models block the run, §8.11), UM-OQ-7 confirmed by Finance, FN-1 thresholds approved; **Product reply applied:** P-6 / UM-OQ-8 decided as **Option B, reset at conversion** (D-10 resolved, `FEATURE_CONVERSION_RESET` default `true`, enabled together with Entitlements, §8.8); UM-D1 confirmed by Product, UM-OQ-7 closed; **Platform edge reply applied:** UM-OQ-11 ingress contract agreed (§18.2; Gateway allow-list half still with the AI team), UM-OQ-6 / CD-61 agreed (schema, read-only user, ≥ 7-day retention; D-7 resolved, §18.3), CD-60 shared deployment proposed pending AI sizing, UM-O3 to UM-O7 accepted into the gateway catalogue (§10.4); on-call escalation adds Platform Infrastructure (§20.7); PE-1 agreed (shared principal reads ceilings; 7-day retention covers token counters) and PE-2 OP-G2 scheduled, dates to follow; the gateway half waits on Platform edge OP-G2. **UM-OQ-10 answered by Audit Log** (branch `feat/usage-metering-al5`, LLD 0.42, not yet released): AL-5 admits this principal and pod label; `commercial.cross_tenant_job.ran` confirmed; `commercial.usage.corrected` registered (`security_3y`) with the operator as actor and target `{usage_correction, <correction_id>}` (§10.6). Every pod, CronJobs included, carries the exact ServiceAccount and pod label (§13). **D-4 resolved** (UM-OQ-3, #17): ENT-I3 admits only this principal; `x-service-token` is sent in dev only. **D-6 resolved** on the Entitlements side (UM-OQ-5, #19): `addon-expiry` calls UM-I2 behind `FEATURE_ADDON_EXPIRY_SETTLEMENT` (off) and keeps the pack active on anything but `200` or `404 TENANT_NOT_METERED`. UM-I2 `Idempotency-Key` gains a per-attempt suffix; the 24-hour replay rule is unchanged (§5.1, UM-I2, §8.7). §10.2 admits the Entitlements reconciler pod labels. **UM-OQ-6:** `quota-reset` clears M−2 (#17); counter retention ≥ 7 days moves to the Rate Limit Service, which creates the keys. Service address `http://commercial-usage-metering.commercial.svc:8080` recorded (§12). Changed: §1.3 D-4, D-6, D-7; §5.1; UM-I2; §8.7; §10.1; §10.2; §12; §13; §16 |
| 0.2 | 2026-11-30 | **UM-OQ-1 closed: ENT-D13 adopted** (Commercial TL + AI team). Entitlements is the only writer of the Gateway token ceiling in Valkey. The Rate Limit Service is the only writer of the token-consumption counter (`INCR`) and enforces against the ceiling. Usage & Metering no longer renders a token limit: its `gateway_tokens` target becomes a **read-back check** of the published ceiling against the expected value `V + Sc`. Mismatches raise telemetry and alerts and never overwrite the ceiling (§8.4, §8.4.1). Entitlements owns the `+ S` add-back (§8.5), the month-rollover reset and the conversion counter reset (§8.8). A missing ceiling key is **fail-closed** at the Rate Limit Service (`ENTITLEMENT_UNAVAILABLE`, ENT-RISK-1, §18.2.1). Changed: §1, §1.1, §1.3 D-1, §2, §3, §3.4 (USG-INV-2, -5, new -12), §4.2.7, §5, §8.4–§8.8, §9.5, §9.6, §11, §12, §13.4, §14.1, §16, §18.2, §19, §20.2. New: D-11 (the as-built ceiling write deletes the key for an unlimited tenant, which fail-closed would deny), UM-OQ-14 to UM-OQ-16, UM-RISK-6. The expected ceiling uses covered add-on tokens `Sc` (`addon_settlements.tokens_covered`), not reported `S`, to match Entitlements 1.30 ENT-D13a after a shortfall |

---

## Table of Contents

1. [Document Overview](#1-document-overview)
2. [Service Responsibilities and Boundaries](#2-service-responsibilities-and-boundaries)
3. [Architecture and Package Layout](#3-architecture-and-package-layout)
4. [Data Model](#4-data-model)
5. [API Contract](#5-api-contract)
6. [Caching Design](#6-caching-design)
7. [Event Architecture](#7-event-architecture)
8. [Key Flows](#8-key-flows)
9. [Concurrency, Consistency, and Failure Handling](#9-concurrency-consistency-and-failure-handling)
10. [Security](#10-security)
11. [Observability](#11-observability)
12. [Configuration](#12-configuration)
13. [Deployment and Scaling](#13-deployment-and-scaling)
14. [Testing Strategy](#14-testing-strategy)
15. [GDPR, Data Lifecycle, and Compliance](#15-gdpr-data-lifecycle-and-compliance)
16. [Open Questions and Sign-off Register](#16-open-questions-and-sign-off-register)
17. [Appendix — Error Taxonomy](#17-appendix--error-taxonomy)
18. [Integration Details](#18-integration-details)
19. [Migration Strategy](#19-migration-strategy)
20. [Operational Considerations](#20-operational-considerations)
21. [Performance and Capacity](#21-performance-and-capacity)

---

## 1. Document Overview

This document is the low-level design for the **Usage & Metering Service** (`commercial-usage-metering`), the third service of the Commercial domain (HLD §5.3). It answers the domain's third question: **how much has the tenant consumed against what it is entitled to?** It is the system of record for consumption. It turns Entitlements' API and model-tier numbers into enforcement-point configuration, and it checks the token ceiling that Entitlements publishes (ENT-D13, UM-OQ-1).

The service **does not enforce**. The Model Gateway (Envoy AI Gateway, AI team) counts tokens and refuses calls at the limit; the ingress Envoy does the same for API requests (HLD §6.5, §8.6.3). Usage & Metering:

1. **ingests** a per-call usage record from the AI team's usage feed and API request counts from the ingress rate-limit counters;
2. **totals** them per tenant per quota period (the UTC calendar month, CD-12);
3. **evaluates** the totals against the effective limits and emits `TenantQuotaWarning` (80 %), `TenantQuotaExceeded` (100 %) and, once the enforcement points admit calls again, `TenantQuotaRestored`;
4. **renders** each tenant's API budget, API rate and `model_tier` into the enforcement points and records what each has acknowledged. It **checks** the Gateway token ceiling that Entitlements writes (ENT-D13) against the value it expects and alerts on any difference. It never writes that ceiling;
5. **closes** every tenant's period at 00:00 UTC on the 1st, reports the period's token add-on consumption to Entitlements, emits `UsagePeriodClosed` for Billing, and opens the next period;
6. serves the **usage API** (tenant admin UI, mesh callers, operators), runs **reconciliation** against the model provider's invoice, and records **metering corrections**.

It is **off the authentication and request hot path** (HLD §3.1, §4.1). An outage delays bookkeeping, limit changes and quota events; it never lets a tenant past its quota (HLD §8.6.3). It makes **no IAM calls** and is not admitted to IAM (HLD §5, CD-19).

**What this document does not own.** The effective limits and the add-on balance (Entitlements); the price, the subscription and add-on sales (Billing); the usage feed's production, schema and delivery (AI team, CD-11); token counting and the hard stop (Model Gateway); the ingress rate-limit service (Platform edge); notification delivery (Notification). Where this LLD and the HLD disagree, the HLD is authoritative and the difference is listed in §1.3.

### 1.1 Relationship to the HLD

| HLD section | What it specifies for Usage & Metering | Where this LLD implements it |
|---|---|---|
| §1, §4.1 | Third question; one owner per fact; re-read don't trust; not on the hot path; hard stops, no overage | §1, §2, §3.4 |
| §2.3 | Consumption, quota period (UTC calendar month), limit rendering, enforcement point | §2, §4.2 |
| §3.4 | Limit change at both enforcement points ≤ 60 s; ingest at-least-once idempotent on `call_id`; rollover ≤ 1 h ("confirm in the Usage & Metering LLD") | §11.1 (confirmed), §8.4, §8.6 |
| §4.2, §4.3 | Consumption path; limit path from `TenantEntitlementsChanged` | §8.1–§8.6 |
| §5, §5.3 | Namespace, ServiceAccount, responsibilities, no IAM calls | §2, §3, §10, §13 |
| §6.5 | Enforcement model; token and API quotas enforced elsewhere | §2.3 |
| §6.6 | View plan, limits and usage: owner, admin, operator; run reconciliation: operator | §5.2 |
| §7.1, §7.2, §7.4 | `usage` database, tables, RLS, cross-tenant jobs under `platform_tenant`; raw events carry no content or user id | §4 |
| §8.6, §8.6.1 | Quota lifecycle, hard stop, `TenantQuotaRestored` only after acknowledgement | §8.3, §8.4 |
| §8.6.2 | Token add-ons: combined limit, drawdown formula, FIFO in Entitlements, mid-month expiry, trial packs | §8.5, §8.6, §8.7 |
| §8.6.3 | Outage behaviour and recovery | §8.10, §9 |
| §8.7 | Monthly rollover: close, drawdown, `UsagePeriodClosed`, open, render, restore after acknowledgement; conversion exception | §8.6, §8.8 |
| §8.8, §8.9 | Lapse, suspension, reactivation, purge | §8.9 |
| §9.1–§9.5 | Topics, queues, envelope, Glue, outbox, inbox, event catalog | §7 |
| §10.2, §10.3 | Gateway: configuration rewrite (CD-58), allow-list by `model_tier`, usage fields, calendar window; Envoy rate limits. **For the token limit, CD-58 is superseded by ENT-D13 (UM-OQ-1; HLD v0.73 CD-62)** | §8.4, §8.4.1, §18.2, §18.3 |
| §11 | Network admission, secrets, operator endpoints, AL-5 through `platform-audit` | §10 |
| §12 | Tracing, metric names, logging, alerts | §11 |
| §13 | RTO 30 min / RPO 5 min; period totals are financial records kept indefinitely (CD-14) | §15, §20 |
| §14, §15 | Sizing, EKS topology, adapters, CI | §13, §14, §21 |
| §17.2 | P-5 Usage & Metering (trial drawdown, base and add-on apart), E-7 / P-6, ENT-D11 metering corrections, AL-5 admission, CD-57 feed | §16 |

### 1.2 Inputs used

| Source | Used for |
|---|---|
| Commercial HLD v0.71 | All requirements and decisions |
| Entitlements LLD 1.29 and the Entitlements code on `main` (`internal/adapter/inbound/http/router.go`, `dto.go`, `internal/core/service/addon.go`, `cmd/reconciler/jobs/quota_reset.go`, `addon_expiry.go`, `internal/adapter/outbound/valkey/cache.go`, `api/asyncapi.yaml`, `internal/adapter/outbound/eventbus/schemas/tenant_entitlements_changed.json`) | ENT-I1 read contract as built, ENT-I3 drawdown as built, `TenantEntitlementsChanged` payload, ENT-D8, ENT-D9/D11/D12, ENT-D13 Valkey keys, internal-route admission |
| Billing LLD rev 0.78, `billing-open-items.md` | `UsagePeriodClosed` consumer (`usage-billing-q`, `usage_period_records`), BL-OQ-24, BL-OQ-31 (b), BL-OQ-32, purchase "activating" (FE-10), `CommercialPurchaseNotActive` alert |
| `commercial-cross-team-action-list.md` §10 | UM-a, UM-b |
| `commercial-handoff-open-items-trial-addons.md`, `entitlements-reply-to-open-items-trial-addons.md`, `billing-reply-to-entitlements-open-items-trial-addons.md` | UM-1 to UM-5, EN-4, PF-2 (E-7) |
| `entitlements-reply-to-hld-v068-confirmations.md` | E-7 analysis (counters at conversion) |
| Entitlements and Billing repositories | Platform library versions (`platform-gincommon/v2` v2.7.0, `platform-events/v2` v2.3.0, `platform-pgcommon/v2` v2.0.2, `platform-audit` v0.1.2, Go 1.26.11), package conventions, Helm and CI patterns |

### 1.3 Differences found while writing this LLD

These are differences between the HLD, the sibling LLDs and the code that change what this service must do. Each is carried into §16.

| # | Difference | Effect on this service | Position taken here |
|---|---|---|---|
| **D-1** | **Two writers for the Gateway token limit.** HLD §10.2 (CD-58) says Usage & Metering writes per-tenant limits into the rate-limit service configuration. Entitlements ENT-D13 (decided with the AI team 18 Nov 2026, not in the HLD) has Entitlements write `quota:tenant:{id}:llm_token_quota_monthly` to Valkey on every recompute, and the Rate Limit Service enforce by atomic `INCR` of `quota:usage:{id}:llm_token_quota_monthly:{YYYY-MM}`; Entitlements' monthly `quota-reset` job deletes the previous month's counters | Unclear which number the Gateway enforces, who must acknowledge, and whether a mid-period add-on settlement (§8.7) is reflected — Entitlements' ceiling is `base + remaining balance`, which **drops below the month's usage** after an in-period drawdown because the counter keeps the settled tokens | **Resolved (UM-OQ-1, rev 0.2): ENT-D13.** Entitlements is the only writer of the ceiling. The Rate Limit Service is the only writer of the counter and enforces `usage ≤ ceiling`. Entitlements adds the period's settled add-on tokens back (`ceiling = V + Sc`, §8.5) and resets at rollover and conversion. Usage & Metering's `gateway_tokens` target is a read-back check (§8.4.1). It still renders `gateway_model_tier` and `ingress_api` through `LimitRenderer` (§18.2). A missing ceiling is fail-closed (§18.2.1) |
| **D-11** | **The as-built ceiling write deletes the key for an unlimited tenant.** `SetQuotaCeiling(…, nil)` runs `DEL` (`valkey/cache.go`), and `RefreshQuotaCeiling` does nothing for `nil`. The ceiling is also written best-effort (CACHE-1) with a 32-day TTL. The as-built value is ENT-I1 `value` (`base + balance`), without `+ S` | Under the fail-closed rule (§18.2.1), every tenant with an unlimited token quota would be refused `ENTITLEMENT_UNAVAILABLE`. After a mid-period settlement the ceiling would sit `S` below the entitlement | Entitlements must write an explicit unlimited sentinel instead of deleting the key, and must publish `V + Sc`. Both must be in place before the Rate Limit Service turns on fail-closed (UM-OQ-14, UM-OQ-15). **Resolved in Entitlements rev 0.4** (#16, merged, not yet released; LLD 1.31 ENT-D13a–c): the sentinel `unlimited` is written and refreshed, never deleted except at offboarding; the ceiling is `V + Sc`; writes are retried 3 times and failures alert (`CommercialEntitlementsQuotaCeilingWriteFailing`) |
| **D-2** | **ENT-I3 as built differs from the HLD and the Entitlements LLD.** Documents: `POST /api/v1/internal/tenants/:id/quota-addons/drawdowns {period_start: date, tokens_drawn}`, idempotent per tenant and period. Code: `POST /api/v1/internal/tenants/:id/entitlements/drawdown {limit_key, tokens_consumed (> 0), period_start (RFC 3339), request_id (UUID)}`, `201`, idempotent on `request_id` only, several drawdowns per period allowed | The month close and the mid-period settlement must send a deterministic `request_id`, never send zero, and expect `201` | Built to the code (§18.1.2). Entitlements to correct its LLD (UM-OQ-2) |
| **D-3** | **ENT-I1 does not return the add-on balance.** As built each limit is `{value}` only; `value` of `llm_token_quota_monthly` already includes the balance (Entitlements LLD §4.6 as-built note). The fifth key is `tender_limit`, not `concurrent_tender_limit` | Usage & Metering cannot split the plan quota from the add-on balance, so it cannot compute `addon_consumed` (HLD §8.6.2, P-5 UM row, EN-4) | **UM-5 confirmed here:** `limits.llm_token_quota_monthly.addon_balance`, integer ≥ 0, included in `value`, omitted means 0 (§18.1.1). Add-on drawdown is gated on it (`FEATURE_ADDON_DRAWDOWN`, §12). **Built rev 0.3** (Entitlements #20, LLD 1.34, merged): same shape; stored with the snapshot so it always has the same `version` as `value`; a balance-only change still bumps the version and lists `llm_token_quota_monthly` in `changed_keys`. OpenAPI declares `minimum: 0` |
| **D-4** | **Entitlements admits internal callers by the presence of `x-service-token`** (any non-empty value) or Billing's mTLS principal (`internalServiceRequired`, `middleware.go`). The Entitlements LLD says ENT-I3 is admitted only for `commercial-usage-metering` | ENT-I3 is a write; any in-mesh caller that sends the header could record a drawdown | Usage & Metering calls with its mTLS identity and, until Entitlements checks the principal as it does Billing's (B-2), also sends `x-service-token` from OpenBao. Entitlements to admit ENT-I3 by principal `cluster.local/ns/commercial/sa/commercial-usage-metering` (UM-OQ-3). **Resolved rev 0.3** (Entitlements #17): in staging and prod an Istio DENY policy and the app admit only this principal to ENT-I3, and admit it to the other internal routes without a token. This service runs with an Istio sidecar under ServiceAccount `commercial-usage-metering` from its first staging deploy and sends `x-service-token` in dev only |
| **D-5** | **Names of the Entitlements topic and Usage & Metering's queue disagree.** HLD: topic `entitlement-events`, queue `entitlement-usage-q`. Entitlements LLD §7.1.2: queue `entitlements-usage-q`. Entitlements AsyncAPI: SNS `iam-entitlements-events`. Entitlements LLD §7.1.1: Glue registry `commercial-entitlements-events` | Usage & Metering creates the queue and its subscription (HLD §9.2) | Queue `entitlement-usage-q` (HLD). The topic ARN is configuration (`ENTITLEMENT_EVENTS_TOPIC_ARN`). One name to be fixed by the Commercial TL (UM-OQ-4). **Resolved rev 0.5:** the Commercial TL decided topic `entitlement-events` and queue `entitlement-usage-q`. Entitlements applied the names in #26 (LLD 1.40); the Glue registry keeps its name `commercial-entitlements-events` |
| **D-6** | **ENT-D8 deferred pack expiry is not built.** `cmd/reconciler/jobs/addon_expiry.go` expires a due pack and zeroes it without the final usage reconciliation | A pack expiring mid-month loses the tokens used from it since the last settlement from the drawdown record; they surface as a shortfall or are never recorded | §8.7 defines the settlement Entitlements' expiry job must call (UM-I2). Until Entitlements calls it, mid-month expiry is reconciled at the month close only (UM-OQ-5). **Built by Entitlements rev 0.3** (#19, behind `FEATURE_ADDON_EXPIRY_SETTLEMENT`, off). Entitlements turns it on when this service confirms, for each environment, that UM-I2 is served with `FEATURE_ADDON_DRAWDOWN` on |
| **D-7** | **Ingress API request counts have no decided source** (HLD §10.3: "decided with the Gateway feed (CD-11)"). Entitlements' `quota-reset` clears `quota:usage:*:api_request_budget_monthly:{YYYY-MM}` keys, implying the ENT-D13 key schema also carries API counters; the Entitlements LLD §6.1 gives these keys a TTL of "end of period + 60 s" | The month's final API total must be read before the key expires or is deleted | Phase 1 samples the counter keys read-only (§8.2, §18.3) behind an `APICountSource` port. Platform edge to confirm the counter schema; Entitlements to keep counters at least 7 days after period end and clear month M−2, not M−1 (UM-OQ-6). **Rev 0.3:** `quota-reset` clears M−2 (Entitlements #17). Entitlements sets no TTL on the counters; the Rate Limit Service creates them, so the ≥ 7-day TTL is asked of the AI team (token counters) and Platform edge (API counters). **Resolved rev 0.3 (Platform edge, 30 Nov 2026):** schema `quota:usage:{tenant_id}:api_request_budget_monthly:{YYYY-MM}` confirmed; any future change comes with a compatibility period and an adapter update, never a change in place; read-only OpenBao user issued; counters stay readable ≥ 7 days after month end; the direct Valkey read is preferred over the access-log alternative |
| **D-8** | HLD §5.3 says "consumption per tenant per **billing** period"; §8.7 is titled "Billing Period Rollover" | — | The period is the **UTC calendar month** (CD-12) everywhere in this LLD; the billing period is Billing's only |
| **D-9** | HLD §11.2: "The Model Gateway's access-log pipeline and the ingress rate-limit service are the only sources admitted to Usage & Metering's ingest" | The feed is trace spans through a collector and an SNS/SQS topic (CD-57, §10.2), not the access log | Ingest admits only the AI team's usage topic (SQS queue policy on its ARN) and the API counter source (§10.2) |
| **D-10** | **Counter reset at conversion is undecided** (E-7 / P-6). HLD §5.3 and §8.7 say Usage & Metering resets the converting tenant's counters and opens a short period; Entitlements reports nothing does this and the Gateway counter key is calendar-month scoped | — | Both behaviours are specified behind `FEATURE_CONVERSION_RESET` (§8.8). The period stays the calendar month in either case; a reset opens a `conversion_split` segment (§4.2.2). **Resolved rev 0.3: Product chose Option B, reset at conversion (P-6, 30 Nov 2026).** Default `true`; `false` stays only as a rollback, and only together with Entitlements |

---

## 2. Service Responsibilities and Boundaries

### 2.1 In scope

- **Ingest** the per-call usage record from the AI team's usage feed (CD-11, CD-57), at least once, deduplicated on `call_id`, with the fields of HLD §10.2. Accept unseen `capability` values as text.
- **Sample** API request counts from the ingress rate-limit counters (D-7).
- **Total** consumption per tenant, per resource (`llm_tokens`, `api_requests`), per quota period, split by `payer`. `payer = platform` is recorded and **never** counts against the tenant (CD-40).
- **Evaluate** quotas and emit `TenantQuotaWarning` (80 %), `TenantQuotaExceeded` (100 %) and `TenantQuotaRestored` on `usage.events`.
- **Render** each tenant's `api_request_budget_monthly`, `api_rate_limit_rps` and `model_tier` into the ingress Envoy and the Model Gateway allow-list. This runs on every `TenantEntitlementsChanged` and on a periodic full resync. Record the Entitlements `version` each target has **acknowledged** (`limit_sync_state`).
- **Check** the Gateway token ceiling that Entitlements publishes (ENT-D13) against the expected `V + Sc` (§8.5) by a read-only read-back. Report mismatches as metrics and alerts (§8.4.1). **Never write** the ceiling or the consumption counter (USG-INV-12).
- **Close** every tenant's period at 00:00 UTC on the 1st: final totals, add-on drawdown to Entitlements (ENT-I3), `UsagePeriodClosed`, open the next period, render, restore.
- **Settle** add-on consumption mid-period when Entitlements expires a pack (ENT-D8, UM-I2).
- Serve the **usage API**: tenant admin UI (UM-T1), mesh callers (UM-I1), operators (UM-O1 to UM-O7).
- **Reconcile** period token totals against the model provider's invoice (Phase 1 operator-triggered).
- Record **metering corrections** whose id an Entitlements shortfall disposition can reference (ENT-D11).
- Produce the monthly **trial usage data** for the trial-cost review (UM-4, P-4A thresholds).
- React to **tenant lifecycle**: conversion, suspension, reactivation, offboarding, purge.
- Write one AL-5 `commercial.cross_tenant_job.ran` entry per cross-tenant job run under `platform_tenant` (CD-21), through `platform-audit` in outbox mode.

### 2.2 Out of scope (owned elsewhere)

| Concern | Owner |
|---|---|
| Counting tokens per call and refusing at the limit; the calendar-month counter window; the only writer of the consumption counter (`INCR`); refusing when the ceiling key is missing (fail-closed, §18.2.1) | Model Gateway and its Rate Limit Service (AI team) |
| The Gateway token ceiling: computing it (`base + remaining balance + settled add-on tokens this period + adjustments`), writing it to Valkey, rewriting it on subscription start, plan change, add-on settlement, trial conversion, renewal and correction, and resetting at period rollover and conversion (ENT-D13) | Entitlements (only writer) |
| Counting API requests and refusing at the budget or rate | Ingress Envoy and its global rate-limit service (Platform edge) |
| The usage feed: spans, collector, disk queue, SNS forwarder, schema, delivery and its monitoring | AI team (CD-11, CD-57) |
| Effective limits, overrides, trial profiles, `model_tier` per tenant, the add-on balance, FIFO pack drawdown, pack expiry, shortfall records | Entitlements |
| Plan grants (`plans`, `plan_trial_profiles`) | Catalog (never read here) |
| Prices, add-on sales, invoices | Billing (nothing is priced from usage, HLD §6.1) |
| Which models each tier may call (Model Profiles, allow-list content) | AI team (PD-LLM-1); this service renders only the tenant → tier mapping |
| Resuming quota-suspended runs | Retrieval & Generation (`usage-rag-q`) |
| Quota emails | Notification (`usage-notification-q`) |
| Tenant identity, realm lifecycle | IAM (this service makes no IAM call) |

### 2.3 Ownership splits

```
tokens counted, call refused         → Rate Limit Service (only writer of the counter, enforces)
tokens totalled, quota events, close → Usage & Metering (bookkeeping, this service)
token ceiling (base + add-ons + S)   → Entitlements (computes, only writer)   ← Usage & Metering (read-back check only)
API budget, API rate, model tier     → Entitlements (computes)   → Usage & Metering (renders)
add-on balance and FIFO packs        → Entitlements (owns)       ← Usage & Metering (reports consumption)
API requests counted, refused        → ingress Envoy + rate-limit service
API requests totalled                → Usage & Metering (samples the counters)
```

**Why the totals are not read from the Gateway counter.** The Gateway counter is an enforcement artefact keyed on the month; it holds no `payer`, `task_class`, `capability` or `call_id`, resets on its own clock, and is not kept after the month. Usage & Metering's totals are built from the per-call feed so they can be attributed, deduplicated, reconciled and kept as financial records (CD-14). The two can disagree by in-flight and late records; that difference is what the drawdown shortfall (ENT-D9) and the reconciliation measure.

---

## 3. Architecture and Package Layout

The service follows the platform Clean Architecture / Ports-and-Adapters layout used by Entitlements (HLD §15.3): `core/domain` imports nothing external, `core/port` only `core/domain`, `core/service` only those two, adapters implement ports, and `cmd/*/main.go` are the composition roots.

**One image, three Deployments and a set of CronJobs:**

| Process | Kind | Replicas | Does |
|---|---|---|---|
| `api` (`cmd/server`) | Deployment | 2 (HPA 2–4 on CPU) | HTTP routes (§5); outbox runner; `platform-audit` drainer; the `tenant-usage-q`, `membership-usage-q` and `entitlement-usage-q` consumers (low volume) |
| `ingest` (`cmd/ingest`) | Deployment | 2 (HPA 2–6 on usage-queue depth / ingest lag) | Usage-feed consumer (`gateway-usage-q`); batch insert and counter update; threshold evaluation for the tenants in the batch |
| `worker` (`cmd/worker`) | Deployment | 2, **one active** (leader election on a Postgres advisory lock) | Limit renderer and acknowledgement poller (API, model tier); token-ceiling read-back checker (§8.4.1); restore emitter; API counter sampler; periodic full resync |
| `cmd/jobs --job=<name>` | CronJobs | — | `period-close`, `period-close-catchup`, `late-usage-reclose`, `partition-maintenance`, `trial-usage-report`, `outbox-prune`, `processed-events-prune` (§13.1) |
| `cmd/migrate` | Helm hook Job | — | `golang-migrate` runner over the direct DSN |

The renderer is a single active writer so that the rendered configuration has one author and one ordering; the standby replica takes over within `LEADER_LEASE_TTL` (15 s). Temporal is not used: the month close iterates tenants with a bounded worker pool inside one job and is resumable from `usage_periods.status` (§8.6), so no new dependency is justified.

```
commercial-usage-metering-service/
├── cmd/
│   ├── server/main.go            # HTTP + low-volume consumers + outbox runner + audit drainer
│   ├── ingest/main.go            # usage-feed consumer (gateway-usage-q)
│   ├── worker/main.go            # leader-elected: renderer, ack poller, restore emitter, API sampler, resync
│   ├── jobs/
│   │   ├── main.go               # --job=<name> dispatcher (Helm CronJobs)
│   │   ├── period_close.go       # 0 0 1 * *   monthly close (§8.6)
│   │   ├── period_close_catchup.go # 5 * * * * closes any period overdue (outage recovery, §8.10)
│   │   ├── late_usage_reclose.go # 20 3 * * *  re-closes periods that received late records (§9.4)
│   │   ├── partition_maintenance.go # 0 1 * * * creates next months' partitions, drops expired (§15)
│   │   ├── trial_usage_report.go # 0 5 * * *   previous month's trial usage (UM-4, §8.13)
│   │   ├── outbox_prune.go       # 0 2 * * *
│   │   └── processed_events_prune.go # 30 2 * * *
│   └── migrate/main.go
├── internal/
│   ├── core/
│   │   ├── domain/
│   │   │   ├── usage.go          # UsageRecord, Payer, Resource enum (llm_tokens, api_requests)
│   │   │   ├── period.go         # Period{Start, End, Kind}, PeriodFor(t) — UTC calendar month
│   │   │   ├── counter.go        # UsageCounter, QuotaState (none/warned/exceeded), thresholds
│   │   │   ├── limits.go         # EffectiveLimits (from ENT-I1), RenderedLimits, AddonSplit (base, balance)
│   │   │   ├── addon.go          # AddonSettlement, addon formula (§8.5)
│   │   │   ├── render.go         # RenderTarget enum, SyncState, Ack
│   │   │   ├── events.go         # produced payloads; inbound lifecycle and entitlement events
│   │   │   ├── reconciliation.go # ReconciliationRun, Finding
│   │   │   ├── correction.go     # UsageCorrection
│   │   │   └── errors.go
│   │   ├── port/
│   │   │   ├── repositories.go   # UsageEventRepo, CounterRepo, PeriodRepo, SyncStateRepo, TenantRepo, …
│   │   │   ├── entitlements.go   # EntitlementsClient: GetEffectiveSet (ENT-I1), RecordDrawdown (ENT-I3)
│   │   │   ├── renderer.go       # LimitRenderer: Apply(batch) → applyID; Status(applyID) → acked tenants
│   │   │   ├── ceiling.go        # TokenCeilingReader: Read(tenants) → published ENT-D13 ceilings (read-only, §8.4.1)
│   │   │   ├── apicount.go       # APICountSource: Read(tenants, period) → counts
│   │   │   ├── provider_usage.go # ProviderUsageSource: invoice totals for reconciliation
│   │   │   ├── publisher.go      # EventPublisher (outbox enqueue)
│   │   │   ├── audit.go          # AuditEnqueuer (platform-audit auditoutbox)
│   │   │   ├── cache.go, tx.go, inbox.go, clock.go, leader.go
│   │   └── service/
│   │       ├── ingest_service.go       # dedupe, attribute to period, counter increments (§8.1)
│   │       ├── quota_service.go        # threshold evaluation, warning/exceeded, restore eligibility (§8.3)
│   │       ├── sync_service.go         # ENT-I1 read, desired state, render, ack, restore emission (§8.4)
│   │       ├── period_service.go       # close, drawdown, UsagePeriodClosed, open (§8.6)
│   │       ├── settlement_service.go   # mid-period add-on settlement (§8.7)
│   │       ├── lifecycle_service.go    # conversion, suspension, reactivation, purge (§8.8, §8.9)
│   │       ├── usage_query_service.go  # UM-T1, UM-I1, UM-O1 views
│   │       ├── reconciliation_service.go, correction_service.go, report_service.go
│   └── adapter/
│       ├── inbound/
│       │   ├── http/             # router, handlers, middleware (identity, role, tenant gate), dto, problem mapping
│       │   └── consumer/         # gateway_usage.go, entitlement.go, tenant.go, membership.go, dedup.go
│       └── outbound/
│           ├── postgres/         # repositories, migrations/, db.go, migrate.go, advisory-lock leader
│           ├── valkey/           # usage view cache; API counter reader and token-ceiling reader (separate read-only client, no write commands)
│           ├── entitlementsclient/ # ENT-I1, ENT-I3 (otelhttp, mTLS identity, x-service-token interim)
│           ├── ratelimitconfig/  # LimitRenderer: ingress rate-limit configuration API (API budget + rate), Gateway allow-list API
│           ├── provider/         # ProviderUsageSource: Bedrock cost/usage export (Phase 1: operator upload)
│           ├── eventbus/         # Glue codec, validating codec, schemas/ (produced + consumed)
│           ├── auditlog/         # platform-audit wiring
│           └── metrics/          # commercial_usage_metering_* (§11.2)
├── api/
│   ├── asyncapi.yaml             # produced usage.events + consumed payloads (open schemas); GET /asyncapi
│   └── openapi.yaml              # swag-generated, drift-gated
├── docs/lld/, docs/observability/, docs/runbooks/
├── deploy/helm/, deploy/messaging/  # chart; SQS queues + DLQs + subscriptions + SNS topic usage-events + Glue registry
└── test/{unit,postgres,integration,e2e}/
```

### 3.1 Shared library dependencies

```
require (
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2  v2.7.0   # RFC 9457 problems, middlewares, metrics, tracing
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2     v2.3.0   # outbox, inbox, SQS consumer, Glue codec
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2   v2.0.2   # pool, GUC binding, RunInTx, migrations
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit         v0.1.2   # AL-5, outbox mode (pkg/auditoutbox)
    github.com/redis/go-redis/v9                                       # Valkey
    github.com/jackc/pgx/v5
)
```

Go 1.26.11 (as Billing and Entitlements). `platform-schemagov` is a CI tool, not a module. No Temporal, no Stripe, no `iam-keycloakclient`.

### 3.2 Dependency rules (enforced in CI)

As Entitlements §3.2: `go-arch-lint` blocks any import of an adapter from `core`, and any `net/http`, `pgx` or `go-redis` import outside `adapter`. The `ratelimitconfig` adapter is the only code that knows the enforcement points' configuration format; services see `LimitRenderer` only.

### 3.3 Shared library integration

- **`platform-gincommon/v2`**: `DefaultMiddlewares` (recovery, request id, tracing, correlation, metrics, logging, deadline); RFC 9457 problems through `AbortWithProblem` (`errorCode` UPPER_SNAKE, `validationErrors`, `traceId`; D-5 of the Billing LLD, CD-31); `Config{ServiceName: "commercial-usage-metering", Domain: "commercial"}`; metrics on port 9090.
- **`platform-pgcommon/v2`**: `NewPool` with `GUCSetFromContext` (transaction-local `app.tenant_id`); `RunInTx` / `RunInTxWithRetryOpts` for counter updates (retry on `40001`/`40P01`); a second **`sysPool`** under the cross-tenant role `usage_system` (BYPASSRLS) used only by the ingest batch writer, the worker, the jobs and the non-tenant operator routes (§4.3); `PG_STATEMENT_TIMEOUT` 5 s (30 s for jobs).
- **`platform-events/v2`**: producer on `usage-events` with `ValidatingCodec(GlueCodec)`; consumers with `GlueDecodeCodec`, consumed-schema validation, `pkg/inbox` dedup, DLQ forwarding at receive 4. Outbox budget per HLD §9.3: poll 500 ms, batch 50, `OUTBOX_MAX_ATTEMPTS` **10**, backoff 30 s capped at 5 min (UM-b).
- **`platform-audit` v0.1.2**: `auditoutbox.Enqueuer` inside the job's final transaction; `auditoutbox.Runner` drains to AL-5. `AUDIT_LOG_BASE_URL`, `AUDIT_CALLER_DOMAIN=commercial`, `AUDIT_SOURCE_SERVICE=commercial-usage-metering`; actor `CommercialSystemActor()` (`…00c1`, Audit D-30, UM-b) for job entries; the operator (`{user, <x-user-id>}`) for UM-O4 corrections (§10.6).

### 3.4 Key invariants

| # | Invariant |
|---|---|
| USG-INV-1 | **Never enforces, never blocks.** No code path refuses a tenant's call or request. Quota events inform; they do not gate |
| USG-INV-2 | **Never computes a limit.** Every rendered number, and the expected token ceiling it checks, comes from ENT-I1 (plus the period's settled add-on tokens, §8.5). The service never reads `plans`, overrides or packs |
| USG-INV-3 | **A call counts once.** A usage record is counted only when its `(period_start, call_id)` row is inserted; the counter update and the insert are one transaction |
| USG-INV-4 | **Platform calls never count against a tenant** (`payer = platform`, CD-40). They are stored and totalled separately |
| USG-INV-5 | **Restored only when admitted.** `TenantQuotaRestored` is emitted only after every enforcement target for that resource holds a configuration under which the tenant has headroom (HLD §8.6.1). For API requests that means acknowledged. For tokens it means the ENT-D13 ceiling **read back** from Valkey is above `used` (§8.4.1) |
| USG-INV-6 | **Last written stays.** A failed render, an unreachable Entitlements or an outage never writes zero, unlimited or a default; the target keeps the last acknowledged configuration (CD-58). Only a positive decision writes a new value |
| USG-INV-7 | **Stale renders are skipped.** A desired state is never replaced by one built from a lower Entitlements `version` |
| USG-INV-8 | **Add-on consumption is reported exactly once.** Every ENT-I3 call carries a deterministic `request_id` (§8.6); the amount reported for a period never decreases and is never reported twice |
| USG-INV-9 | **Closed totals are immutable.** `period_totals` rows change only by a new revision (late records, §9.4) or an appended `usage_corrections` row; never by update in place |
| USG-INV-10 | **No content, no user.** No prompt, answer, user id or email is stored, logged or emitted. `capability` is free text limited to 64 characters |
| USG-INV-11 | **No IAM calls.** The service never calls an IAM route and never presents `commercial-system` to IAM |
| USG-INV-12 | **Never authors the token limit (ENT-D13).** The service never writes, refreshes or deletes `quota:tenant:{id}:llm_token_quota_monthly` and never writes `quota:usage:*`. A mismatch between the expected and the published ceiling produces telemetry and an alert, never a write. The rate-limit Valkey ACL makes this structural: the user holds `GET`/`MGET` only |

---

## 4. Data Model

Database `usage` on the platform RDS PostgreSQL Multi-AZ instance (HLD §7.1), behind PgBouncer (pool 20, HLD §7.1). Every tenant-scoped table has `tenant_id` as its leading key and RLS; global tables are marked.

### 4.0 Entity-relationship overview

```mermaid
erDiagram
    TENANT_METERING ||--o{ USAGE_PERIODS : "one per month (+ conversion segment)"
    USAGE_PERIODS ||--o{ USAGE_COUNTERS : "per resource"
    USAGE_PERIODS ||--o{ PERIOD_TOTALS : "per close revision"
    USAGE_PERIODS ||--o{ ADDON_SETTLEMENTS : "ENT-I3 calls"
    USAGE_PERIODS ||--o{ USAGE_EVENTS : "partition by period_start"
    TENANT_METERING ||--o{ LIMIT_SYNC_STATE : "per render target"
    USAGE_COUNTERS ||--o{ QUOTA_EVENT_LOG : "warning/exceeded/restored"
    USAGE_PERIODS ||--o{ USAGE_CORRECTIONS : "metering corrections"
    RECONCILIATION_RUNS ||--o{ RECONCILIATION_FINDINGS : "per tenant/day"
    RENDER_APPLIES ||--o{ LIMIT_SYNC_STATE : "acknowledged by"
```

### 4.1 Roles, extensions and enums

```sql
-- Roles (created by platform IaC; the migration only grants)
--   usage_app     : tenant-scoped API work; no BYPASSRLS
--   usage_system  : ingest batches, worker, jobs, non-tenant operator routes; BYPASSRLS (sysPool)
--   usage_migrate : DDL only

CREATE TYPE usage_resource   AS ENUM ('llm_tokens', 'api_requests');
CREATE TYPE usage_payer      AS ENUM ('tenant', 'platform');
CREATE TYPE period_kind      AS ENUM ('monthly', 'conversion_split');
CREATE TYPE period_status    AS ENUM ('open', 'closing', 'closed');
CREATE TYPE quota_state      AS ENUM ('none', 'warned', 'exceeded');
CREATE TYPE render_target    AS ENUM ('gateway_tokens', 'gateway_model_tier', 'ingress_api');  -- gateway_tokens: read-back check only (§8.4.1)
CREATE TYPE metering_state   AS ENUM ('active', 'suspended', 'offboarded');
```

### 4.2 Tables

#### 4.2.1 `tenant_metering`

The service's local view of each tenant it meters. Created on the first usage record, the first `TenantEntitlementsChanged` or the first lifecycle event, whichever comes first.

```sql
CREATE TABLE tenant_metering (
  tenant_id              uuid PRIMARY KEY,
  state                  metering_state NOT NULL DEFAULT 'active',
  entitlement_version    bigint NOT NULL DEFAULT 0,      -- last ENT-I1 version read
  plan_code              text,                           -- from ENT-I1, for labels and reports only
  is_trial               boolean NOT NULL DEFAULT false, -- ENT-I1 trial_profile present
  trial_profile          text,
  model_tier             text,
  effective_limits       jsonb,                          -- last ENT-I1 limits object, verbatim
  addon_balance          bigint NOT NULL DEFAULT 0,      -- ENT-I1 addon_balance (D-3); 0 when absent
  converted_at           timestamptz,
  last_lifecycle_time    timestamptz,                    -- envelope time of last lifecycle event applied
  record_version         bigint NOT NULL DEFAULT 1,
  created_at             timestamptz NOT NULL DEFAULT now(),
  updated_at             timestamptz NOT NULL DEFAULT now()
);
```

| # | Invariant |
|---|---|
| TM-1 | `entitlement_version` only increases (USG-INV-7); an ENT-I1 read with a lower `version` is discarded |
| TM-2 | `state = 'offboarded'` is terminal; a later event never moves it back |
| TM-3 | Deleted only by the purge (§8.9) |

#### 4.2.2 `usage_periods`

One row per tenant per quota period. The period is the UTC calendar month (CD-12). A `conversion_split` row exists only when the conversion reset is enabled (§8.8): it covers the conversion moment to the end of the month, and the preceding `monthly` row is closed early.

```sql
CREATE TABLE usage_periods (
  tenant_id        uuid NOT NULL,
  period_start     timestamptz NOT NULL,     -- 1st 00:00 UTC, or the conversion moment
  period_end       timestamptz NOT NULL,     -- exclusive; next 1st 00:00 UTC
  month            date NOT NULL,            -- first day of the calendar month (partition and report key)
  kind             period_kind NOT NULL DEFAULT 'monthly',
  status           period_status NOT NULL DEFAULT 'open',
  close_revision   int NOT NULL DEFAULT 0,   -- 0 = not closed; 1 = first close; >1 = re-close (§9.4)
  closed_at        timestamptz,
  close_run_id     uuid,
  record_version   bigint NOT NULL DEFAULT 1,
  PRIMARY KEY (tenant_id, period_start),
  CHECK (period_end > period_start)
);
CREATE INDEX idx_periods_open ON usage_periods (period_end) WHERE status <> 'closed';
```

| # | Invariant |
|---|---|
| UP-1 | At most one `open` row per tenant; periods of a tenant never overlap |
| UP-2 | `period_end` of a `monthly` row is always the next 1st 00:00 UTC; a conversion split closes it early at the conversion moment |
| UP-3 | `open → closing → closed`; `closing` is resumable (§8.6 step 3) |

#### 4.2.3 `usage_events` (partitioned)

Raw per-call records from the usage feed. No content and no user identifier (HLD §7.4, USG-INV-10).

```sql
CREATE TABLE usage_events (
  month           date NOT NULL,               -- partition key: calendar month of occurred_at (UTC)
  call_id         uuid NOT NULL,               -- x-request-id, UUID v4 per Gateway call
  tenant_id       uuid NOT NULL,
  period_start    timestamptz NOT NULL,        -- period the record was counted in
  payer           usage_payer NOT NULL,
  task_class      text NOT NULL,               -- from model_profile via the AI team's mapping
  model_profile   text NOT NULL,               -- virtual model name
  backend         text NOT NULL,               -- real backend model
  capability      varchar(64),                 -- free text (x-capability); NULL when absent
  correlation_id  text,
  residency       text,
  tokens_in       bigint NOT NULL CHECK (tokens_in >= 0),
  tokens_out      bigint NOT NULL CHECK (tokens_out >= 0),
  occurred_at     timestamptz NOT NULL,        -- span timestamp (response end)
  ingested_at     timestamptz NOT NULL DEFAULT now(),
  late            boolean NOT NULL DEFAULT false, -- arrived after its period closed (§9.4)
  PRIMARY KEY (month, call_id)
) PARTITION BY RANGE (month);
CREATE INDEX idx_usage_events_tenant ON usage_events (tenant_id, occurred_at);
```

| # | Invariant |
|---|---|
| UE-1 | `(month, call_id)` unique: the dedupe key. `month` is derived from `occurred_at`, which is stable for a `call_id`, so a redelivered record always hits the same partition |
| UE-2 | Insert-only. Never updated; deleted only by partition drop (retention) or the tenant purge |
| UE-3 | Partitions are created three months ahead by `partition-maintenance`; a record for a month with no partition goes to the `usage_events_default` partition and raises `UsageMeteringPartitionMissing` |

#### 4.2.4 `usage_counters`

Running totals per tenant, period and resource, plus the quota evaluation state. Updated in the same transaction as the `usage_events` insert (tokens) or the API sample (requests).

```sql
CREATE TABLE usage_counters (
  tenant_id            uuid NOT NULL,
  period_start         timestamptz NOT NULL,
  resource             usage_resource NOT NULL,
  used_tenant          bigint NOT NULL DEFAULT 0 CHECK (used_tenant >= 0),   -- counts against quota
  used_platform        bigint NOT NULL DEFAULT 0 CHECK (used_platform >= 0), -- payer=platform, never counted
  calls                bigint NOT NULL DEFAULT 0,
  evaluated_limit      bigint,             -- limit the state was last evaluated against; NULL = unlimited
  state                quota_state NOT NULL DEFAULT 'none',
  restore_pending      boolean NOT NULL DEFAULT false,  -- exceeded, and headroom is now available (§8.4)
  restore_cause        text,               -- window_reset | limit_raised
  last_sampled_at      timestamptz,        -- api_requests only
  updated_at           timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, period_start, resource),
  FOREIGN KEY (tenant_id, period_start) REFERENCES usage_periods ON DELETE CASCADE
);
CREATE INDEX idx_counters_restore ON usage_counters (tenant_id) WHERE restore_pending;
```

For `llm_tokens`, `used_tenant = Σ(tokens_in + tokens_out)` of `payer = tenant` records. For `api_requests`, `used_tenant` is the last sampled counter value (a gauge, not an increment, §8.2).

#### 4.2.5 `period_totals`

The financial record of a closed period (CD-14: kept indefinitely; survives the tenant purge). One row per close revision.

```sql
CREATE TABLE period_totals (
  tenant_id            uuid NOT NULL,
  period_start         timestamptz NOT NULL,
  revision             int NOT NULL,                -- 1 = first close; +1 per re-close (§9.4)
  period_end           timestamptz NOT NULL,
  kind                 period_kind NOT NULL,
  plan_code            text,
  is_trial             boolean NOT NULL,
  tokens_total         bigint NOT NULL,             -- payer=tenant, after corrections
  tokens_platform      bigint NOT NULL,             -- payer=platform
  api_requests_total   bigint NOT NULL,
  base_token_quota     bigint,                      -- plan/override/trial base at close; NULL = unlimited
  addon_capacity       bigint NOT NULL,             -- balance at close + settled this period (§8.5)
  addon_consumed       bigint NOT NULL,             -- total add-on tokens used in the period
  addon_settled_mid    bigint NOT NULL,             -- part settled before close (§8.7)
  limits               jsonb NOT NULL,              -- limits that applied at close (§7.2.4)
  entitlement_version  bigint NOT NULL,
  corrections_total    bigint NOT NULL DEFAULT 0,   -- Σ usage_corrections applied (tokens)
  ingest_complete      boolean NOT NULL,            -- watermark reached before close (§8.6 step 2)
  close_run_id         uuid NOT NULL,
  closed_at            timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, period_start, revision)
);
```

| # | Invariant |
|---|---|
| PT-1 | Insert-only (USG-INV-9). The latest revision is the current value; Billing receives each revision (§7.2.4) |
| PT-2 | `addon_consumed ≤ addon_capacity`; `addon_consumed ≥ addon_settled_mid` |
| PT-3 | Not deleted by the purge (§15.2) |

#### 4.2.6 `addon_settlements`

Outbound ENT-I3 calls, so each amount is reported exactly once (USG-INV-8) and the cumulative settled amount per period is known (§8.5).

```sql
CREATE TABLE addon_settlements (
  tenant_id        uuid NOT NULL,
  period_start     timestamptz NOT NULL,
  seq              int NOT NULL,              -- 1, 2, … per period
  kind             text NOT NULL CHECK (kind IN ('pack_expiry','period_close','late_reclose')),
  request_id       uuid NOT NULL UNIQUE,      -- UUID v5 (§8.6 step 5); ENT-I3 idempotency key
  tokens_reported  bigint NOT NULL CHECK (tokens_reported > 0),
  tokens_covered   bigint CHECK (tokens_covered >= 0),  -- ENT-I3 201 `tokens_consumed` (covered); < reported on a shortfall (ENT-D9)
  status           text NOT NULL CHECK (status IN ('pending','recorded','failed')) DEFAULT 'pending',
  response         jsonb,                     -- ENT-I3 201 body (drawdown id)
  attempts         int NOT NULL DEFAULT 0,
  last_error       text,
  created_at       timestamptz NOT NULL DEFAULT now(),
  recorded_at      timestamptz,
  PRIMARY KEY (tenant_id, period_start, seq)
);
```

A `pending` row is written **before** the call, in the same transaction that computes the amount; the call is retried with the same `request_id` until `recorded`. `failed` is set only for a non-retryable `4xx` (`400`, `401`, `403`, `404`, `405`; never `409`, §18.1.2) and raises `UsageMeteringAddonSettlementFailed`.

#### 4.2.7 `limit_sync_state` and `render_applies`

```sql
CREATE TABLE limit_sync_state (
  tenant_id            uuid NOT NULL,
  target               render_target NOT NULL,
  desired_version      bigint NOT NULL,         -- ENT-I1 version the desired value was built from
  desired_value        jsonb NOT NULL,          -- {"limit": n|null} | {"rps": n, "budget": n|null} | {"tier": "standard"}
  desired_hash         bytea NOT NULL,
  desired_at           timestamptz NOT NULL,
  applied_apply_id     uuid,                    -- render_applies row that carried it
  acked_version        bigint,                  -- version the target has confirmed active (gateway_tokens: read back equal)
  acked_hash           bytea,
  acked_at             timestamptz,
  observed_value       jsonb,                   -- gateway_tokens only: last ceiling read back ({"limit": n|null} | {"missing": true})
  observed_at          timestamptz,
  mismatch_since       timestamptz,             -- gateway_tokens only: first read-back ≠ desired, cleared on match (§8.4.1)
  frozen               boolean NOT NULL DEFAULT false,  -- suspended tenant: not re-rendered (§8.9)
  attempts             int NOT NULL DEFAULT 0,
  last_error           text,
  PRIMARY KEY (tenant_id, target)
);
CREATE INDEX idx_sync_pending ON limit_sync_state (desired_at) WHERE acked_hash IS DISTINCT FROM desired_hash;

-- Global (no RLS): one row per batch written to an enforcement point.
CREATE TABLE render_applies (
  apply_id         uuid PRIMARY KEY,
  target           render_target NOT NULL,
  tenant_count     int NOT NULL,
  remote_revision  text,                         -- revision id returned by the configuration API
  status           text NOT NULL CHECK (status IN ('submitted','acknowledged','failed','superseded')),
  submitted_at     timestamptz NOT NULL DEFAULT now(),
  acknowledged_at  timestamptz,
  error            text
);
```

`limit_sync_state` is what HLD §7.4 calls the version "last rendered into each enforcement point, which is how limit freshness is measured": drift = `desired_version − acked_version` (`commercial_usage_metering_limit_version_drift`).

**`gateway_tokens` is a check target (ENT-D13, UM-OQ-1).** Its `desired_value` is the expected ceiling `{"limit": V + Sc}`. It never gets a `render_applies` row (`applied_apply_id` stays null). `acked_*` is set when the ceiling read back from Valkey equals `desired_value`. The enum value keeps its name so the drift metric, UM-O1 and UM-O7 work the same way for every target.

#### 4.2.8 `quota_event_log`

```sql
CREATE TABLE quota_event_log (
  tenant_id      uuid NOT NULL,
  period_start   timestamptz NOT NULL,
  resource       usage_resource NOT NULL,
  event_type     text NOT NULL CHECK (event_type IN ('TenantQuotaWarning','TenantQuotaExceeded','TenantQuotaRestored')),
  limit_value    bigint NOT NULL,
  used           bigint NOT NULL,
  cause          text,                           -- restored only
  event_id       uuid NOT NULL,                  -- outbox envelope id
  created_at     timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, period_start, resource, event_type, limit_value)
);
```

The primary key makes each event at most once per tenant, period, resource and limit: a raised limit re-arms the thresholds (§8.3) without repeating an event for the same limit.

#### 4.2.9 `usage_corrections`

Metering corrections (ENT-D11 `metering_correction`). Append-only; the `correction_id` is what an Entitlements shortfall's `disposition_ref` points to.

```sql
CREATE TABLE usage_corrections (
  correction_id    uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL,
  period_start     timestamptz NOT NULL,
  resource         usage_resource NOT NULL,
  delta            bigint NOT NULL CHECK (delta <> 0),  -- signed; never takes the total below zero
  reason           text NOT NULL,
  shortfall_ref    uuid,                                -- Entitlements quota_addon_shortfalls.id, when linked
  reconciliation_finding_id uuid,
  operator_id      uuid NOT NULL,
  applied_revision int,                                 -- period_totals revision that includes it
  created_at       timestamptz NOT NULL DEFAULT now()
);
```

#### 4.2.10 `reconciliation_runs`, `reconciliation_findings` (global, no RLS)

```sql
CREATE TABLE reconciliation_runs (
  run_id          uuid PRIMARY KEY,
  month           date NOT NULL,
  provider        text NOT NULL,                  -- 'bedrock'
  source_ref      text NOT NULL,                  -- uploaded export object key / report id
  source_kind     text NOT NULL CHECK (source_kind IN ('cur','manual')),  -- Finance: CUR authoritative, manual only as contingency
  status          text NOT NULL CHECK (status IN ('running','completed','failed')),
  ingested_tokens bigint, provider_tokens bigint, delta_tokens bigint, delta_pct numeric(7,4),
  requested_by    uuid NOT NULL,
  reason          text NOT NULL,
  started_at      timestamptz NOT NULL DEFAULT now(),
  completed_at    timestamptz,
  UNIQUE (month, provider, source_ref)
);
CREATE TABLE reconciliation_findings (
  finding_id      uuid PRIMARY KEY,
  run_id          uuid NOT NULL REFERENCES reconciliation_runs,
  dimension       text NOT NULL,                  -- 'backend' | 'backend_day' | 'unmapped_model'
  key             text NOT NULL,                  -- e.g. 'claude-sonnet/2026-11-14'
  ingested_tokens bigint NOT NULL, provider_tokens bigint NOT NULL, delta_tokens bigint NOT NULL,
  over_threshold  boolean NOT NULL
);
```

The provider bills per model and day, not per tenant, so reconciliation compares totals by `backend` and day (all payers); a finding is never attributed to a tenant automatically (§8.11).

#### 4.2.11 `trial_usage_reports` (global, no RLS)

```sql
CREATE TABLE trial_usage_reports (
  month          date PRIMARY KEY,
  generated_at   timestamptz NOT NULL DEFAULT now(),
  rows           jsonb NOT NULL,        -- per trial tenant (§8.13)
  thresholds     jsonb NOT NULL,        -- P-4A metrics computed for the month
  job_run_id     uuid NOT NULL
);
```

#### 4.2.12 Platform tables

`outbox_events`, `processed_events` (`platform-events/v2`) and `pending_audit_entries` (`platform-audit` outbox schema), with the libraries' DDL, RLS and grants.

#### 4.2.13 `idempotency_records`, `purged_tenants`

```sql
CREATE TABLE idempotency_records (            -- mutating internal and operator routes (§5.1)
  key            text PRIMARY KEY,            -- "<route id>:<Idempotency-Key>"
  request_hash   bytea NOT NULL,
  status_code    int NOT NULL,
  response       jsonb NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now()   -- pruned after 24 h
);

CREATE TABLE purged_tenants (                 -- global; tombstones written by the purge (§15.2)
  tenant_id      uuid PRIMARY KEY,
  purged_at      timestamptz NOT NULL DEFAULT now()
);
```

### 4.3 Row-Level Security

`tenant_metering`, `usage_periods`, `usage_events`, `usage_counters`, `period_totals`, `addon_settlements`, `limit_sync_state`, `quota_event_log` and `usage_corrections` have `ENABLE` and `FORCE ROW LEVEL SECURITY` with `USING (tenant_id = current_setting('app.tenant_id')::uuid)`. `usage_app` binds the GUC from `x-tenant-id` (tenant routes) or the path `:id` (internal and operator tenant routes, where the identity middleware has checked `x-tenant-id == :id`). Ingest batches, the worker and the jobs run on `sysPool` (`usage_system`), because they span tenants (HLD §7.2); each writes one `platform_tenant` AL-5 entry per run (§10.6), not per tenant. Non-tenant operator routes (reconciliation, reports) carry the nil UUID and run under `usage_system`; the nil UUID is never bound as a tenant (HLD §11.4).

### 4.4 Migrations

| # | Migration | Content |
|---|---|---|
| `000001` | `initial_schema` | Enums, all tables of §4.2, RLS policies, grants; `usage_events` partitions for the current month and the next three, plus `usage_events_default` |
| `000002` | `platform_tables` | `outbox_events`, `processed_events`, `pending_audit_entries` from the library schemas |

Backward-compatible two-release migrations only (HLD §15.5); `golang-migrate` as a Helm pre-install / pre-upgrade Job over the direct DSN.

### 4.5 Data ownership summary

| Data | Owner | Kept after purge |
|---|---|---|
| `usage_events` | This service (raw) | No (§15.2) |
| `usage_counters`, `usage_periods`, `limit_sync_state`, `quota_event_log`, `tenant_metering` | This service (operational) | No |
| `period_totals`, `addon_settlements`, `usage_corrections` | This service (financial records, CD-14) | **Yes** |
| `reconciliation_*`, `trial_usage_reports` | This service (global) | Yes |
| Effective limits, add-on balance | Entitlements (cached in `tenant_metering`, never a source) | — |

---

## 5. API Contract

### 5.1 Conventions

- Three prefixes (HLD §3.3): `/api/v1/tenants/*` through the ingress, `/api/v1/internal/*` mesh-only, `/api/v1/operator/*` `platform_operator` only.
- JSON, snake_case. Errors are RFC 9457 problem details from `platform-gincommon/v2` (`application/problem+json`, `errorCode` UPPER_SNAKE, `validationErrors`, `traceId`), as Billing and Entitlements.
- Mutating internal and operator routes require `Idempotency-Key`; replays within 24 h return the stored response (`idempotency_records`, same shape as Billing §4.2.19). A caller that wants a fresh result must send a new key (UM-I2 retries, §8.7).
- Token counts are integers; `null` means unlimited. Times are RFC 3339 UTC. A `month` parameter is `YYYY-MM`.
- `Cache-Control: no-store` on every response.

### 5.2 Authorization per route

| Route group | Admitted caller | Check in the handler |
|---|---|---|
| `GET /api/v1/tenants/:id/usage` | Ingress (gateway `HTTPRoute`) | `x-tenant-roles` contains `tenant_owner` or `tenant_admin`; `x-tenant-id == :id` (HLD §6.6) |
| `GET /api/v1/internal/tenants/:id/usage` | mTLS principals in `INTERNAL_READ_PRINCIPALS` (default: `cluster.local/ns/commercial/sa/commercial-entitlements`, `cluster.local/ns/billing/sa/commercial-billing`) | Principal from the last `X-Forwarded-Client-Cert` element (as Entitlements B-2) |
| `POST /api/v1/internal/tenants/:id/usage/addon-settlements` | `cluster.local/ns/commercial/sa/commercial-entitlements` only | Principal check; `Idempotency-Key` |
| `/api/v1/operator/*` | Gateway `platform` provider, platform-realm token (CD-52) | `platform_operator` in `x-tenant-roles`, re-checked before any database access; `x-tenant-id == :id` on tenant routes; nil UUID otherwise |

The tenant admin UI is the only external caller. Retrieval & Generation, Notification and the Workflow services do not call this service.

### 5.3 Endpoint catalogue

#### Tenant routes

| ID | Method and path | Purpose |
|---|---|---|
| UM-T1 | `GET /api/v1/tenants/:id/usage` | Current period: consumption, limits, remaining, plan quota and add-on split, status, activation (FE-10) |

#### Internal routes

| ID | Method and path | Caller | Purpose |
|---|---|---|---|
| UM-I1 | `GET /api/v1/internal/tenants/:id/usage` | Entitlements, Billing | Same body as UM-T1, without role checks |
| UM-I2 | `POST /api/v1/internal/tenants/:id/usage/addon-settlements` | Entitlements (`addon-expiry`, ENT-D8) | Settle the add-on consumption so far this period before a pack expires (§8.7) |

#### Operator routes

The first two are in the HLD §11.4 catalogue; UM-O3 to UM-O7 are proposed here and must be added to the IAM gateway route catalogue and AuthZ's OP-G4 test (UM-OQ-9).

| ID | Method and path | Purpose |
|---|---|---|
| UM-O1 | `GET /api/v1/operator/tenants/:id/usage?month=YYYY-MM` | A tenant's usage for any month: counters or closed totals (all revisions), settlements, corrections, sync state per target |
| UM-O2 | `POST /api/v1/operator/usage/reconciliation-runs` | Start a usage-versus-provider-invoice reconciliation run (§8.11) |
| UM-O3 | `GET /api/v1/operator/usage/reconciliation-runs/:run_id` | Run result and findings |
| UM-O4 | `POST /api/v1/operator/tenants/:id/usage/corrections` | Record a metering correction (ENT-D11, §8.12) |
| UM-O5 | `POST /api/v1/operator/tenants/:id/usage/limit-sync` | Force a re-read of ENT-I1 and a re-render for one tenant (runbook §20.2) |
| UM-O6 | `GET /api/v1/operator/usage/reports/trial-usage?month=YYYY-MM` | Trial usage report (UM-4), JSON or `text/csv` by `Accept` (§8.13) |
| UM-O7 | `GET /api/v1/operator/usage/sync-drift` | Tenants whose acknowledged version lags the desired version, by target |

### 5.4 Endpoint specifications

#### UM-T1 — `GET /api/v1/tenants/:id/usage`

```json
{
  "tenant_id": "3fa85f64-5717-4562-b3fc-2c963f66afa6",
  "period": {"start": "2026-11-01T00:00:00Z", "end": "2026-12-01T00:00:00Z", "kind": "monthly"},
  "model_tier": "standard",
  "resources": {
    "llm_tokens": {
      "used": 5400000,
      "limit": 6000000,
      "remaining": 600000,
      "unlimited": false,
      "status": "warning",
      "plan_quota": {"limit": 5000000, "used": 5000000},
      "addon": {"capacity": 1000000, "used": 400000, "balance_remaining": 600000, "settled_this_period": 0},
      "activation": {"entitlement_version": 43, "active_version": 43, "active": true}
    },
    "api_requests": {
      "used": 812004, "limit": 2500000, "remaining": 1687996, "unlimited": false,
      "rate_limit_rps": 50, "status": "ok", "sampled_at": "2026-11-30T09:41:00Z",
      "activation": {"entitlement_version": 43, "active_version": 43, "active": true}
    }
  },
  "freshness": {"as_of": "2026-11-30T09:41:12Z", "ingest_lag_seconds": 14}
}
```

| Field | Meaning |
|---|---|
| `used` | `used_tenant` of the open period (platform-paid calls excluded, CD-40) |
| `limit` | The in-period token limit the tenant is entitled to: ENT-I1 `value` + add-on tokens settled earlier this period (§8.5). This is the ceiling Entitlements is expected to publish (ENT-D13). `null` when unlimited |
| `status` | `ok`, `warning` (≥ 80 %), `exceeded` (≥ 100 %), `unlimited` |
| `plan_quota` | `limit` = base (`value − addon_balance`); `used` = `min(used, base)` |
| `addon` | `capacity` = balance + settled this period; `used` = `min(capacity, max(0, used − base))`; per-pack expiry dates come from Entitlements, not here |
| `activation.active` | `true` when the target's acknowledged version ≥ the latest ENT-I1 version read. For `llm_tokens`, "acknowledged" means the ENT-D13 ceiling read back equals the expected value (§8.4.1). The UI shows a purchase as "activating" until this is `true` and `limit` has risen (HLD §8.6.3, Billing FE-10) |
| `freshness.ingest_lag_seconds` | Age of the oldest unprocessed usage message; the UI may show "usage may be a few minutes behind" above 300 s |

Errors: `403 INSUFFICIENT_ROLE`, `403 TENANT_MISMATCH`, `404 TENANT_NOT_METERED` (no period yet; the UI shows zero usage and reads limits from Entitlements ENT-T1), `503 DB_UNAVAILABLE`. During an outage of this service the UI shows usage unavailable (HLD §8.6.3 item 3).

#### UM-I2 — `POST /api/v1/internal/tenants/:id/usage/addon-settlements`

Called by Entitlements before it expires a pack mid-month (ENT-D8, HLD §8.6.2 "Expiry"). Usage & Metering computes the add-on consumption not yet settled this period, reports it through ENT-I3 itself, and answers only after ENT-I3 has recorded it, so Entitlements can then expire the pack against a correct balance.

Request: `Idempotency-Key: settle:<addon_id>:<expires_at>:<attempt_at>` (both RFC 3339 UTC; `attempt_at` is the start of Entitlements' hourly run); body `{"reason": "pack_expiry", "addon_id": "uuid"}`.

Response `200`:

```json
{"tenant_id": "…", "period_start": "2026-11-01T00:00:00Z", "tokens_settled": 250000,
 "settled_this_period": 250000, "drawdown_id": "uuid", "request_id": "uuid"}
```

`tokens_settled` is `0` (and ENT-I3 is not called) when nothing is unsettled. Errors: `503 ENTITLEMENTS_UNAVAILABLE` or `503 INGEST_BEHIND` (ingest lag above `SETTLEMENT_MAX_INGEST_LAG`, 120 s) — Entitlements keeps the pack active and retries next run, which is exactly ENT-D8's deferral. Entitlements also treats `404 TENANT_NOT_METERED` as settled (nothing to settle) and expires the pack.

The key changes with every Entitlements run and stays the same within one run. A key replayed within 24 h returns the stored `200` (§5.1), so a later attempt with the same key would not settle the tokens used since the first. A new attempt is safe: `N` is computed under the tenant lock against what is already settled, a call with nothing new returns `tokens_settled: 0` without an ENT-I3 call, and each reported settlement gets its own `seq` and therefore its own ENT-I3 `request_id`. Retries inside one attempt (after a timeout) keep the key.

#### UM-O2 — `POST /api/v1/operator/usage/reconciliation-runs`

Body `{"month": "2026-10", "provider": "bedrock", "source_kind": "cur", "source_ref": "s3://…/bedrock-usage-2026-10.csv", "reason": "Monthly invoice check"}`. `202 {run_id}`. The source is the Bedrock Cost and Usage Report extract placed by Finance Operations in the reconciliation bucket by the 5th (Phase 1, §8.11). `source_kind: "manual"` is for Finance's contingency export only, and the `reason` must say why; `409 RUN_EXISTS` for the same month and source.

#### UM-O4 — `POST /api/v1/operator/tenants/:id/usage/corrections`

Body `{"month": "2026-10", "resource": "llm_tokens", "delta": -120000, "reason": "Duplicate span batch from collector restart", "shortfall_ref": "uuid|null", "reconciliation_finding_id": "uuid|null"}`. Effect: insert `usage_corrections`; if the period is closed, re-close it as a new revision (§9.4), which emits a new `UsagePeriodClosed` and, for a positive token delta that raises add-on consumption, an additional settlement. `201 {correction_id, applied_revision}`. The `correction_id` is the `disposition_ref` for Entitlements ENT-O7 (`metering_correction`). Errors: `400 CORRECTION_BELOW_ZERO` (would take the total below zero), `400 REASON_REQUIRED`, `404 PERIOD_NOT_FOUND`. Audited through AL-5 as `commercial.usage.corrected`, actor the operator, target the `correction_id` (§10.6).

#### UM-O5 — `POST /api/v1/operator/tenants/:id/usage/limit-sync`

Body `{"reason": "…"}` (required; `400 REASON_REQUIRED` if missing or empty). Re-reads ENT-I1, rebuilds the desired state for every target, renders `gateway_model_tier` and `ingress_api`, and re-reads the token ceiling. It never writes the token ceiling: a persistent token mismatch is fixed in Entitlements (runbook §20.2). `202 {desired_version}`. Not audited beyond the AuthZ `operator_access` record: it writes nothing a tenant did not already have.

### 5.5 Status codes

| Status | `errorCode` examples |
|---|---|
| 400 | `VALIDATION_FAILED`, `REASON_REQUIRED`, `CORRECTION_BELOW_ZERO`, `INVALID_MONTH` |
| 403 | `INSUFFICIENT_ROLE`, `TENANT_MISMATCH`, `CALLER_NOT_ADMITTED` |
| 404 | `TENANT_NOT_METERED`, `PERIOD_NOT_FOUND`, `RUN_NOT_FOUND` |
| 405 | `METHOD_NOT_ALLOWED` (known route, wrong method; an unknown route is `404 ROUTE_NOT_FOUND`), as Entitlements |
| 409 | `RUN_EXISTS`, `IDEMPOTENCY_KEY_REUSED`, `OPTIMISTIC_LOCK_CONFLICT` |
| 503 | `DB_UNAVAILABLE`, `ENTITLEMENTS_UNAVAILABLE`, `INGEST_BEHIND` |

---

## 6. Caching Design

| Key (Valkey) | TTL | Content | Written / invalidated |
|---|---|---|---|
| `um:usage:{tenant_id}:{period_start}` | 15 s | Serialized UM-T1 body | Written on read miss; not invalidated on ingest (15 s staleness accepted) |
| `um:leader` | — | Not used; leader election is a Postgres advisory lock (§3) | — |

The ENT-I1 result is **not** cached in Valkey: the latest read is stored in `tenant_metering.effective_limits` with its `version`, which is both the renderer's input and the fallback when Entitlements is unreachable (USG-INV-6). The API counter source uses a **separate** read-only Valkey client and endpoint (`APICOUNT_VALKEY_URL`, §18.3); this service never writes to the enforcement counters.

---

## 7. Event Architecture

### 7.1 Overview

| Direction | Topic (SNS / Glue registry) | Queue (owned here) | Events |
|---|---|---|---|
| Produce | `usage-events` / `usage-events` | — | `TenantQuotaWarning`, `TenantQuotaExceeded`, `TenantQuotaRestored`, `UsagePeriodClosed` |
| Consume | AI team usage topic (name from LD-104; proposed `model-gateway-usage`) | `gateway-usage-q` | Usage record (one per Gateway call) |
| Consume | Entitlements topic (D-5) | `entitlement-usage-q` | `TenantEntitlementsChanged` |
| Consume | `iam-tenant-events` | `tenant-usage-q` | `TenantConverted`, `TenantSuspended`, `TenantReactivated`, `TenantOffboarded` (RP LLD 1.42, CD-49) |
| Consume | `iam-membership-events` | `membership-usage-q` | `TenantMembershipsPurged` |

Each queue has `<queue>-dlq`, `maxReceiveCount=5`, an SNS filter on `EventType` (none on `gateway-usage-q` if the AI topic carries one type), and a queue policy accepting only the topic's ARN (`aws:SourceArn`). The Commercial team creates them (HLD §9.2) in `deploy/messaging/`. The service never consumes its own topic.

### 7.2 Produced events — `usage.events`

#### 7.2.1 Envelope

`platform-events/v2` envelope as Billing §7.3.1: `id` (UUID v7), `type`, `specversion`, `source: "commercial-usage-metering"`, `subject` = `tenant_id`, `tenant_id`, `time` (commit time), `dataschema` (Glue schema-version UUID), `actor: "00000000-0000-0000-0000-0000000000c1"` (all events are system-originated, UM-b), `ip_address: "system"`, `user_agent: "commercial-usage-metering/<job|worker|ingest>"`, `trace_id`, `correlation_id`. `data.tenant_id` is also set (as Billing D-1). SNS attributes: `EventType`, `TenantID`, `Source`, `EventID`, `Subject`. Payloads are Glue-framed, validated on publish (`ValidatingCodec`), open schemas (`additionalProperties: true`).

#### 7.2.2 `TenantQuotaWarning` and `TenantQuotaExceeded`

```json
{"tenant_id": "…", "resource": "llm_tokens", "used": 4000123, "limit": 5000000,
 "threshold_pct": 80, "period_start": "2026-11-01T00:00:00Z", "period_end": "2026-12-01T00:00:00Z",
 "plan_code": "pro", "is_trial": false}
```

HLD fields: `resource` (`llm_tokens` | `api_requests`), `used`, `limit`, `period_end`. Added (open schema): `threshold_pct` (80 or 100), `period_start`, `plan_code`, `is_trial` (Notification templates and the trial-cost review).

#### 7.2.3 `TenantQuotaRestored`

```json
{"tenant_id": "…", "resource": "llm_tokens", "limit": 6000000, "period_start": "2026-11-01T00:00:00Z",
 "cause": "limit_raised", "entitlement_version": 44, "detail": null}
```

`cause` keeps the HLD enum `window_reset | limit_raised`. A conversion reset (§8.8) is sent as `window_reset` with `detail: "conversion"`, so the AI team's consumer on `usage-rag-q` needs no enum change. `entitlement_version` is the acknowledged version that made the restore true.

#### 7.2.4 `UsagePeriodClosed` (BL-OQ-24, UM-a)

```json
{
  "tenant_id": "…",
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
  "close_run_id": "uuid"
}
```

**Confirmed for Billing (BL-OQ-24):** `period_start` and `period_end` (RFC 3339 timestamps, matching `usage_period_records timestamptz`), `tokens_total` (≥ 0, tenant-paid only), `api_requests_total` (≥ 0), `addon_consumed` (≥ 0, the whole period including mid-period settlements), `limits` (object; `llm_token_quota_monthly` is the in-period limit `L` at close (§8.5), `base_token_quota` the base; values `null` when unlimited). Additive fields as listed. A re-close emits the same type with `revision` + 1 and a newer envelope `time`, which Billing's upsert already applies ("replaces the row only if its envelope `time` is newer", Billing §4.2.21). The schema is registered in Glue `usage-events` before Billing sets `USAGE_BILLING_CONSUMER_ENABLED=true`; Billing's contract test runs against `api/asyncapi.yaml` of this repository.

#### 7.2.5 Consumers

**Notification** (`usage-notification-q`, rev 0.6) turns each of the three quota events into an email and an inbox entry. It reads `resource`, `period_end` (warning, exceeded), `threshold_pct`, `plan_code` and, on a restore, `cause` (`window_reset` or `limit_raised`). It never reads `reason`, a user or a contact: none is on these events (USG-EVT-4). It filters on `EventType` and does not subscribe to `UsagePeriodClosed`. `TenantQuotaRestored` is already emitted (USG-INV-5), so `usage.quota_restored` ships as soon as Notification wires its queue.

| Event | Consumers (queue) |
|---|---|
| `TenantQuotaWarning`, `TenantQuotaExceeded` | Audit Log `usage-audit-q` (tier `access_90d`); Notification `usage-notification-q` |
| `TenantQuotaRestored` | Retrieval & Generation `usage-rag-q`; Audit `usage-audit-q`; Notification `usage-notification-q` |
| `UsagePeriodClosed` | Billing `usage-billing-q` |

### 7.3 Consumed events

#### 7.3.1 Usage record — `gateway-usage-q`

Produced by the AI team's forwarder from Gateway trace spans (CD-57). The schema is the AI team's (LD-104), agreed with Commercial before any change (HLD §10.2). This service validates it against the copy in `api/asyncapi.yaml`:

| Field | Required | Validation | On failure |
|---|---|---|---|
| `call_id` | yes | UUID v4 | DLQ (decode) |
| `tenant_id` | yes | UUID | DLQ |
| `tokens_in`, `tokens_out` | yes | integer ≥ 0 | DLQ |
| `timestamp` | yes | RFC 3339; not more than `MAX_FUTURE_SKEW` (300 s) ahead | DLQ (`future_time_clamp`) |
| `model_profile`, `backend` | yes | non-empty | DLQ |
| `task_class` | no | derived from `model_profile` through `TASK_CLASS_MAP` (the AI team's published mapping) when absent | stored as `unknown`, counted |
| `payer` | **yes once the AI team sends it** | `tenant` \| `platform` | until sent (HLD §10.2: "Not yet sent"): treated as `tenant` and counted in `commercial_usage_metering_ingest_payer_missing_total`; `INGEST_REQUIRE_PAYER=true` turns a missing value into a DLQ entry |
| `capability` | no | text, truncated to 64 characters | — |
| `correlation_id`, `residency` | no | text | — |

Records may arrive in SNS batches (an array in one message); the consumer accepts both a single object and `{"records": [...]}`. Prompt and answer text are never in the record (spans hide them); a record carrying any field named `prompt`, `completion`, `messages` or `content` is rejected to the DLQ and alerts (`UsageMeteringContentInFeed`).

#### 7.3.2 `TenantEntitlementsChanged` — `entitlement-usage-q`

Payload as built (`tenant_entitlements_changed.json`): `tenant_id`, `version`, `cause`, `changed_keys`, `previous_version`, `computed_at`. Treated as an invalidation trigger: the consumer upserts a `limit_sync_state` "dirty" marker and acks; the worker re-reads ENT-I1 (§8.4). The event's `version` is used only to skip work when `tenant_metering.entitlement_version ≥ version` (HLD §9.3).

#### 7.3.3 Lifecycle — `tenant-usage-q`, `membership-usage-q`

| Event | Fields read | Action |
|---|---|---|
| `TenantConverted` | `tenant_id`, envelope `time` | `converted_at`; conversion handling (§8.8); mark dirty |
| `TenantSuspended` | `source`, `suspended_at` | `state = suspended`; freeze rendering (§8.9) |
| `TenantReactivated` (`source=operator`) | envelope `time` (never `reason`) | `state = active`; unfreeze; mark dirty |
| `TenantOffboarded` | envelope `time` (never `export_s3_key`) | `state = offboarded`; stop rendering. No data deleted yet |
| `TenantMembershipsPurged` | `tenant_id` | Purge (§15.2) |

Billing's `TenantReactivated{source: billing}` is not consumed: it reaches this service through Entitlements as a `TenantEntitlementsChanged` (state back to `active`), which is the re-render trigger HLD §8.9 needs. Lifecycle events apply last-writer-wins on envelope `time` against `tenant_metering.last_lifecycle_time`; `offboarded` is terminal.

### 7.4 Outbox, inbox and idempotency

- Every produced event is written to `outbox_events` in the transaction that changes the state it reports (counter state, period close, restore). `outbox.Runner` polls 500 ms; `OUTBOX_MAX_ATTEMPTS` 10, backoff 30 s capped at 5 min; published rows pruned after 8 days.
- Consumers dedupe on `(envelope id, consumer)` through `pkg/inbox`. The usage feed additionally dedupes on `(month, call_id)` (UE-1), because the AI team's forwarder may republish one record under a new message id.
- Decode failures, schema violations and future-time records go to the DLQ at once; other failures are retried and forwarded at receive 4.

### 7.5 AsyncAPI contract

`api/asyncapi.yaml` (AsyncAPI 3.0), served at `GET /asyncapi`: channel `usageEvents` (send: the four produced types, with consumers as `x-subscribers`), channels `gatewayUsage`, `entitlementUsage`, `tenantUsage`, `membershipUsage` (receive; payloads copied from the producers' AsyncAPI, open). CI: `schema-gov validate`, `diff --registry usage-events`, `register` on merge, `extract --check` drift gate (as Entitlements §7.1.1).

### 7.6 Event invariants

| # | Invariant |
|---|---|
| USG-EVT-1 | At most one `TenantQuotaWarning` and one `TenantQuotaExceeded` per tenant, period, resource and limit value (`quota_event_log` PK) |
| USG-EVT-2 | `TenantQuotaRestored` only after acknowledgement (USG-INV-5); at most once per exceeded episode |
| USG-EVT-3 | `UsagePeriodClosed` at least once per tenant per period; revisions strictly increase with envelope `time` |
| USG-EVT-4 | No produced event carries content, user id, `capability` or `call_id` |
| USG-EVT-5 | `api_requests` quota events are emitted only for a finite `api_request_budget_monthly`; the rate (`api_rate_limit_rps`) has no quota events |

---

## 8. Key Flows

### 8.1 Usage ingest (consumption path, HLD §4.3, §8.6 step 2)

```mermaid
sequenceDiagram
    participant GW as Model Gateway
    participant COL as OTel Collector + forwarder (AI team)
    participant Q as gateway-usage-q
    participant ING as ingest
    participant DB as usage DB
    participant OB as outbox → usage-events

    GW->>COL: trace span (call_id, tokens, model_profile, backend, residency, headers)
    COL->>Q: usage record (at least once)
    ING->>Q: ReceiveMessage (batch ≤ 10)
    ING->>ING: decode, validate (§7.3.1), group by (month, tenant)
    ING->>DB: BEGIN, INSERT usage_events … ON CONFLICT (month, call_id) DO NOTHING RETURNING
    ING->>DB: ensure usage_periods row, UPDATE usage_counters += Σ inserted (ordered by key)
    ING->>DB: evaluate thresholds for touched counters (§8.3) → quota_event_log + outbox
    ING->>DB: COMMIT
    ING->>Q: DeleteMessage (only after commit)
    OB-->>OB: TenantQuotaWarning / TenantQuotaExceeded (if crossed)
```

1. Records are attributed to the period that contains `occurred_at` (`PeriodFor`, §4.2.2). A period row is created on demand (`INSERT … ON CONFLICT DO NOTHING`), so ingest never waits for the month close.
2. Only rows actually inserted add to the counters (USG-INV-3); a duplicate adds nothing and increments `commercial_usage_metering_ingest_duplicates_total`.
3. A record whose period is already `closed` is inserted with `late = true` and does not touch the closed counters; `late-usage-reclose` picks it up (§9.4).
4. `payer = platform` adds to `used_platform` only (USG-INV-4).
5. A record for a tenant in state `offboarded` is stored (it is still a cost) but raises no event; one for a purged tenant (no `tenant_metering` row and a purge tombstone, §15.2) is dropped and counted.
6. Counter updates are ordered by `(tenant_id, period_start, resource)` within the transaction; a serialization failure retries the whole batch (`RunInTxWithRetryOpts`, 3 attempts), after which the messages are left for redelivery.

### 8.2 API request sampling (HLD §10.3, D-7)

The worker samples every `API_COUNT_SAMPLE_INTERVAL` (60 s), for every `active` tenant with a finite `api_request_budget_monthly`:

1. `APICountSource.Read(tenants, month)` — Phase 1 adapter: `MGET quota:usage:{tenant}:api_request_budget_monthly:{YYYY-MM}` on the rate-limit Valkey, read-only (§18.3).
2. `used_tenant = max(previous, sample)` (the enforcement counter only grows within a month; a smaller sample means a reset or a lost key and is logged, never applied downward). `last_sampled_at` set.
3. Threshold evaluation as §8.3.
4. At 00:00:05 UTC on the 1st the close job takes a **final sample of the previous month** before the keys expire (D-7). Traffic in the last sampling interval before the boundary that is not in the final sample is the API totals' known loss (≤ 60 s of requests); nothing is priced from it.

All requests through the ingress count, as Envoy counts them; API requests are not split by payer.

### 8.3 Quota evaluation and events (HLD §8.6 step 3)

For each touched `(tenant, period, resource)` with a finite limit `L` (§8.5 for tokens; ENT-I1 `api_request_budget_monthly` for requests):

| Condition after the update | Previous state | New state | Event (once per limit value, USG-EVT-1) |
|---|---|---|---|
| `used ≥ L` | `none` or `warned` | `exceeded` | `TenantQuotaExceeded` (and a `TenantQuotaWarning` first if none was logged for `L`) |
| `0.8·L ≤ used < L` | `none` | `warned` | `TenantQuotaWarning` |
| otherwise | — | unchanged | — |

When the limit **changes** (re-render, §8.4), the state is re-evaluated against the new limit:

- **Raised** so that `used < L'`: if the state was `exceeded`, set `restore_pending = true`, `restore_cause = limit_raised`; the state moves to the band of `used / L'` **without** a new warning (the restore is the signal). A later crossing of `0.8·L'` or `L'` emits as usual.
- **Lowered** (downgrade, override removed, pack expired, refund): if `used ≥ L'` → `exceeded` and `TenantQuotaExceeded` for `L'`; if `used ≥ 0.8·L'` → `warned` and `TenantQuotaWarning` for `L'`.
- **Unlimited** (`null`): state `none`, no events; an `exceeded` state becomes `restore_pending` (`limit_raised`).

Neither warning nor exceeded blocks anything: by 100 % the Gateway is already refusing new calls (HLD §8.6 step 4). Tokens are usually exceeded at the Gateway seconds before ingest sees it; the event follows within the ingest lag.

### 8.4 Limit propagation and acknowledgement (limit path, HLD §4.3, §8.6.1)

```mermaid
sequenceDiagram
    participant ENT as Entitlements
    participant Q as entitlement-usage-q
    participant API as api (consumer)
    participant W as worker (leader)
    participant RL as ingress rate-limit / Gateway allow-list configuration APIs
    participant VK as rate-limit Valkey (read-only)
    participant OB as outbox → usage-events

    ENT->>VK: SET quota:tenant:{id}:llm_token_quota_monthly = V + Sc (ENT-D13, Entitlements only)
    ENT--)Q: TenantEntitlementsChanged {tenant_id, version 44, cause addon_change}
    API->>Q: receive, skip if entitlement_version ≥ 44, else mark tenant dirty, ack
    W->>ENT: GET /api/v1/internal/tenants/:id/entitlements (ENT-I1)
    ENT-->>W: {version 44, state, model_tier, limits{… value, addon_balance}}
    W->>W: discard if version < stored (USG-INV-7), build desired per target, hash
    W->>RL: apply batch for gateway_model_tier / ingress_api (changed tenants only) → remote_revision
    W->>RL: poll status(remote_revision) until every replica reports active
    RL-->>W: active
    W->>VK: MGET ceiling keys (gateway_tokens read-back, §8.4.1)
    VK-->>W: published ceilings
    W->>W: acked_version = 44 where applied / read back equal, re-evaluate quota state (§8.3)
    W->>OB: TenantQuotaRestored {cause: limit_raised} for restore_pending counters whose targets all hold headroom
```

1. **Trigger.** `TenantEntitlementsChanged`, a lifecycle event, UM-O5, the month close, or the periodic full resync (`RESYNC_INTERVAL`, 15 min: every tenant whose `limit_sync_state` is older than the interval is re-read, at most `RESYNC_RPS` 20 ENT-I1 reads per second). The resync is the backstop for a lost event and for drift.
2. **Read.** ENT-I1 with a 2 s timeout. `404` with `errorCode: "NOT_FOUND"` → the tenant is unknown to Entitlements, or not yet computed (ENT-I1 never recomputes on a read): nothing is rendered, and an existing render is left as is until the purge. `503` or timeout → retry with backoff (1 s → 30 s); the last acknowledged configuration stays (USG-INV-6). Any other `4xx` (including `405 METHOD_NOT_ALLOWED`, or `404 ROUTE_NOT_FOUND` for a wrong path) is a defect in this service's client: no render, the tenant stays dirty, and `commercial_usage_metering_entitlements_requests_total{outcome="client_error"}` is incremented, which raises `UsageMeteringEntitlementsClientError`. Before Entitlements' fix a wrong method also answered `404`, which this rule would have read as a wrong path, not as an unknown tenant.
3. **Desired state per target:**

   | Target | Value | Source |
   |---|---|---|
   | `gateway_tokens` (**check only**, §8.4.1) | expected ceiling `limit = value + Sc` (`Sc` = add-on tokens Entitlements covered this period, §8.5); `unlimited` when `value` is `null` | ENT-I1 `limits.llm_token_quota_monthly` |
   | `gateway_model_tier` | `tier` | ENT-I1 `model_tier` |
   | `ingress_api` | `rps` (never null, CD-2), `budget` (`null` = unlimited) | ENT-I1 `api_rate_limit_rps`, `api_request_budget_monthly` |

   ENT-I1 `state = suspended` → the targets are **frozen** (§8.9), not rendered. `state = read_only` (cancelled) renders normally: reads continue, and the Gateway limit is unchanged (generation is refused by the LLM service on `cancelled`, HLD §1.4).
4. **Debounce and batch.** Dirty tenants are collected for `RENDER_DEBOUNCE` (2 s) and applied in batches of at most `RENDER_BATCH_MAX` (500) per rendered target. Only tenants whose `desired_hash ≠ acked_hash` are sent. `gateway_tokens` is never applied; it goes to the read-back check (§8.4.1).
5. **Apply and acknowledge** (`gateway_model_tier`, `ingress_api`). `LimitRenderer.Apply(target, entries)` returns a `remote_revision`; `Status(remote_revision)` is polled every 1 s until the configuration API reports the revision **active on every replica** of the enforcement point, or `RENDER_ACK_TIMEOUT` (30 s). On ack: `acked_version`, `acked_hash`, `acked_at` for each tenant in the batch; `render_applies.status = acknowledged`. On timeout or error: retry with backoff (2 s → 60 s), `attempts` + 1; after `RENDER_ALERT_ATTEMPTS` (5) `UsageMeteringLimitRenderFailing` fires. A newer apply for the same tenants supersedes an older unacknowledged one.
6. **Restore.** For every counter with `restore_pending`, the emitter checks that **all targets of that resource** (`gateway_tokens` for `llm_tokens`, `ingress_api` for `api_requests`) have `acked_hash = desired_hash` and the acknowledged limit is above `used`. For `gateway_tokens` that is the ceiling read back from Valkey. Then, in one transaction, it writes `quota_event_log`, the outbox row and clears `restore_pending` (USG-INV-5).

Target: `TenantEntitlementsChanged` → acknowledged at both enforcement points ≤ 60 s p99 (HLD §3.4), measured as `commercial_usage_metering_limit_render_latency_seconds{target}` from the event's `computed_at` to `acked_at`. For `gateway_tokens` this measures Entitlements' publication as this service observes it. The configuration API itself applied a change in 0.3 s in the AI team's spike (HLD §10.2); the end-to-end figure through the Gateway is still to be measured on a cluster (BL-OQ-19, AI-1).

#### 8.4.1 Token-ceiling read-back check (ENT-D13, UM-OQ-1)

Entitlements is the only writer of `quota:tenant:{tenant_id}:llm_token_quota_monthly`. The Rate Limit Service is the only writer of `quota:usage:{tenant_id}:llm_token_quota_monthly:{YYYY-MM}`. This service's `gateway_tokens` target is **monitoring, a reconciliation signal and an operational health check. It never authors the limit** (USG-INV-12).

1. **When.** After every desired-state rebuild for a tenant (step 3), then every `CEILING_CHECK_INTERVAL` (60 s) for tenants whose `gateway_tokens` row is not matched, and on every full resync for all tenants.
2. **Read.** `TokenCeilingReader.Read` runs `MGET` on the rate-limit Valkey with a read-only ACL user (§18.3), at most 500 keys per call. The decoded value is a non-negative integer, the unlimited sentinel (UM-OQ-14), or **missing**.
3. **Compare.** Compare `observed` with `desired_value` (`V + Sc`, null = unlimited; `Sc` covered, not reported, so a shortfall is not a mismatch):
   - **Equal.** Set `acked_version = desired_version`, `acked_hash`, `acked_at`, and clear `mismatch_since`. The restore emitter may then act (step 6).
   - **Different, or missing.** Set `observed_value` and `observed_at`, and set `mismatch_since` if it is empty. Nothing is written anywhere. `commercial_usage_metering_ceiling_mismatch{kind}` counts it, with `kind` = `lower`, `higher` or `missing`.
4. **Grace.** Entitlements writes the ceiling after its commit and before it publishes `TenantEntitlementsChanged`. A difference shorter than `CEILING_MISMATCH_GRACE` (2 min) is propagation, not drift. `UsageMeteringTokenCeilingMismatch` fires when a mismatch outlives the grace (§11.3).
5. **Missing key.** The Rate Limit Service refuses calls when the ceiling is missing (fail-closed, §18.2.1). This service reports a missing key separately (`kind=missing`), because the tenant is being refused, not over-served. `UsageMeteringTokenCeilingMissing` uses the HLD-agreed threshold: missing for more than 5 minutes for any tenant, **or** for more than 10 tenants at once. A tenant whose ENT-I1 `state` is `suspended`, or that is offboarded, is not checked (§8.9).
6. **Restore gate.** A `llm_tokens` restore (§8.4 step 6, §8.6 step 6) needs the read-back ceiling to be above `used`. A ceiling above the expected value (`higher`) still admits the tenant, so the restore proceeds and the mismatch alerts. A lower or missing ceiling holds the restore.
7. **Who fixes.** A persistent mismatch is an Entitlements incident: a lost best-effort write (CACHE-1), a missing `+ S`, or a stale value. Entitlements' recompute or snapshot rebuild repairs it. This service has no repair path by design (runbook §20.2).

While `FEATURE_LIMIT_RENDER=false` the check still runs and reports. It writes nothing in either mode.

### 8.5 Add-on accounting within a period (HLD §8.6.2, UM-1, UM-2, UM-5)

Notation for one tenant and period, at any moment:

| Symbol | Meaning | Source |
|---|---|---|
| `V` | Effective token quota now (base + remaining add-on balance) | ENT-I1 `limits.llm_token_quota_monthly.value` |
| `Bal` | Remaining add-on balance now | ENT-I1 `…addon_balance` (D-3; 0 when absent) |
| `Base` | Plan, override or trial-profile base | `V − Bal` |
| `S` | Add-on tokens already reported to Entitlements this period | Σ `addon_settlements.tokens_reported` (`recorded` and `pending`) |
| `Sc` | Add-on tokens Entitlements **covered** this period: what Entitlements adds back to the ceiling (ENT-D13a) | Σ `addon_settlements.tokens_covered` (`recorded` only) |
| `U` | Tenant-paid tokens used this period | `usage_counters.used_tenant` |

Derived:

```
Gateway token ceiling    L = V + Sc                   (null when V is null; published by Entitlements, checked here)
add-on capacity          C = Bal + S
add-on used to date      A = min(C, max(0, U − Base))
not yet settled          N = max(0, A − S)
addon_consumed (close)   = max(A, S)
```

**Why `+ S`.** Entitlements reduces the balance when a drawdown is recorded, but the Gateway's monthly counter still contains the tokens that drawdown covered. Without adding `S` back, a mid-period settlement (§8.7) would lower the limit below what the tenant is entitled to for the rest of the month. At the month close `S` restarts at 0 together with the Gateway counter, so the new month's limit is `V`.

**Who computes `L` (ENT-D13, UM-OQ-1).** Entitlements publishes `L` as the ceiling. It can compute `S` from its own drawdown records: the sum of `tokens_consumed` of the ENT-I3 drawdowns with this `period_start`. The full formula is:

```
gateway_tokens_ceiling = Base + Bal + S + promotional_adjustments
                       = V + Sc          (adjustments already sit in V through overrides)
```

**`Sc`, not `S`, in the ceiling.** After a shortfall (ENT-D9) Entitlements covered less than was reported. The uncovered tokens were never paid for, so they must not come back as headroom. `L = V + Sc` matches what Entitlements publishes (Entitlements LLD 1.30 ENT-D13a). `S` (reported) still drives `A`, `N` and `addon_consumed`, so nothing is reported twice. Without a shortfall, `Sc = S`. A `pending` settlement adds nothing to `L` until Entitlements records it.

The decision's "settled add-on token purchases" means `Bal + Sc`: the add-on capacity still unused plus what was already drawn this period. If the ceiling dropped `S`, it would fall to `V` after a mid-period drawdown. That is below the tenant's entitlement, because the Rate Limit Service's counter still holds the drawn tokens (D-11). This service computes the same `L` only as the expected value for the read-back check (§8.4.1).

**Worked example (HLD §8.6.2).** Pro, base 5,000,000; one 1,000,000 pack.

| Moment | `V` | `Bal` | `S` | `U` | `L` | `A` | Note |
|---|---|---|---|---|---|---|---|
| Pack bought | 6,000,000 | 1,000,000 | 0 | 4,900,000 | 6,000,000 | 0 | Restore if exceeded (`limit_raised`) |
| Mid-month pack-expiry settlement | 6,000,000 | 1,000,000 | 0 | 5,400,000 | 6,000,000 | 400,000 | `N` = 400,000 → ENT-I3 |
| After ENT-I3 recorded | 5,600,000 | 600,000 | 400,000 | 5,400,000 | 6,000,000 | 400,000 | Limit unchanged |
| Pack expired (600,000 forfeited) | 5,000,000 | 0 | 400,000 | 5,400,000 | 5,400,000 | 400,000 | Tenant now at its limit → `TenantQuotaExceeded` |
| Close | — | — | 400,000 | 5,400,000 | — | 400,000 | `N` = 0, no ENT-I3 call; `addon_consumed` = 400,000 |

Without a mid-period expiry, the close reports `N = A` in one ENT-I3 call, as the HLD describes.

**UM-D1 — base changes inside a period (decided here, for Commercial confirmation, UM-OQ-7).** `A` is computed with the base **at the moment of computation**, applied to the whole period's usage, matching HLD §10.2 ("a raised or lowered limit keeps the month's used count"). An upgrade after add-on tokens were used therefore lowers `A`; what was already reported (`S`) is never taken back (`addon_consumed = max(A, S)`, USG-INV-8). A downgrade raises `A`. The alternative — integrating usage against the base in force at each moment — needs a per-call base and is not justified for Phase 1. **Finance and Product confirmed UM-D1 (30 Nov 2026)**, with the condition this design already meets: originally reported values and later adjustments stay separate records. `addon_settlements` rows are never changed after `recorded`; `period_totals` is insert-only, one row per revision; corrections are appended `usage_corrections` rows (USG-INV-8, USG-INV-9).

**Trial tenants (UM-1, UM-2).** Identical: `Base` is the trial-profile quota, the combined limit is `Base + Bal` (+ `S`), and the drawdown is reported the same way. At conversion the balance and pack expiries carry over (P-5); `Base` becomes the paid plan's on the next ENT-I1 read.

### 8.6 Monthly period close (HLD §8.7)

`period-close` runs at `0 0 1 * *` (UTC). It is resumable: every step is keyed on `usage_periods.status` and `close_run_id`, and `period-close-catchup` (`5 * * * *`) re-runs any period whose `period_end` is more than `PERIOD_OVERDUE_AFTER` (65 min) past and that is not `closed`.

```mermaid
sequenceDiagram
    participant J as period-close job
    participant DB as usage DB
    participant APIC as API counter source
    participant ENT as Entitlements
    participant W as worker
    participant RL as config APIs (ingress, allow-list)
    participant OB as outbox → usage-events

    J->>DB: mark every open period with period_end ≤ now as 'closing' (run_id)
    J->>APIC: final API sample for the closing month (§8.2 step 4)
    J->>J: wait for ingest watermark (≤ PERIOD_CLOSE_MAX_WAIT)
    loop each tenant (CLOSE_CONCURRENCY workers)
        J->>DB: BEGIN, totals + corrections, A and N, INSERT period_totals rev 1
        J->>DB: INSERT addon_settlements (pending) if N > 0, outbox UsagePeriodClosed, status closed, COMMIT
        J->>ENT: ENT-I3 {limit_key, tokens_consumed: N, period_start, request_id}
        ENT-->>J: 201 (FIFO drawdown, shortfall if any) → TenantEntitlementsChanged (addon_change)
        J->>DB: settlement 'recorded'
    end
    J->>W: request new-month full apply (all active tenants)
    W->>ENT: ENT-I1 for tenants with a settlement (post-drawdown version)
    W->>RL: apply new-month ingress configuration → ack
    W->>W: read back new-month token ceilings published by Entitlements (S = 0, §8.4.1)
    W->>OB: TenantQuotaRestored {cause: window_reset} for tenants exceeded last month, once acked / read back
    J->>DB: platform-audit: commercial.cross_tenant_job.ran (platform_tenant)
```

1. **Mark.** All periods with `period_end ≤ now()` and `status = open` → `closing` with the run's `close_run_id`. New-month periods are opened by ingest on demand and by this step for every `active` tenant (so UM-T1 shows the new period at once).
2. **Watermark.** The close waits until `gateway-usage-q` reports no visible and no in-flight messages at a time at least `PERIOD_CLOSE_INGEST_GRACE` (2 min, the collector's flush and forwarder delay) after the boundary, or `PERIOD_CLOSE_MAX_WAIT` (30 min) has passed. `ingest_complete` records which; records arriving later are late records (§9.4).
3. **Per tenant, one transaction:** `tokens_total = used_tenant + Σ corrections`; `api_requests_total` from the final sample; `Base`, `Bal` from `tenant_metering` (last ENT-I1 read — refreshed for the tenant first if it is older than `CLOSE_ENT_MAX_AGE`, 5 min); `A`, `N`, `addon_consumed` (§8.5); insert `period_totals` revision 1; if `N > 0` insert an `addon_settlements` row (`pending`, kind `period_close`); enqueue `UsagePeriodClosed`; set `closed`. Unlimited token quota → `A = 0`.
4. **Drawdown.** After commit, ENT-I3 is called for each `pending` settlement (§18.1.2). `request_id = UUIDv5(NS_USAGE, "{tenant_id}|{period_start}|{kind}|{seq}")`, so a retry, a crashed job or a catch-up run sends the same id and Entitlements records it once (USG-INV-8). `409 CONFLICT`, `5xx` or timeout → retried, with the same `request_id`, by the job and by `period-close-catchup`; the period stays `closed` (the totals are final) while the settlement is `pending`.
5. **New month render and check.** The worker applies the new month's `ingress_api` configuration for every active tenant (one batched apply). For `gateway_tokens` it builds the expected ceiling with `S = 0` and, for tenants with a settlement, the ENT-I1 version that follows the drawdown. It waits up to `CLOSE_ENT_WAIT` (60 s) for `TenantEntitlementsChanged`, then reads ENT-I1 anyway, and then reads back the ceiling. **Entitlements** resets the ceiling at rollover: it drops `S` and rewrites `V` again once the close's drawdown has reduced `Bal` (ENT-D13). The Rate Limit Service's counter starts empty because its key is month-scoped. Until Entitlements rewrites the ceiling, the Gateway enforces last month's `L` against the empty counter. The overshoot is bounded by last month's `S + N` and lasts until the rewrite (HLD §8.6.2). This service measures that window through the read-back and does not shorten it.
6. **Restore.** Every tenant whose `llm_tokens` or `api_requests` counter ended last month `exceeded`, and whose targets have acknowledged the new month's apply (or, for tokens, whose new-month ceiling has been read back with headroom), gets `TenantQuotaRestored {cause: window_reset}` (HLD §8.7 step 3). An acknowledgement still missing holds the event and `commercial_usage_metering_limit_version_drift` alerts.
7. **Audit and metrics.** One AL-5 `commercial.cross_tenant_job.ran` under `platform_tenant` with action `period-close.completed`, target `{usage_period, YYYY-MM}`, and counts (tenants closed, settlements, failures). `commercial_usage_metering_periods_overdue` returns to 0.

**SLO (confirmed, HLD §3.4):** every tenant's period closed and the next opened within one hour of 00:00 UTC on the 1st; `UsageMeteringPeriodOverdue` (SEV-3) fires at 65 minutes.

### 8.7 Mid-period add-on settlement on pack expiry (ENT-D8, UM-I2)

1. Entitlements' hourly `addon-expiry` job finds a due pack (oldest first) and calls UM-I2 with `Idempotency-Key: settle:<addon_id>:<expires_at>:<attempt_at>`, 30 s timeout, mesh identity only. On anything but `200` or `404 TENANT_NOT_METERED` it keeps the pack active and retries next hour; after 3 consecutive failures it stops calling for the rest of that run.
2. If ingest lag > `SETTLEMENT_MAX_INGEST_LAG` (120 s) → `503 INGEST_BEHIND` (usage not yet complete enough to settle).
3. Otherwise, for the open period, under a tenant advisory lock: refresh ENT-I1 if older than 60 s; compute `N` (§8.5). `N = 0` → `200 {tokens_settled: 0}`. Else insert `addon_settlements` (kind `pack_expiry`, deterministic `request_id`), call ENT-I3, mark `recorded`, and answer `200`. Entitlements' recompute after the drawdown rewrites the ceiling as `L = V' + S'`, which has the same value. This service rebuilds the expected value and reads it back (§8.4.1).
4. Entitlements then expires the pack. Its recompute lowers `V` by the forfeited remainder and rewrites the ceiling. Its `TenantEntitlementsChanged` leads this service to re-evaluate the quota state against the lower `L` (§8.3 "lowered") and to read the ceiling back.

Until Entitlements turns on `FEATURE_ADDON_EXPIRY_SETTLEMENT` (D-6, built in Entitlements #19), nothing calls UM-I2; a pack that expires mid-month has its tokens used before expiry counted at the close only as far as the remaining capacity allows, and the difference appears as an Entitlements shortfall at the close (UM-OQ-5).

### 8.8 Trial → paid conversion (CD-6, E-7 / P-6)

`TenantConverted` sets `converted_at` and marks the tenant dirty; Entitlements' own `TenantEntitlementsChanged` (`trial_change`) brings the paid limits. What happens to the counters depends on `FEATURE_CONVERSION_RESET`. **Product decided P-6 on 30 Nov 2026: Option B, reset at conversion** (UM-OQ-8 closed). The trial part is closed as its own period, the paid subscription starts the rest of the month at zero used, and purchased add-on packs carry over unchanged (P-5). The right-hand column is the behaviour; the left-hand column is kept only as the rollback state:

| | `false` (rollback only) | `true` (**default**; P-6 Option B, HLD §5.3) |
|---|---|---|
| Period | The calendar-month period continues | The open `monthly` period is closed early at `converted_at` (normal close, §8.6 steps 3–4, including the drawdown with kind `period_close`); a `conversion_split` period opens from `converted_at` to the next 1st |
| Gateway counter | Not touched: the trial's usage this month counts against the paid limit | **Entitlements** resets the counter and the ceiling capacity in its `TenantConverted` handler (ENT-D13, UM-OQ-1). This service never resets it. It waits for the new ceiling to be read back (§8.4.1) before it restores |
| Restore | `limit_raised` if the tenant was exhausted and the paid limit gives headroom | `window_reset` with `detail: "conversion"` |
| `UsagePeriodClosed` | One for the month | Two: trial part (`period_kind: monthly`, `period_end = converted_at`) and paid part (`conversion_split`) |
| Trial-cost data (UM-4) | Split by `occurred_at < converted_at` from `usage_events` | Split by period |

Records with `occurred_at` before `converted_at` that arrive after the early close are late records of the trial part (§9.4). With ENT-D13 adopted (UM-OQ-1), the counter reset belongs to Entitlements. It deletes `quota:usage:{tenant}:llm_token_quota_monthly:{YYYY-MM}` in its `TenantConverted` handler, as it offered under PF-2, and rewrites the ceiling with `S = 0`. This service only waits for the read-back.

**One reset moment in both services.** Entitlements' handler resets at the `TenantConverted` envelope time (`env.Timestamp`) and counts in `Sc` only drawdowns with `period_start` at or after it (ENT-D13e). This service sets `converted_at` from the same envelope `time` and starts the `conversion_split` period there, so its drawdowns for the paid part carry `period_start = converted_at` and fall inside Entitlements' segment, and its expected ceiling is `V + Sc` over that period alone. The trial part's close drawdown carries the `monthly` `period_start` and is outside the paid segment in both services. A different source for the moment (for example a payload field) in either service would make the paid part's `Sc` disagree and raise `ceiling_mismatch{kind="lower"}`.

**Enabling, per environment.** Both flags must hold the same value. Entitlements' `FEATURE_CONVERSION_RESET` is turned on first. It is safe alone while this service is not deployed, because nothing else reads the ceiling segment. This service deploys with `true` from its first release. If the values ever differ, the next conversion raises a ceiling mismatch (`lower` or `higher`) for that tenant until both agree, and a restore can be held. A rollback to `false` is done in both services in the same change window.

### 8.9 Suspension, reactivation, offboarding and purge (HLD §8.8, §8.9)

| Event | Rendering | Counting and events |
|---|---|---|
| ENT-I1 `state = read_only` (cancelled) | Normal | Normal |
| `TenantSuspended` (either source) or ENT-I1 `state = suspended` (incl. `trial_expired`) | **Frozen**: no re-render; the last acknowledged configuration stays (a suspended realm issues no product token, so nothing reaches the Gateway) | Ingest continues (late records); no `TenantQuotaRestored`; the month close still closes the period and reports the drawdown |
| `TenantReactivated` (operator) or ENT-I1 back to `active` (Billing reactivation via Entitlements) | Unfrozen; re-read and render | Restore if exhausted and headroom (`limit_raised`) |
| `TenantOffboarded` | Stopped. The tenant's entries are **removed** from each rendered target's configuration (`LimitRenderer.Remove`). The token ceiling is deleted by Entitlements (F1), which leaves the tenant fail-closed at the Gateway, and the read-back check stops | Ingest stores records; no events |
| `TenantMembershipsPurged` | Removed (if not already) | Purge (§15.2) |

Freezing rather than rendering zero keeps the API budget open for the settle-only sign-in of a suspended owner (CD-59), which reaches Billing through the ingress.

### 8.10 Outage and recovery (HLD §8.6.3)

While this service is down the Gateway and Envoy keep counting and enforcing the last configuration they acknowledged; usage records wait in the feed (collector disk queue, then SQS with 14-day retention). On recovery, in this order:

1. The worker takes the lease and runs a **full resync** (§8.4 step 1, all tenants, `RESYNC_RPS`). The resync renders every API and model-tier change made during the outage. Token-ceiling changes (upgrades, overrides, add-on purchases) did **not** wait for this service, because Entitlements wrote them directly (ENT-D13). The resync only reads them back, so token "activating" purchases became active during the outage.
2. `ingest` drains `gateway-usage-q` (HPA scales on depth).
3. `period-close-catchup` closes any overdue period once the watermark is reached, then the new-month apply and restores follow (§8.6).
4. Restores still true are emitted (USG-INV-5); warnings and exceeded events for thresholds crossed during the outage are emitted once, as the drained records cross them.

RTO 30 minutes, RPO 5 minutes (HLD §13.1). Alerts: ingest lag, render latency, version drift, periods overdue (§11.3).

### 8.11 Reconciliation against the provider invoice (HLD §5.3, UM-O2)

Phase 1 is operator-triggered. Operating model agreed with Finance (UM-OQ-13, 30 Nov 2026):

| Question | Decision |
|---|---|
| Source | **AWS Bedrock Cost and Usage Report (CUR)**, authoritative. A manual export only as contingency during an outage or reporting issue (`source_kind: manual`) |
| Format | CSV, UTF-8, header row, one record per day and model |
| Who places it | Finance Operations, after reviewing the closed month's CUR data |
| When | By the **5th calendar day** of the month, for the preceding month |
| Model mapping | `PROVIDER_MODEL_MAP`, jointly maintained and approved by Finance, Usage & Metering and the AI team. A new provider model is mapped before it is used for reconciliation |

An operator starts UM-O2 once the file is in place. The run:

1. Parses the export into tokens per `backend` per day (mapping provider model ids to `backend` values through `PROVIDER_MODEL_MAP`). A provider model id with no mapping is never dropped or guessed: the run writes an `unmapped_model` finding (flagged `over_threshold`) with its tokens, and ends `completed` but not usable for sign-off until the map is extended and the month re-run with a new `source_ref`.
2. Sums `usage_events` (all payers, `late` included) for the same month by `backend` and day.
3. Writes a finding per key; `over_threshold` when `|delta| > RECON_DELTA_PCT` (2 %) of the provider figure **or** `> RECON_DELTA_TOKENS` (1,000,000), whichever is met (FN-1, approved by Finance; review after two completed quarters of reconciliation data). The percentage catches material variances at small volumes; the absolute bound stops large months masking large token differences.
4. Sets `commercial_usage_metering_reconciliation_delta_tokens`; writes one AL-5 `platform_tenant` entry.

Runs and findings are kept indefinitely (CD-14) with the month-end finance records. Findings are not attributed to tenants: the provider does not know tenants. An operator investigates (collector restarts, forwarder gaps, DLQ contents) and, where a tenant attribution is established, records a correction (§8.12). Phase 2 automates the export fetch.

### 8.12 Metering corrections (ENT-D11)

UM-O4 records a signed correction for a tenant, period and resource. On a closed period the correction re-closes it (§9.4): new `period_totals` revision, `UsagePeriodClosed` revision + 1, and, if `addon_consumed` rises, an additional settlement (kind `late_reclose`). A correction never lowers `addon_consumed` below what was already settled; an over-settlement is corrected by Entitlements (ENT-O5) with the correction id as reference. The correction id is what an Entitlements shortfall disposition `metering_correction` references (`disposition_ref`). Corrections on the open period adjust the counter and re-evaluate thresholds.

### 8.13 Trial usage data (UM-4, BL-OQ-32, P-4A)

`trial-usage-report` (`0 5 * * *`) builds the previous calendar month once (a later run for the same month is a no-op) into `trial_usage_reports`, before Billing's `trial-addon-report` (`0 6 * * *`) so Finance can join them by `tenant_id`. One row per tenant that was in trial at any time in the month:

| Column | Meaning |
|---|---|
| `tenant_id`, `plan_code`, `trial_profile` | From `tenant_metering` / period |
| `trial_tokens_total` | Tenant-paid tokens used while in trial (before `converted_at`) |
| `trial_profile_tokens_used`, `addon_tokens_used` | `min(U, Base)` and `A`, reported separately (P-5g) |
| `second_allocation` | `true` when the tenant was also in trial in the previous month (it received a second monthly quota by crossing a boundary, P-4) |
| `tokens_after_boundary` | Tokens used in this month by such a tenant |
| `addons_exhausted_before_conversion` | `C > 0` and `A = C` and not converted in the month |
| `converted_at` | If converted in the month |
| `tokens_by_backend` | Object `{backend: tokens}`; Finance prices it (this service prices nothing) |

The report also stores the month's P-4A metrics this service owns: share of trial tenants with a second allocation (> 10 %), share of trial tokens from such tenants (> 20 %), share of trial tenants that bought tokens and still exhausted them (> 5 %, joined with Billing's purchases), and Enterprise trials' share of trial tokens (> 25 %; Finance converts to cost). UM-O6 returns it as JSON or CSV.

---

## 9. Concurrency, Consistency, and Failure Handling

### 9.1 Per-tenant serialization

Counter updates use row-level `UPDATE … SET used_tenant = used_tenant + $n` in key order, so concurrent ingest replicas never lose an increment. Operations that read and then write a tenant's add-on state (close, settlement, correction, re-close) take `pg_advisory_xact_lock(hashtext('usage:' || tenant_id))` first, so a UM-I2 settlement and a close of the same tenant cannot compute `N` from the same `S`.

### 9.2 Idempotency summary

| Operation | Key | Mechanism |
|---|---|---|
| Usage record | `(month, call_id)` | Insert-or-nothing (UE-1) |
| Consumed bus event | `(envelope id, consumer)` | `pkg/inbox` |
| ENT-I3 call | `request_id` UUID v5 | `addon_settlements.request_id`; Entitlements dedupes on it |
| Quota event | `(tenant, period, resource, type, limit)` | `quota_event_log` PK |
| Period close | `(tenant, period_start, revision)` | `period_totals` PK; status machine |
| Render | `desired_hash` vs `acked_hash` | Only changed tenants are sent; the configuration API upserts |
| Operator mutation | `Idempotency-Key` | `idempotency_records` |

### 9.3 Ordering

SQS is unordered. `TenantEntitlementsChanged` ordering is solved by re-reading ENT-I1 and the `version` guard (USG-INV-7). Lifecycle events use envelope `time` last-writer-wins. Usage records are commutative (sums).

### 9.4 Late usage records

A record whose period is `closed` is stored with `late = true` (§8.1 step 3). `late-usage-reclose` (`20 3 * * *`) re-closes every period that has late records not yet included, if the period ended less than `LATE_RECORD_REVISION_WINDOW` (14 days, the SQS retention) ago: new `period_totals` revision with the late tokens, `UsagePeriodClosed` with `revision` + 1, and a `late_reclose` settlement for any increase of `addon_consumed`. Late records after the window are kept, counted in `commercial_usage_metering_late_records_total{beyond_window="true"}`, and left to reconciliation. Late records never change the counters of the open period or raise quota events.

### 9.5 Failure scenarios

| Failure | Behaviour |
|---|---|
| Entitlements unreachable | Renders keep the last acknowledged state (USG-INV-6); dirty tenants retry with backoff; close uses the last ENT-I1 read (older than `CLOSE_ENT_MAX_AGE` → wait and retry up to 30 min, then close with it and log); settlements stay `pending` and retry; UM-I2 returns `503` (Entitlements defers expiry) |
| Configuration API unreachable or not acknowledging | Retries with backoff; drift alert; no restore events (held) |
| Token ceiling differs from expected `V + Sc` | Telemetry and `UsageMeteringTokenCeilingMismatch` after the grace. Never overwritten (USG-INV-12). A lower ceiling holds token restores. Entitlements repairs it (§8.4.1, §20.2) |
| Token ceiling key missing | The Rate Limit Service denies `ENTITLEMENT_UNAVAILABLE` (fail-closed, §18.2.1). This service reports `kind=missing` and alerts at more than 5 min or more than 10 tenants. No restore is emitted |
| Rate-limit Valkey unreachable for the read-back | The check is skipped and `acked` is unchanged. Token restores are held. `commercial_usage_metering_ceiling_reads_total{outcome="error"}` counts it |
| Gateway rate-limit service down | Not this service's failure: the Gateway fails open (CD-57) and its SEV-2 alert fires; ingest still records usage, so the drawdown and shortfall show the effect. A service outage (fail-open, CD-57) is distinct from a missing ceiling key (fail-closed, §18.2.1); UM-OQ-16 asks the AI team to confirm both |
| Usage feed stops | `commercial_usage_metering_ingest_records_total` flat while Gateway traffic exists → `UsageMeteringFeedSilent` (SEV-2, AI team on-call); totals fill in when the feed drains |
| API counter source unreachable | Samples skipped; `api_requests` totals and events delayed; the final sample falls back to the last sample (known loss logged) |
| Database unavailable | All processes `503` / stop consuming; queues hold messages; RTO 30 min |
| Worker leader lost | Standby takes the advisory lock within `LEADER_LEASE_TTL`; in-flight applies are re-polled by `remote_revision` |
| Close job crashes | Resumes from `closing` rows; deterministic `request_id` prevents double drawdown |
| ENT-I3 `4xx` (validation) | Settlement `failed`, `UsageMeteringAddonSettlementFailed` (SEV-3); runbook §20.4 |
| Poison message | DLQ; `platform_dlq_depth` > 0 alert (SEV-3) |

### 9.6 Consistency guarantees

- Totals are eventually complete: at-least-once feed + dedupe + late re-close within 14 days.
- A tenant is never told its quota is restored while the enforcement point still refuses (USG-INV-5).
- The Gateway never enforces a lower token limit than the tenant is entitled to because of a settlement, provided Entitlements publishes `L = V + Sc` (ENT-D13, D-11). This service detects a ceiling that misses `+ S` within `CEILING_CHECK_INTERVAL` + `CEILING_MISMATCH_GRACE`.
- For API limits, skew between the Entitlements effective set and the enforced limit is bounded by event delivery + render + ack (≤ 60 s target) and, worst case, by `RESYNC_INTERVAL`. For the token ceiling, the skew is Entitlements' write latency. This service observes it and does not bound it.
- The token limit has exactly one author (Entitlements) and the counter has exactly one author (Rate Limit Service). This service writes neither (USG-INV-12).

---

## 10. Security

### 10.1 Transport and identity

Mesh mTLS for every in-cluster call (Istio `PeerAuthentication STRICT`). Inbound identity: tenant routes trust the gateway-injected `x-user-id`, `x-tenant-id`, `x-tenant-roles`; internal routes check the caller principal from `X-Forwarded-Client-Cert` against an allow-list; operator routes require `platform_operator` (CD-52, header contract HLD §11.4). Outbound to Entitlements: the service's own mTLS identity. `x-service-token` is sent in dev only, where there is no mesh (D-4 resolved rev 0.3). Every pod, including CronJob pods, runs with an Istio sidecar under ServiceAccount `commercial-usage-metering`.

### 10.2 Network policy

| Direction | Peer | Port / path |
|---|---|---|
| Ingress | Envoy Gateway (`envoy-gateway-system`, D-H2) | 8080; `/api/v1/tenants/*`, `/api/v1/operator/*` |
| Ingress | `commercial` / `commercial-entitlements`: pod label `app.kubernetes.io/name` `commercial-entitlements` (API) or `commercial-entitlements-reconciler` (`addon-expiry`, UM-I2) | 8080; `/api/v1/internal/*` |
| Ingress | `billing` / `commercial-billing` | 8080; `GET /api/v1/internal/tenants/*/usage` |
| Ingress | `monitoring` | 9090 `/metrics` |
| Egress | `commercial-entitlements` | ENT-I1, ENT-I3 |
| Egress | RDS (via PgBouncer), Valkey (own), rate-limit Valkey (read-only user, API counters) | — |
| Egress | SNS, SQS, Glue (VPC endpoints) | — |
| Egress | `iam-audit-log` | AL-5 (after admission, §10.6) |
| Egress | Rate-limit and Gateway configuration APIs (AI team / Platform edge namespaces) | §18.2 |
| Egress | S3 reconciliation bucket (read) | — |

No egress to IAM services (USG-INV-11). Istio `AuthorizationPolicy` mirrors the table; a `helm-check` CI test renders the chart and fails on any extra principal or path (as IAM's CD-19 tests).

### 10.3 Row-Level Security

§4.3. The app role has no `BYPASSRLS`; `usage_system` is used only by `sysPool` code paths, listed in `.go-arch-lint.yml` so a handler cannot import it.

### 10.4 Operator authorization

`platform_operator` re-checked in each operator handler before any database access. Mutations (UM-O2, UM-O4, UM-O5) all require a non-empty `reason` (`400 REASON_REQUIRED` otherwise) and are attributed to `x-user-id`. AuthZ Enrichment audits every operator call as `operator_access`.

What AuthZ guarantees (confirmed for UM-O1 to UM-O7, AuthZ LLD 1.55 OP-G4): `x-tenant-id` is `:id` on UM-O1, UM-O4 and UM-O5 and the nil UUID on UM-O2, UM-O3, UM-O6 and UM-O7; `x-user-id` is the operator `sub`; `x-tenant-roles` is every platform-realm role, comma-joined (AE-50), so the handler checks membership, not equality; a caller without `platform_operator` is denied `DENY_ROLE_INSUFFICIENT` and a non-UUID `:id` `DENY_MALFORMED_IDENTITY` before the request reaches this service; the query string plays no part. AuthZ does not read bodies: `reason` (`REASON_REQUIRED`) and the `platform_operator` re-check stay in this service's handlers.

### 10.5 Secrets

OpenBao via External Secrets Operator: RDS credentials (rotated quarterly), Valkey credentials, the rate-limit Valkey read-only credential, the configuration-API credentials (HLD §11.3: "Usage & Metering only"), and the interim `x-service-token` for Entitlements. None in env files, images or git.

### 10.6 Audit (AL-5)

Through `platform-audit` v0.1.2 in outbox mode (HLD §11.6):

| Entry type | When | Tenant |
|---|---|---|
| `commercial.cross_tenant_job.ran` | Every run of `period-close`, `period-close-catchup`, `late-usage-reclose`, the full resync, reconciliation, `trial-usage-report` (CD-21) | `platform_tenant` |
| `commercial.usage.corrected` (`security_3y`) | UM-O4 | The corrected tenant |

| Entry | Actor | Target | Metadata |
|---|---|---|---|
| `commercial.cross_tenant_job.ran` | `{service_account, 00000000-0000-0000-0000-0000000000c1}` (`CommercialSystemActor()`, D-30) | The job run | Job name, month, counts. `source_service` tells it apart from Billing's entries of the same type |
| `commercial.usage.corrected` | **`{user, <operator x-user-id>}`**, as every other Commercial operator action (Entitlements overrides, Billing adjustments) | `{usage_correction, <correction_id>}`, the id Entitlements cites as `disposition_ref` (§8.12) | `month`, `resource`, `delta` (signed), `reason`, `correction_id`; `shortfall_ref` and `reconciliation_finding_id` when set |

The correction entry is enqueued in the same transaction as the `usage_corrections` insert.

**Admission (UM-OQ-10, answered rev 0.3).** Audit Log admits `cluster.local/ns/commercial/sa/commercial-usage-metering` at three layers: NetworkPolicy (namespace `commercial` **and** pod label `app.kubernetes.io/name: commercial-usage-metering`), Istio principal, and application role `commercial-system`. It ships in Audit Log's next release after its PR #33 (LLD 0.42). Until that release is deployed in an environment, AL-5 refuses this service as `not_admitted` and an unknown `commercial.usage.corrected` as `skew`; entries wait in `pending_audit_entries`, nothing is lost, and the relay delivers them once the release is deployed. The go-live gate (§13.4) is `Client.Probe` returning `ProbeAdmitted` in that environment. If the probe returns `not_admitted` after Audit Log's release is deployed there, the pod's ServiceAccount or `app.kubernetes.io/name` label does not match: check the pod first, then send Audit Log the environment and the probe result. The design is agreed on both sides (Audit Log's second reply); only their release tag is outstanding. This service picks up Audit Log's regenerated `api/taxonomy.json` (vocabulary 155) for `platform-audit`'s client-side validation.

### 10.7 Data protection

No prompt or response content, no user id, no email, no card data (USG-INV-10, HLD §11.5). `capability` is truncated and never a metric label; `call_id` and `tenant_id` are never metric labels (HLD §10.2, §12.2). `TenantOffboarded.export_s3_key` and `TenantReactivated.reason` are never read into logs.

---

## 11. Observability

### 11.1 SLOs

| SLO | Target |
|---|---|
| Limit change → acknowledged at both enforcement points | ≤ 60 s p99 (HLD §3.4) |
| Ingest lag (oldest unprocessed usage message) | ≤ 60 s p99 in steady state |
| Monthly close: all periods closed and next opened | ≤ 1 h after 00:00 UTC on the 1st (HLD §3.4, confirmed here) |
| Quota event after the threshold is crossed in ingested usage | ≤ 5 s p99 (outbox) |
| UM-T1 / UM-I1 latency | ≤ 200 ms p99 |
| Availability | 99.9 % monthly |

### 11.2 Metrics (Tier 2/3, `commercial_usage_metering_*`)

Const labels `domain=commercial`, `service=commercial-usage-metering`, `environment`. No tenant id, `call_id` or `capability` label.

| Metric | Type | Labels |
|---|---|---|
| `commercial_usage_metering_ingest_records_total` | counter | `source` (`gateway`, `api_sample`), `payer` |
| `commercial_usage_metering_ingest_duplicates_total` | counter | — |
| `commercial_usage_metering_ingest_payer_missing_total` | counter | — |
| `commercial_usage_metering_ingest_rejected_total` | counter | `reason` |
| `commercial_usage_metering_ingest_lag_seconds` | gauge | — |
| `commercial_usage_metering_late_records_total` | counter | `beyond_window` |
| `commercial_usage_metering_tokens_ingested_total` | counter | `payer`, `task_class`, `plan` |
| `commercial_usage_metering_limit_render_latency_seconds` | histogram | `target` |
| `commercial_usage_metering_limit_version_drift` | gauge (max over tenants) | `target` |
| `commercial_usage_metering_render_applies_total` | counter | `target`, `outcome` |
| `commercial_usage_metering_ceiling_mismatch` | gauge (tenants currently mismatched) | `kind` (`lower`, `higher`, `missing`) |
| `commercial_usage_metering_ceiling_missing_max_age_seconds` | gauge (oldest `mismatch_since` with `kind=missing`) | — |
| `commercial_usage_metering_ceiling_reads_total` | counter | `outcome` |
| `commercial_usage_metering_quota_events_total` | counter | `type`, `resource` |
| `commercial_usage_metering_restores_held` | gauge | `resource` |
| `commercial_usage_metering_periods_overdue` | gauge | — |
| `commercial_usage_metering_period_close_duration_seconds` | histogram | — |
| `commercial_usage_metering_addon_settlements_total` | counter | `kind`, `outcome` |
| `commercial_usage_metering_addon_tokens_reported_total` | counter | `kind` |
| `commercial_usage_metering_reconciliation_delta_tokens` | gauge | `provider` |
| `commercial_usage_metering_api_sample_failures_total` | counter | — |
| `commercial_usage_metering_entitlements_requests_total` | counter | `route` (`ent_i1`, `ent_i3`), `outcome` (`ok`, `not_found` = `404 NOT_FOUND`, `client_error` = any other `4xx` incl. `405`, `unavailable`, `timeout`) |
| Platform: `platform_queue_depth`, `platform_dlq_depth`, `platform_outbox_pending_events`, `platform_event_propagation_seconds`, `platform_dependency_request_seconds`, `platform_audit_*` | library | — |

`docs/observability/metric-registry.md` is generated in CI and metric names are linted (as Entitlements).

### 11.3 Alerts (PrometheusRule)

| Alert | Condition | Severity |
|---|---|---|
| `UsageMeteringLimitPropagationSlow` | `limit_render_latency_seconds` p99 > 60 s over 15 min | SEV-2 (HLD §12.4) |
| `UsageMeteringLimitVersionDrift` | `limit_version_drift > 0` for > 5 min on any target | SEV-2 |
| `UsageMeteringLimitRenderFailing` | 5 consecutive failed applies on a target | SEV-2 |
| `UsageMeteringTokenCeilingMismatch` | `ceiling_mismatch{kind=~"lower\|higher"} > 0` for longer than `CEILING_MISMATCH_GRACE` | SEV-2 (`lower`: tenant under-served; routed to Entitlements on-call) / SEV-3 (`higher`) |
| `UsageMeteringTokenCeilingMissing` | `ceiling_missing_max_age_seconds > 300` **or** `ceiling_mismatch{kind="missing"} > 10` (UM-OQ-1 threshold) | SEV-2 (tenants are refused; Entitlements + AI team on-call) |
| `UsageMeteringIngestLag` | `ingest_lag_seconds` > 300 for 10 min | SEV-2 |
| `UsageMeteringFeedSilent` | no ingested records for 15 min while `ratelimit` traffic on the Gateway > 0 | SEV-2 (AI team + Commercial) |
| `UsageMeteringPeriodOverdue` | `periods_overdue > 0` and more than 65 min after the boundary | SEV-3 (HLD §12.4) |
| `UsageMeteringRestoreHeld` | `restores_held > 0` for 10 min | SEV-3 |
| `UsageMeteringAddonSettlementFailed` | any settlement `failed`, or `pending` > 30 min | SEV-3 |
| `UsageMeteringEntitlementsClientError` | `increase(entitlements_requests_total{outcome="client_error"}[15m]) > 0` | SEV-3 (a defect in this service's Entitlements client: wrong path, method or body) |
| `UsageMeteringReconciliationDelta` | a run with an `over_threshold` finding | SEV-3 |
| `UsageMeteringContentInFeed` | any record rejected for content fields | SEV-2 (Security) |
| `UsageMeteringPartitionMissing` | rows in `usage_events_default` | SEV-3 |
| `CommercialPurchaseNotActive` (composed with Billing, Billing §11.5) | purchase confirmed → limit acknowledged > 60 s over 10 min | SEV-2 (HLD §8.6.3) |
| Platform | any DLQ depth > 0; outbox pending > 1,000 for 10 min | SEV-3 |

### 11.4 Tracing

OTel with W3C context. Spans: `usage.ingest.batch` (no per-record spans; record count as attribute), `usage.consume TenantEntitlementsChanged` (linked to the producer span from the envelope), `entitlements.get`, `check.gateway_tokens`, `render.gateway_model_tier`, `render.ingress_api`, `render.ack_wait`, `period_close.tenant`, `entitlements.drawdown`. `tenant_id` is a span attribute, never a metric label.

### 11.5 Logging

Structured JSON through `platform-gincommon` with `trace_id`, `tenant_id`, `request_id`; `actor_id` on operator actions. Never logs record content, `export_s3_key` or `TenantReactivated.reason`.

### 11.6 Health endpoints

`/livez` (process), `/readyz` (DB pool health; for `ingest` also SQS reachability; for `worker` readiness does not depend on holding the lease), `/metrics` on 9090.

---

## 12. Configuration

| Variable | Default | Purpose |
|---|---|---|
| `SERVICE_NAME` | `commercial-usage-metering` | gincommon config, envelope `source`, audit source |
| `HTTP_PORT` / `METRICS_PORT` | `8080` / `9090` | — |
| `DATABASE_URL`, `DATABASE_SYSTEM_URL`, `DATABASE_MIGRATE_URL` | — | App, cross-tenant and migration DSNs |
| `PG_STATEMENT_TIMEOUT` / `PG_JOB_STATEMENT_TIMEOUT` | `5s` / `30s` | — |
| `VALKEY_URL` | — | Own cache |
| `APICOUNT_SOURCE` | `valkey_ent_d13` | `valkey_ent_d13` \| `none` (D-7) |
| `APICOUNT_VALKEY_URL` | — | Rate-limit Valkey, read-only user (also used by the token-ceiling reader) |
| `CEILING_CHECK_INTERVAL` / `CEILING_MISMATCH_GRACE` | `60s` / `2m` | §8.4.1 |
| `CEILING_UNLIMITED_SENTINEL` | — (UM-OQ-14) | The value Entitlements writes for an unlimited token quota |
| `API_COUNT_SAMPLE_INTERVAL` | `60s` | §8.2 |
| `ENTITLEMENTS_BASE_URL` | `http://commercial-entitlements.commercial.svc:8080` | ENT-I1, ENT-I3 |
| `ENTITLEMENTS_TIMEOUT` | `2s` | — |
| `ENTITLEMENTS_SERVICE_TOKEN` | — (OpenBao) | `x-service-token`, dev only (D-4 resolved) |
| `INTERNAL_READ_PRINCIPALS` | Entitlements, Billing principals | UM-I1 |
| `SETTLEMENT_CALLER_PRINCIPAL` | `cluster.local/ns/commercial/sa/commercial-entitlements` | UM-I2. Entitlements' API and reconciler pods share this ServiceAccount. Entitlements reaches this service at `http://commercial-usage-metering.commercial.svc:8080` (its `USAGE_METERING_BASE_URL`) |
| `RATELIMIT_CONFIG_BASE_URL`, `GATEWAY_CONFIG_BASE_URL` | — | §18.2 |
| `RENDER_DEBOUNCE` / `RENDER_BATCH_MAX` | `2s` / `500` | §8.4 |
| `RENDER_ACK_TIMEOUT` / `RENDER_ALERT_ATTEMPTS` | `30s` / `5` | §8.4 |
| `RESYNC_INTERVAL` / `RESYNC_RPS` | `15m` / `20` | §8.4 |
| `LEADER_LEASE_TTL` | `15s` | §3 |
| `QUOTA_WARNING_PCT` | `80` | §8.3 |
| `PERIOD_CLOSE_INGEST_GRACE` / `PERIOD_CLOSE_MAX_WAIT` | `2m` / `30m` | §8.6 |
| `PERIOD_OVERDUE_AFTER` | `65m` | §8.6 |
| `CLOSE_CONCURRENCY` | `8` | §8.6 |
| `CLOSE_ENT_MAX_AGE` / `CLOSE_ENT_WAIT` | `5m` / `60s` | §8.6 |
| `SETTLEMENT_MAX_INGEST_LAG` | `120s` | §8.7 |
| `LATE_RECORD_REVISION_WINDOW` | `336h` (14 days) | §9.4 |
| `MAX_FUTURE_SKEW` | `300s` | §7.3.1 |
| `INGEST_REQUIRE_PAYER` | `false` | `true` once the AI team sends `x-payer` (§7.3.1) |
| `TASK_CLASS_MAP` | AI team's published mapping | §7.3.1 |
| `RAW_USAGE_RETENTION_MONTHS` | `13` | §15 |
| `RECON_DELTA_PCT` / `RECON_DELTA_TOKENS` / `PROVIDER_MODEL_MAP` | `2` / `1000000` (FN-1, approved by Finance) / — (three-party approved map) | §8.11 |
| `GATEWAY_USAGE_QUEUE_URL`, `ENTITLEMENT_USAGE_QUEUE_URL`, `TENANT_USAGE_QUEUE_URL`, `MEMBERSHIP_USAGE_QUEUE_URL` | — | Consumers |
| `ENTITLEMENT_EVENTS_TOPIC_ARN` | — | Subscription target (D-5) |
| `SNS_TOPIC_USAGE_EVENTS_ARN`, `GLUE_REGISTRY` (`usage-events`) | — | Producer |
| `SQS_MAX_RECEIVE_COUNT` | `4` | DLQ forwarding at receive 4 |
| `OUTBOX_POLL_INTERVAL_MS` / `OUTBOX_BATCH_SIZE` / `OUTBOX_MAX_ATTEMPTS` / `OUTBOX_RETRY_BACKOFF` / `OUTBOX_MAX_RETRY_BACKOFF` | `500` / `50` / `10` / `30s` / `5m` | HLD §9.3 (UM-b) |
| `AUDIT_LOG_BASE_URL`, `AUDIT_CALLER_DOMAIN` (`commercial`), `AUDIT_SOURCE_SERVICE` (`commercial-usage-metering`), `AUDIT_DELIVERY_INTERVAL` | — | §10.6 |
| **Feature flags** | | |
| `FEATURE_LIMIT_RENDER` | `false` | Writes to the `gateway_model_tier` and `ingress_api` enforcement points. It never governs the token ceiling, which this service never writes in either mode (USG-INV-12). Off until the configuration APIs exist and AI-1 passes on a cluster. While off, desired state is computed and drift is reported, the token read-back still runs, nothing is written, and no restore is emitted |
| `FEATURE_ADDON_DRAWDOWN` | `false` | ENT-I3 calls and UM-I2. Requires EN-4 (`addon_balance` on ENT-I1); while off, `addon_consumed` is 0 and the close makes no ENT-I3 call. Must be `true` before Billing's `FEATURE_TOKEN_ADDONS=true` |
| `FEATURE_CONVERSION_RESET` | `true` | §8.8. P-6 Option B (Product, 30 Nov 2026). Must equal Entitlements' flag; `false` only as a joint rollback |
| `FEATURE_QUOTA_EVENTS` | `true` | Emit warning / exceeded / restored |

---

## 13. Deployment and Scaling

### 13.1 Helm chart resources

| Resource | Notes |
|---|---|
| `Deployment` `api` | 2 replicas, HPA 2–4 on CPU 70 %, PDB `minAvailable: 1` |
| `Deployment` `ingest` | 2 replicas, HPA 2–6 on SQS `ApproximateNumberOfMessagesVisible` of `gateway-usage-q` (KEDA `aws-sqs-queue` scaler if the platform runs KEDA; otherwise HPA on `commercial_usage_metering_ingest_lag_seconds` through prometheus-adapter), PDB `minAvailable: 1` |
| `Deployment` `worker` | 2 replicas (one active), PDB `minAvailable: 1` |
| `CronJob`s | `period-close` `0 0 1 * *`; `period-close-catchup` `5 * * * *`; `late-usage-reclose` `20 3 * * *`; `partition-maintenance` `0 1 * * *`; `trial-usage-report` `0 5 * * *`; `outbox-prune` `0 2 * * *`; `processed-events-prune` `30 2 * * *`. All `concurrencyPolicy: Forbid`, `timeZone: Etc/UTC` |
| `Job` `migrate` | pre-install / pre-upgrade hook |
| `ServiceAccount` | `commercial-usage-metering`, pod label `app.kubernetes.io/name: commercial-usage-metering` (must match exactly, HLD §5) on **every** pod: `api`, `ingest`, `worker`, the `migrate` Job and every CronJob. Workloads are told apart by `app.kubernetes.io/component`, never by `name`. Audit Log's and Entitlements' NetworkPolicies drop a pod with another name label at L4. `helm-check` fails on any pod template without both |
| `NetworkPolicy`, Istio `AuthorizationPolicy` | §10.2 |
| `HTTPRoute`, `SecurityPolicy` | Tenant route UM-T1 and operator routes on the gateway; operator routes on the `platform` JWT provider (UM-b) |
| `ServiceMonitor`, `PrometheusRule` | §11 |
| `ExternalSecret` | §10.5 |

### 13.2 Resource requests and limits

| Process | Requests | Limits |
|---|---|---|
| `api` | 100m / 128Mi | 500m / 256Mi |
| `ingest` | 200m / 192Mi | 1 / 384Mi |
| `worker` | 100m / 128Mi | 500m / 256Mi |
| Jobs | 200m / 256Mi | 1 / 512Mi |

Node class `t3.medium` per HLD §14.2.

### 13.3 Rollout

Rolling update, `maxUnavailable: 0`. The release pipeline gates on the 5xx rate after rollout (< 1 % for 2 minutes) with automatic `helm rollback`, as Billing's first release (D-H3); canary analysis on ingest lag and render latency follows with the per-namespace deploy role `github-actions-commercial-deploy` (HLD §15.4, tracked §17.2).

### 13.4 Go-live gates

| Capability | Gate |
|---|---|
| Ingest and totals | AI team topic, forwarder and schema live (CD-57, LD-104); `gateway-usage-q` subscribed |
| `UsagePeriodClosed` to Billing | Schema registered in Glue `usage-events`; Billing's contract test green (BL-OQ-24, UM-a) |
| Limit rendering (`FEATURE_LIMIT_RENDER`) | Configuration API contracts agreed (UM-OQ-11); ~~UM-OQ-1 decided~~ (closed rev 0.2); AI-1 passed on a cluster (BL-OQ-19) |
| Token restores (`llm_tokens`) | Read-only ACL user on the rate-limit Valkey (§18.3); Entitlements publishes `V + Sc` and an unlimited sentinel (UM-OQ-14, UM-OQ-15); the Rate Limit Service's fail-closed behaviour is live (UM-OQ-16) |
| Add-on drawdown (`FEATURE_ADDON_DRAWDOWN`) | EN-4 released; ENT-I3 admits this principal (D-4) |
| Trial token add-ons (Billing gate) | The two above, plus UM-1 to UM-3 and UM-5 live (`commercial-handoff-open-items-trial-addons.md`) |
| Production jobs | AL-5 admission for this principal (§10.6) |
| Operator routes | OP-G2 / OP-G4 run including UM-O1 to UM-O7 (UM-OQ-9) |

---

## 14. Testing Strategy

Layers as Entitlements: `test/unit` (mocks, no Docker), `test/postgres` (testcontainers, `-tags=integration`), `test/integration` (floci SNS/SQS/Glue, stub configuration APIs, stub Entitlements), `test/e2e` (full stack over HTTP, `-tags=e2e`).

### 14.1 Key test cases

| Area | Case | Covers |
|---|---|---|
| Ingest | Same `call_id` delivered 3 times (different message ids) counts once | USG-INV-3, UE-1 |
| Ingest | `payer=platform` adds to `used_platform` only; UM-T1 excludes it | USG-INV-4, CD-40 |
| Ingest | Missing `payer` counted as tenant and metered; `INGEST_REQUIRE_PAYER=true` → DLQ | §7.3.1 |
| Ingest | Record with `prompt` field → DLQ + alert | USG-INV-10 |
| Ingest | Record dated in a closed month → `late`, counters untouched; re-close emits revision 2 | §9.4 |
| Ingest | Concurrent batches for one tenant from two replicas → no lost increment | §9.1 |
| Quota | 79 % → none; 80 % → one warning; repeat at 85 % → nothing; 100 % → exceeded | §8.3, USG-EVT-1 |
| Quota | Exceeded, add-on bought → restore only after ack; ack timeout → held, drift alert | USG-INV-5 |
| Ceiling | Read-back equal to `V + Sc` → `acked`; token restore emitted | §8.4.1, USG-INV-5 |
| Ceiling | Settlement with a shortfall (reported 400,000, covered 250,000) → expected `V + 250,000`; read-back equal → match, not `lower` | §8.5 `Sc`, ENT-D9 |
| Ceiling | Read-back = `V` after a mid-period settlement (missing `+ S`) → `kind=lower`, restore held, alert after grace, **no write issued** | §8.4.1, USG-INV-12, D-11 |
| Ceiling | Key missing for 6 min (one tenant) and for 11 tenants at once → `UsageMeteringTokenCeilingMissing` both ways | §8.4.1 |
| Ceiling | Read-only ACL: any write command from the adapter fails in the integration test | USG-INV-12 |
| Ceiling | Unlimited tenant reads back the sentinel → match, not `missing` | UM-OQ-14 |
| Quota | Downgrade below usage → exceeded for the new limit | §8.3 |
| Quota | Unlimited token quota → no events | §8.3 |
| Render | Event with lower version than stored → skipped | USG-INV-7 |
| Render | Entitlements `503` → last acknowledged state kept, nothing written | USG-INV-6 |
| Render | Suspended → frozen; reactivated → rendered; offboarded → removed | §8.9 |
| Render | `api_rate_limit_rps` null from ENT-I1 → rejected, alert (never rendered) | CD-2 |
| Add-on | Worked example of §8.5, row by row | §8.5 |
| Add-on | Settlement then close → close reports `N = 0`; `addon_consumed = 400,000` | §8.5, §8.7 |
| Add-on | Close crash after commit before ENT-I3 → catch-up sends the same `request_id` | USG-INV-8 |
| Add-on | Upgrade after add-on use → `A` drops, `S` kept (UM-D1) | §8.5 |
| Add-on | Trial tenant: base = trial profile; drawdown reported | UM-1, UM-2 |
| Close | 50 tenants close in < 5 min against stubs; resumable from `closing` | §8.6 |
| Close | Watermark not reached in 30 min → close with `ingest_complete=false`; late re-close later | §8.6 step 2 |
| Close | `UsagePeriodClosed` validates against Billing's consumed schema (contract test) | BL-OQ-24 |
| Conversion | Both values of `FEATURE_CONVERSION_RESET`; with `true`, paid-part drawdowns carry `period_start = converted_at` = envelope `time`, and the expected ceiling after conversion is `V` plus the paid part's `Sc` only | §8.8 |
| Purge | `TenantMembershipsPurged` deletes raw and operational rows, keeps `period_totals`, settlements, corrections | §15.2 |
| API | UM-T1 role and tenant checks; `activation.active` false until ack | §5.4 |
| RLS | App role cannot read another tenant's rows; `usage_system` used only from sysPool paths | §4.3 |

### 14.2 CI gates

`go-arch-lint`; `golangci-lint`; unit coverage floor 80 % on `core/service`; `schema-gov validate`, `diff`, `extract --check`; Swagger drift; metric-name lint; `helm-check` (ServiceAccount, labels, NetworkPolicy and AuthorizationPolicy principals); migration up/down test; consumer contract tests against the AsyncAPI of Entitlements, Realm Provisioner, Core and the AI team's usage schema; Billing's contract test for `UsagePeriodClosed` runs against this repository's AsyncAPI.

---

## 15. GDPR, Data Lifecycle, and Compliance

### 15.1 Personal data inventory

No personal data is stored. `tenant_id` identifies an organisation. Usage records carry no user id, prompt or response (HLD §11.5). `correlation_id` is a technical id. `operator_id` on corrections and runs is staff data, kept with the record.

### 15.2 Tenant purge (`TenantMembershipsPurged`)

In one transaction per tenant (inbox-guarded):

| Data | Action |
|---|---|
| `usage_events` rows of the tenant | Deleted (all partitions) |
| `usage_counters`, `usage_periods` (open and closed), `limit_sync_state`, `quota_event_log`, `tenant_metering` | Deleted |
| Rendered configuration | Removed from each rendered target (`LimitRenderer.Remove`), if still present. The token ceiling is Entitlements' to delete (F1) |
| `period_totals`, `addon_settlements`, `usage_corrections` | **Kept** — financial records, indefinitely (CD-14, HLD §13.3) |
| Purge tombstone | `tenant_id` and `purged_at` in `purged_tenants` (global), so records arriving later are dropped, not re-metered |

### 15.3 Retention

| Data | Retention |
|---|---|
| `usage_events` | `RAW_USAGE_RETENTION_MONTHS` (13) months, then the monthly partition is detached and dropped by `partition-maintenance` (optionally exported to S3 first, HLD §13.2); 13 months covers the 12-month add-on expiry window plus a reconciliation month |
| `usage_counters`, `quota_event_log`, `limit_sync_state` | Life of the tenant |
| `period_totals`, `addon_settlements`, `usage_corrections`, `reconciliation_*`, `trial_usage_reports` | Indefinitely (CD-14) |
| `outbox_events` / `processed_events` | 8 days / 14 days |

### 15.4 Data residency

All data in the active region (Mumbai `ap-south-1` today; UAE later), as HLD §13.3. `residency` on usage records is stored as received and not used for any decision (CD-37).

---

## 16. Open Questions and Sign-off Register

### 16.1 Open items

| # | Item | Owner | Blocks |
|---|---|---|---|
| ~~UM-OQ-1~~ | **Closed rev 0.2: ENT-D13 adopted** (§16.2) | Commercial TL + AI team | — |
| ~~UM-OQ-2~~ | **Closed rev 0.5:** Entitlements documented ENT-I3 as built (#21). Several drawdowns per period, idempotent on `request_id`, as §18.1.2 | Entitlements | — |
| ~~UM-OQ-3~~ | **Closed rev 0.3** (Entitlements #17): ENT-I3 admits only `commercial-usage-metering` by principal (D-4). This service must run with an Istio sidecar before #17 reaches staging or prod | Entitlements | — |
| ~~UM-OQ-4~~ | **Closed rev 0.5 (Commercial TL):** topic `entitlement-events`, queue `entitlement-usage-q` (D-5). Applied in Entitlements #26 | Commercial TL | — |
| UM-OQ-5 | **Entitlements side built and merged** (#19, `FEATURE_ADDON_EXPIRY_SETTLEMENT` off; key per attempt, §8.7). Remaining: this service serves UM-I2 with `FEATURE_ADDON_DRAWDOWN` on and confirms it per environment | Usage & Metering | Correct mid-month expiry |
| ~~UM-OQ-6~~ | **Closed rev 0.3** (Platform edge, with CD-61): counter schema confirmed, read-only user issued, retention ≥ 7 days after month end, direct read preferred (§18.3). PE-1 agreed: if CD-60 is shared, the one principal also reads the token ceilings and retention covers the token counters. Only the CD-60 sizing outcome is outstanding | Platform edge | — |
| ~~UM-OQ-7~~ | **Closed rev 0.3: UM-D1 confirmed by Finance and Product**, no change (§8.5) | Commercial (Product, Finance) | — |
| ~~UM-OQ-8~~ | **Closed rev 0.3: Product chose Option B, reset at conversion (P-6).** Entitlements resets (UM-OQ-1); both services enable `FEATURE_CONVERSION_RESET` (§8.8) | Product | — |
| UM-OQ-9 | Add UM-O3 to UM-O7 to the IAM gateway operator-route catalogue and AuthZ's OP-G4 test; operator routes on provider `platform` (UM-b). **AuthZ half done rev 0.3** (branch `test/usage-metering-op-g4`, AuthZ LLD 1.55, not yet merged): no code change, the `/api/v1/operator/` prefix already gives UM-O1 to UM-O7 the header contract; unit and e2e tests pin allow, role-deny and malformed-tenant-deny for all seven. Platform edge accepted UM-O3 to UM-O7 into the gateway route catalogue on the `platform` JWT provider (30 Nov 2026). **OP-G2 scheduled** (PE-2, 30 Nov 2026). Sequence: catalogue to development → AuthZ policy publication for UM-O3 to UM-O7 → OP-G4 through the gateway → test/integration → pre-production → production after OP-G2. Remaining: Platform edge's dated rollout schedule (next gateway planning update) and the run itself | Commercial + IAM (AuthZ) + Platform edge (OP-G2) | Operator routes |
| UM-OQ-10 | Audit Log: admit `cluster.local/ns/commercial/sa/commercial-usage-metering` to AL-5; confirm `commercial.cross_tenant_job.ran`; add `commercial.usage.corrected` (tier `security_3y`). **Answered rev 0.3:** all three built (Audit Log LLD 0.42, unreleased); actor and target agreed (§10.6). Remaining: the release tag | IAM (Audit Log) | Production jobs; UM-O4 |
| UM-OQ-11 | **Ingress half agreed rev 0.3** (Platform edge, §18.2); the Gateway allow-list half is open with the AI team. Configuration API contracts for the ingress rate-limit service (API budget and rate; tokens no longer, UM-OQ-1) and the Gateway model allow-list, including the acknowledgement endpoint and the representation of "unlimited" (§18.2) | AI team | `FEATURE_LIMIT_RENDER` |
| UM-OQ-12 | Usage feed: topic name and schema (LD-104), `x-payer` sent (CD-40), `x-correlation-id` on long-form calls (Worker Pool), batching format, forwarder ownership (CD-57) | AI team | Production ingest; `INGEST_REQUIRE_PAYER` |
| UM-OQ-13 | Provider usage export format and delivery for reconciliation. **Decided by Finance rev 0.3** (§8.11): Bedrock CUR, CSV, Finance Operations by the 5th, manual only as contingency. Closes when (1) one full month's sample export is in the bucket, (2) `PROVIDER_MODEL_MAP` is documented and approved by Finance, Usage & Metering and the AI team, (3) a successful UM-O2 run on that sample is demonstrated. The CSV's exact column names come with the sample | Finance + AI team + Usage & Metering | UM-O2 |
| UM-OQ-14 | **Explicit unlimited ceiling (D-11).** **Entitlements half built rev 0.4** (#16, merged, unreleased): the string `unlimited` is written and refreshed like any value. **Remaining (AI team):** the Rate Limit Service treats the sentinel as no limit and an absent key as `ENTITLEMENT_UNAVAILABLE` (with UM-OQ-16) | AI team | Rate Limit Service fail-closed go-live; token restores for unlimited tenants |
| ~~UM-OQ-15~~ | **Closed rev 0.4: built by Entitlements** (#16, merged, unreleased; ENT-D13a/b): ceiling `V + Sc` with covered drawdowns, rewritten on every listed trigger, reset at rollover and at conversion (ENT-D13e), retried writes. Release tag owed (go-live dependency, §16.6) | Entitlements | — |
| **UM-OQ-16** | **Rate Limit Service fail-closed contract (§18.2.1).** The AI team confirms: on a missing ceiling, one immediate refresh and re-read; if it is still missing, deny with `ENTITLEMENT_UNAVAILABLE` (retryable) and emit a metric. This is distinct from CD-57 fail-open when the rate-limit service itself is down | AI team | Token restores (§13.4) |

### 16.2 Items from other registers closed or answered by this LLD

| Item | Where it was raised | Answer |
|---|---|---|
| **UM-OQ-1** — single writer of the Gateway token limit (D-1) | This LLD rev 0.1; Commercial TL + AI team | **ENT-D13 adopted (`FEATURE_LIMIT_RENDER` scope reduced accordingly).** Entitlements is the only writer of the Gateway token ceiling in Valkey. It computes the period allowance, adds settled add-on tokens (`V + Sc`, §8.5), and rewrites on subscription start, plan change, add-on settlement, trial conversion, renewal and correction. It resets at rollover and conversion. The Rate Limit Service is the only writer of the consumption counter (`INCR`) and enforces `usage ≤ ceiling`. Usage & Metering checks the published ceiling against its expected value and alerts on mismatch. It never overwrites (§8.4.1, USG-INV-12). A missing ceiling is fail-closed: `ENTITLEMENT_UNAVAILABLE`, retryable, alert at more than 5 min or more than 10 tenants (§18.2.1). Follow-ups: UM-OQ-14 to UM-OQ-16. **Recorded in HLD v0.73 as CD-62** (§10.2, §17.1, §17.16): *"ENT-D13 is the authoritative token-limit model. Entitlements is the sole writer of Gateway token ceilings in Valkey. The Rate Limit Service is the sole writer of token-consumption counters and enforces consumption against the Entitlements-authored ceiling. Usage & Metering provides reconciliation and reporting only and does not modify entitlement ceilings."* |
| **BL-OQ-24 / UM-a** — `UsagePeriodClosed` payload | Billing LLD §16, cross-team list §10 | Confirmed (§7.2.4); register in Glue `usage-events` at first release |
| **UM-b** — operator provider, outbox budget, system actor | Cross-team list §10 | Adopted (§3.3, §7.2.1, §13.1) |
| **UM-1** — trial drawdown | Trial add-on hand-off | §8.5 (trial base first, then packs FIFO in Entitlements) |
| **UM-2** — trial combined limit | Trial add-on hand-off | §8.4 step 3, §8.5 |
| **UM-3** — month boundary, no pro-rating | Trial add-on hand-off, P-4 | §8.6; each month gets its own quota; recorded in the trial report (`second_allocation`) |
| **UM-4** — trial-cost data | Trial add-on hand-off, BL-OQ-32 | §8.13, UM-O6 |
| **UM-5 / EN-4** — `addon_balance` shape | Entitlements reply, Billing open items | **Confirmed:** `limits.llm_token_quota_monthly.addon_balance`, integer ≥ 0, already included in `value`, omitted when 0 (§18.1.1). `base = value − addon_balance` |
| **P-5 Usage & Metering** (HLD §17.2) | HLD | §8.5, §8.13 |
| **ENT-D11 metering corrections** (HLD §17.2) | HLD | UM-O4, §8.12; `correction_id` is the `disposition_ref` |
| **HLD §3.4 rollover target** ("confirm in the Usage & Metering LLD") | HLD | Confirmed, §11.1 |

### 16.3 Decisions taken in this LLD (approved)

| # | Decision |
|---|---|
| UM-D1 | Add-on consumption uses the base at computation time for the whole period; reported amounts are never reduced (§8.5). **Confirmed by Finance and Product, 30 Nov 2026** |
| UM-D2 | Token limit = ENT-I1 value + **covered** add-on tokens drawn this period (`V + Sc`, §8.5; covered, not reported, so a shortfall gives no headroom). Since UM-OQ-1, Entitlements publishes it and this service uses it as the expected value for the read-back check. **Approved by the Commercial TL, 30 Nov 2026** |
| UM-D3 | Suspended tenants are frozen, not rendered to zero (§8.9). **Approved by the Commercial TL, 30 Nov 2026** |
| UM-D4 | Conversion restore is `cause: window_reset` with `detail: conversion` (no enum change, §7.2.3). **Approved by the Commercial TL, 30 Nov 2026** |
| UM-D5 | Late records re-close a period as a new revision within 14 days (§9.4). **Approved by the Commercial TL, 30 Nov 2026** |
| UM-D6 | Usage & Metering performs the mid-period ENT-I3 call itself (UM-I2), so all add-on reporting has one author (§8.7). **Approved by the Commercial TL, 30 Nov 2026** |
| UM-D7 | No Temporal: the month close is a resumable CronJob with a bounded worker pool (§3). **Approved by the Commercial TL, 30 Nov 2026** |

### 16.4 Sign-off

**Approved 30 November 2026.** The Commercial TL reports all requested reviews complete and no approval blockers.

| Approver | Scope | Status |
|---|---|---|
| Commercial TL (CD-4) | Whole document; UM-D2 to UM-D7; UM-OQ-4 | **Approved**, 30 Nov 2026 |
| AI team | §7.3.1, §8.4, §8.4.1, §18.2, §18.2.1, §18.4, UM-OQ-11, UM-OQ-12, UM-OQ-14, UM-OQ-16, CD-60 | **Review complete**, 30 Nov 2026. Implementation tracked in §16.6 |
| Platform edge | §8.2, §10.4 (routes), §18.2 (ingress), §18.3, §20.7, UM-OQ-6, UM-OQ-9, UM-OQ-11 | **Agreed** (response; PE-1, PE-2) |
| Entitlements | §8.4.1, §8.5, §8.7, §8.8, §18.1, UM-OQ-2 to UM-OQ-5, UM-OQ-14, UM-OQ-15 | **Review complete**; code on `main` checked (rev 0.5) |
| Billing | §7.2.4 | **Review complete** |
| Finance | UM-D1, §8.11, §8.13, FN-1 | **Agreed** |
| Product | UM-D1, §8.8 (P-6) | **Agreed** |
| IAM Audit Log | §10.6 | **Agreed** |
| IAM AuthZ Enrichment | §10.4 (operator headers) | **Agreed** |

### 16.5 Risks and assumptions

| # | Risk / assumption | Mitigation |
|---|---|---|
| UM-RISK-1 | The Gateway enforces a different token number from the one the tenant is entitled to (for example a lost best-effort write, or a ceiling without `+ S`) | UM-OQ-1 closed (one writer). The read-back check (§8.4.1) alerts. Entitlements repairs (UM-OQ-15) |
| UM-RISK-6 | Fail-closed on a missing ceiling refuses legitimate tenants: unlimited tenants if the Rate Limit Service does not read the sentinel, or if fail-closed goes live before Entitlements #16 is deployed; a key expired at the 32-day TTL; Valkey eviction or failover; a provisioning race | Go-live order: Entitlements #16 deployed → AI team reads the sentinel and sets `noeviction` → fail-closed on (UM-OQ-14, UM-OQ-16); Entitlements' TTL refresh (R-1); `noeviction` on the rate-limit Valkey; `UsageMeteringTokenCeilingMissing` |
| UM-RISK-2 | The usage feed loses records (collector restart, forwarder bug) | Disk queue + SQS; reconciliation; `UsageMeteringFeedSilent`; corrections |
| UM-RISK-3 | Month close and ingest compete at 00:00 with all 50 (later thousands of) tenants | Watermark wait, bounded pool, resumable close (§21) |
| UM-RISK-4 | `payer` not sent at launch: platform-initiated calls count against tenants | Counted metric; `INGEST_REQUIRE_PAYER` once sent; corrections if needed |
| UM-RISK-5 | API totals lose up to one sampling interval at the boundary (D-7) | Reference-only (nothing priced); UM-OQ-6 |
| A-1 | The configuration APIs can report a revision as active per replica | **Confirmed for the ingress** (Platform edge, UM-OQ-11: `active_everywhere`). Still an assumption for the Gateway allow-list API (AI team, UM-OQ-11). Without it, restore cannot honour HLD §8.6.1 |

### 16.6 Implementation and deployment dependencies

The sign-off conditions of rev 0.4 are met: the TL decisions are taken, the reviews are complete and the HLD PRs are merged. These items remain, all tracked in the release plan:

| # | Dependency | Owner |
|---|---|---|
| **P-6 in Entitlements** | **Found rev 0.5.** Set `FEATURE_CONVERSION_RESET=true` in Entitlements (`deploy/helm/values.yaml` still `"false"`), and mark P-6 decided in ENT-D13e. Asked in `usage-metering-note-to-entitlements-p6-conversion-reset.md`. Must be on before this service's first deploy (§8.8) | Entitlements |
| Releases | Release tags per environment for Entitlements #16 (UM-OQ-14/15), #19 (ENT-D8), #20 (EN-4), #21 (ENT-I3 fix), #22 (`409` mapping). All are merged; no tag yet | Entitlements |
| UM-OQ-11, UM-OQ-12, UM-OQ-14, UM-OQ-16, CD-60 | Allow-list API, usage feed, sentinel reading, fail-closed, shared deployment sizing. Fail-closed order: Entitlements #16 deployed → sentinel read and `noeviction` → fail-closed on | AI team |
| UM-OQ-5 | Serve UM-I2; confirm per environment | Usage & Metering |
| UM-OQ-9 | Gateway catalogue deployed; OP-G4 through the gateway (OP-G2, scheduled) | Platform edge + AuthZ |
| UM-OQ-10 | Audit Log release tag; `ProbeAdmitted` per environment | Audit Log |
| UM-OQ-13 | Sample month, approved `PROVIDER_MODEL_MAP`, demonstrated UM-O2 run | Finance + AI team + Usage & Metering |

---

## 17. Appendix — Error Taxonomy

| `errorCode` | Status | Route(s) | Meaning |
|---|---|---|---|
| `VALIDATION_FAILED` | 400 | all | Body or parameter invalid (`validationErrors`) |
| `INVALID_MONTH` | 400 | UM-O1, UM-O2, UM-O6 | `month` not `YYYY-MM` or in the future |
| `REASON_REQUIRED` | 400 | UM-O2, UM-O4, UM-O5 | Missing or empty `reason` |
| `CORRECTION_BELOW_ZERO` | 400 | UM-O4 | Correction would take a total below zero |
| `INSUFFICIENT_ROLE` | 403 | tenant, operator | Role missing |
| `TENANT_MISMATCH` | 403 | tenant, operator | `x-tenant-id` ≠ `:id` |
| `CALLER_NOT_ADMITTED` | 403 | internal | mTLS principal not allowed |
| `TENANT_NOT_METERED` | 404 | UM-T1, UM-I1, UM-O1 | No period yet |
| `PERIOD_NOT_FOUND` | 404 | UM-O1, UM-O4 | No such period |
| `RUN_NOT_FOUND` | 404 | UM-O3 | — |
| `METHOD_NOT_ALLOWED` | 405 | all | Known route, wrong method (gin `HandleMethodNotAllowed`) |
| `RUN_EXISTS` | 409 | UM-O2 | Same month and source already run |
| `IDEMPOTENCY_KEY_REUSED` | 409 | mutating routes | Same key, different body |
| `DB_UNAVAILABLE` | 503 | all | Database unreachable |
| `ENTITLEMENTS_UNAVAILABLE` | 503 | UM-I2, UM-O5 | ENT-I1 / ENT-I3 failed |
| `INGEST_BEHIND` | 503 | UM-I2 | Ingest lag above the settlement bound |

---

## 18. Integration Details

### 18.1 Entitlements

#### 18.1.1 ENT-I1 — `GET /api/v1/internal/tenants/:id/entitlements`

Read as built (Entitlements LLD §5.4): `tenant_id`, `version`, `plan_code`, `cause`, `state` (`active` | `read_only` | `suspended`; the as-built trial example shows `trial`, which this service treats as `active`), `feature_flags`, `model_tier`, `limits` (five keys, `{value}` each, the fifth being `tender_limit`), `trial_profile`, `addon_eligibility`, `computed_at`. This service reads only `version`, `state`, `plan_code`, `trial_profile`, `model_tier`, `limits.llm_token_quota_monthly`, `limits.api_request_budget_monthly`, `limits.api_rate_limit_rps`, and ignores unknown fields.

**Requested addition (EN-4, confirmed here as UM-5):**

```json
"llm_token_quota_monthly": {"value": 6000000, "addon_balance": 1000000}
```

`addon_balance`: integer ≥ 0, the sum of `remaining_tokens` of the tenant's `active` packs, already included in `value`; omitted when 0; absent on every other key; absent when `value` is `null`. Additive, no AsyncAPI change (Entitlements' reply). This service computes `Base = value − addon_balance`.

**Built** (Entitlements #20, LLD 1.34). The balance is stored with the snapshot, so it carries the same `version` as `value`. A change to the balance alone produces a new version, and `TenantEntitlementsChanged.changed_keys` then lists `llm_token_quota_monthly` even when its `value` is unchanged. This service re-reads ENT-I1 on any such event (§7.3.2), so nothing changes here. ENT-T1 returns the same field. The consumer test uses the OpenAPI `minimum: 0`.

Timeout 2 s; `404` (unknown tenant, by `errorCode`), `405` and `503` handled as §8.4 step 2.

Entitlements' error codes are generic per HTTP status (gincommon), not per cause: `400 BAD_REQUEST` or `VALIDATION_FAILED`, `401 UNAUTHORIZED`, `403 FORBIDDEN`, `404 NOT_FOUND`, `409 CONFLICT`, `500 INTERNAL_ERROR`, `503 SERVICE_UNAVAILABLE`; router level `404 ROUTE_NOT_FOUND` and `405 METHOD_NOT_ALLOWED` (with `Allow`). Match on `errorCode`, never on `type` (shared by `NOT_FOUND` and `ROUTE_NOT_FOUND`) or `detail` (free text).

#### 18.1.2 ENT-I3 — as built

`POST /api/v1/internal/tenants/:id/entitlements/drawdown` (`router.go`), body (`RecordDrawdownBody`, `dto.go`):

```json
{"limit_key": "llm_token_quota_monthly", "tokens_consumed": 400000,
 "period_start": "2026-11-01T00:00:00Z", "request_id": "6f9c1b2e-…"}
```

- `tokens_consumed` must be `> 0`: this service never calls with 0 (`N = 0` → no call).
- `request_id` is the idempotency key (`GetByRequestID`); a repeat returns the stored drawdown. There is no per-period uniqueness, so this service's deterministic `request_id` (§8.6 step 4) is what prevents a double drawdown.
- `201` with `{id, tenant_id, limit_key, tokens_consumed (covered), period_start, request_id, recorded_at}`. A shortfall is recorded by Entitlements (ENT-D9) and is not an error; `tokens_consumed` in the response is the covered amount.
- Entitlements then recomputes, rewrites the token ceiling (`V' + S'`, ENT-D13) and publishes `TenantEntitlementsChanged {cause: addon_change}` (ENT-D15). That event drives the re-render of the other targets and the ceiling read-back.
- **Fixed by Entitlements (reported 30 Nov 2026):** before the fix every ENT-I3 call failed against the database, so the endpoint never recorded a drawdown. Nothing called it (`FEATURE_ADDON_DRAWDOWN` off, this service not built), so no drawdown or ceiling `Sc` was lost. `FEATURE_ADDON_DRAWDOWN` requires an Entitlements release that contains the fix in that environment.
- A replayed `request_id` answers `201` with the recorded drawdown, never an error, including two concurrent calls with the same id.
- **Retryable, always with the same `request_id`:** `409 CONFLICT` (a concurrent change to a pack), any `5xx` and timeouts. A new `request_id` on retry would record the consumption twice (USG-INV-8). Until Entitlements PR #22 is released, a concurrent pack change answers `500 INTERNAL_ERROR` instead of `409`; the same rule covers it.
- **Non-retryable:** `400`, `401`, `403`, `404` and `405`. The settlement row becomes `failed` and raises `UsageMeteringAddonSettlementFailed` (§4.2.6, §20.4). `401`/`403` mean the caller principal is not admitted (D-4, sidecar); `404`/`405` mean a wrong path or method.
- Headers: `x-service-token` (dev only, D-4), `x-tenant-id: <id>`, `Idempotency-Key: <request_id>`, `x-correlation-id`, `traceparent`.

#### 18.1.3 `TenantEntitlementsChanged`

§7.3.2. Thin notification; never used as data (HLD §9.3).

### 18.2 Enforcement-point configuration APIs (proposed contract, UM-OQ-11)

HLD §10.2 decides configuration rewrite (CD-58) and §11.3 names "the Model Gateway and Envoy rate-limit configuration API" with credentials held by this service only. **Since UM-OQ-1, configuration rewrite covers the ingress API budget and rate and the Gateway model allow-list only. The token limit is the ENT-D13 ceiling (§18.2.1).** The contract below is what the `ratelimitconfig` adapter needs. The AI team (allow-list) and Platform edge (ingress) own the services behind it. The rate-limit service must run with `RUNTIME_WATCH_ROOT=false` (the setting under which a change applied in 0.3 s, HLD §10.2).

| Operation | Request | Response |
|---|---|---|
| Upsert tenant entries | `PUT /v1/{domain}/tenants` with `[{tenant_id, rps, budget|null}]` (API), `[{tenant_id, tier}]` (allow-list); `Idempotency-Key` | `202 {revision}` |
| Remove tenant | `DELETE /v1/{domain}/tenants/{tenant_id}` | `202 {revision}` |
| Revision status | `GET /v1/{domain}/revisions/{revision}` | `{revision, replicas: [{id, active_revision}], active_everywhere: bool}` |
| Read back | `GET /v1/{domain}/tenants/{tenant_id}` | The entry as the enforcement point holds it |
Rules the adapter relies on: an upsert is idempotent; an entry with `budget: null` means **no API budget** and is explicit, never the absence of an entry; a tenant with **no entry** is refused (default descriptor 0) — never unlimited and never a plan default; `rps` is always finite; the window is the UTC calendar month (HLD §10.2 "supported by flag"). The counter-reset operation is gone: since UM-OQ-1 the token counter reset at conversion belongs to Entitlements (§8.8). **Ingress domain agreed by Platform edge (UM-OQ-11, 30 Nov 2026)**, as written above:
- All four operations are accepted, and every rule is confirmed, including `RUNTIME_WATCH_ROOT=false`.
- A revision is active only when every rate-limit replica reports it. `GET /v1/ingress/revisions/{revision}` returns `active_everywhere: true` at that point, and this service treats that as the acknowledgement for `TenantQuotaRestored` (A-1).
- `revision` is an integer, for example `451`. It is stored as text in `render_applies.remote_revision`, so the allow-list API can use another form.

The `gateway` domain (model allow-list) is still to be agreed with the AI team.

If the platform cannot expose such an API, the fallback is a ConfigMap rewrite by this service with read-back from the rate-limit service's debug endpoint — it needs cross-namespace RBAC and is not preferred.

#### 18.2.1 Gateway token ceiling (ENT-D13, UM-OQ-1) — contract this service relies on

| Party | Key | Operations |
|---|---|---|
| Entitlements (only writer) | `quota:tenant:{tenant_id}:llm_token_quota_monthly` | `SET` the value `V + Sc` (an integer) or the unlimited sentinel (UM-OQ-14). Rewritten on subscription start, plan change, add-on settlement, trial conversion, renewal and correction. `S` reset at month rollover. Deleted only at offboarding (F1). TTL refreshed (R-1) |
| Rate Limit Service (only counter writer) | `quota:usage:{tenant_id}:llm_token_quota_monthly:{YYYY-MM}` | Atomic `INCR` and compare with the ceiling. Never writes the ceiling |
| Usage & Metering | both | `GET` / `MGET` only (§8.4.1). Never writes either key |

**Missing ceiling (ENT-RISK-1): fail-closed.** A missing ceiling is an infrastructure or configuration fault. It never means the tenant may consume without limit. If the Rate Limit Service finds no ceiling key:

1. It refreshes once immediately: it drops any local cache and re-reads Valkey.
2. If the key is still missing, it **denies** the call with reason `ENTITLEMENT_UNAVAILABLE` as a retryable error, and counts the denial in a metric.
3. Alert when the ceiling is missing for more than 5 minutes **or** for more than 10 affected tenants. This service raises the same condition independently as `UsageMeteringTokenCeilingMissing` (§11.3).

Fail-open would allow unlimited spend, abuse during provisioning races, and quota bypass after key eviction. Fail-closed has two preconditions. The unlimited sentinel must exist, so that "absent" means only "fault" (UM-OQ-14). The ceiling must outlive its TTL for a stable tenant, which Entitlements' R-1 refresh provides (UM-RISK-6). This rule is distinct from CD-57: when the rate-limit service itself is unreachable, the Gateway fails open.

### 18.3 Ingress API counter source and ceiling reader (D-7, UM-OQ-6)

Phase 1 adapter `valkey_ent_d13`: read-only `MGET` of `quota:usage:{tenant_id}:api_request_budget_monthly:{YYYY-MM}` (the ENT-D13 key schema in Entitlements' `valkey/cache.go`) on the rate-limit Valkey. The same read-only ACL user reads the token ceilings for §8.4.1: `+mget +get ~quota:usage:* ~quota:tenant:*:llm_token_quota_monthly`, and no write command. If Platform edge's rate-limit service keeps its own key schema, only this adapter changes.

**Agreed with Platform edge (UM-OQ-6, CD-61, 30 Nov 2026):**
- **Schema:** confirmed. A future change comes with a compatibility period and an adapter update; keys are never changed in place.
- **Access:** an OpenBao-managed read-only credential. Platform edge offered `+get +mget ~quota:usage:*`. If CD-60 settles on the shared deployment, one principal serves both reads, so it must also carry `~quota:tenant:*:llm_token_quota_monthly` for the ceiling read-back (§8.4.1). **Agreed by Platform edge (PE-1, 30 Nov 2026)** for the shared outcome. If CD-60 ends with separate deployments, Platform edge keeps `+get +mget ~quota:usage:*` and the AI team issues the ceiling read on its own Valkey. Until the credential is issued, the ceiling check reports `ceiling_reads_total{outcome="error"}` and raises no mismatch.
- **Retention:** counters stay readable for at least 7 days after month end. Cleanup may follow. Entitlements' M−2 delete is unchanged. Platform edge confirmed (PE-1) that this covers every monthly counter on the shared Valkey, `api_request_budget_monthly` **and** `llm_token_quota_monthly`. If CD-60 is shared, AI-V3 is satisfied.
- **Source:** the direct read stays the Phase 1 source. Platform edge prefers it to the access-log feed.

### 18.4 AI team usage feed (CD-11, CD-57)

§7.3.1. The AI team owns production, schema, delivery and monitoring; this service owns ingestion, dedupe, totals and reconciliation. Schema changes are agreed with Commercial before they ship; this repository pins a copy of the schema in `api/asyncapi.yaml` and a contract test fails on an incompatible change.

### 18.5 Billing

Consumes `UsagePeriodClosed` on `usage-billing-q` (§7.2.4). May call UM-I1 (B-O7 last periods; purchase activation is the usage API's to show, Billing §8.7). The composed alert `CommercialPurchaseNotActive` uses this service's `limit_render_latency_seconds` (Billing §11.5).

### 18.6 Retrieval & Generation, Notification, Audit Log

`TenantQuotaRestored` on `usage-rag-q` (AI team; until the Worker Pool's workflow client exists, those messages park in the DLQ and the AI team redrives them, HLD §8.6.1). Notification on `usage-notification-q`. Audit Log on `usage-audit-q` (all four types already filtered, HLD §9.1.1) and AL-5 (§10.6).

### 18.7 Contract tests

| Contract | Test |
|---|---|
| ENT-I1 (as built + `addon_balance`) | Consumer test against Entitlements' OpenAPI; fails on a removed field |
| ENT-I3 (as built) | Consumer test of path, body and `201`; idempotent replay. **Plus an integration test against an Entitlements container with its migrated database** (testcontainers): a drawdown returns `201`, a replay returns the same drawdown, and the ceiling key then holds `V + Sc`. A stub-only test would not have caught the database failure Entitlements fixed. Also: two concurrent calls with one `request_id` both get `201` and one drawdown. The harness creates the database roles `commercial_entitlements_app` and `entitlements_app` before Entitlements' migrations run (their `scripts/init-db.sql`) |
| `TenantEntitlementsChanged`, RP lifecycle payloads, `TenantMembershipsPurged` | Consumed schemas copied from producers' AsyncAPI, validated in CI |
| AI usage record | Pinned schema; sample payloads from the AI team's spike |
| `UsagePeriodClosed` | Billing's consumer test runs against this repository's AsyncAPI |
| Configuration APIs | Stub server in `test/integration`; replaced by the owners' contract once UM-OQ-11 closes |
| ENT-D13 ceiling key | Key name and value encoding (integer, unlimited sentinel) pinned against Entitlements' `valkey/cache.go`. Valkey test container with the read-only ACL user |

---

## 19. Migration Strategy

### 19.1 Schema

`golang-migrate`, numbered `NNNNNN_name.{up,down}.sql`, two-release backward-compatible changes only; partitions are created by `partition-maintenance`, not by migrations, after `000001`.

### 19.2 First deployment

1. Create queues, DLQs, subscriptions, topic `usage-events`, Glue registry and schema versions (`deploy/messaging`).
2. Deploy with `FEATURE_LIMIT_RENDER=false`, `FEATURE_ADDON_DRAWDOWN=false`. Ingest starts; totals and quota events run; the worker computes desired state and reports drift without writing.
3. **Bootstrap**: the worker's first full resync creates `tenant_metering` for every tenant Entitlements knows — Entitlements provides no tenant list to this service, so the bootstrap list comes from an operator-supplied file of tenant ids (`cmd/jobs --job=bootstrap --file=…`) and thereafter from events and usage. (Asking Entitlements for a list route is an alternative; UM-OQ-2 thread.)
4. The current month's counters start at the deployment moment. Until the first full month closes, `UsagePeriodClosed` for the deployment month carries `ingest_complete: false` and a partial `tokens_total`; Billing stores it for reference.
5. Before turning on rendering, compare desired state with each target's read-back for every tenant and resolve the differences. Token-ceiling differences go to Entitlements to fix. Then set `FEATURE_LIMIT_RENDER=true`. From then on this service is the only writer of the API and model-tier configuration and the read-back checker of the token ceiling (UM-OQ-1).
6. `FEATURE_ADDON_DRAWDOWN=true` after EN-4 and D-4, and before Billing enables token add-ons. Per environment: (a) Entitlements releases #20 (EN-4) and sends the tag; (b) this service enables `FEATURE_ADDON_DRAWDOWN`, serves UM-I2 and sends Entitlements a confirmation; (c) Entitlements releases #19 and sets `FEATURE_ADDON_EXPIRY_SETTLEMENT=true`.

### 19.3 Rollback

Code rollback by `helm rollback`. Turning `FEATURE_LIMIT_RENDER` off leaves the enforcement points on the last acknowledged configuration (USG-INV-6). Settlements already recorded in Entitlements are never reversed by a rollback; an incorrect one is corrected by Entitlements ENT-O5 referencing a metering correction.

---

## 20. Operational Considerations

### 20.1 Runbook — period overdue (`UsageMeteringPeriodOverdue`)

1. Check `period-close` and `period-close-catchup` Job logs and `usage_periods` rows in `closing`.
2. Ingest lag high → wait or scale `ingest`; the close proceeds at `PERIOD_CLOSE_MAX_WAIT`.
3. Entitlements unreachable → settlements stay `pending`; periods still close (§9.5).
4. Database errors → resolve, then run `cmd/jobs --job=period-close-catchup` manually; it resumes.

### 20.2 Runbook — limit drift / propagation slow

1. `GET /api/v1/operator/usage/sync-drift` (UM-O7) for the affected tenants and target.
2. `render_applies` with `submitted` and no ack → configuration API or enforcement replicas not applying: AI team (Gateway) or Platform edge (ingress) on-call.
3. Force one tenant with UM-O5 after the target recovers.
4. Never edit the enforcement configuration by hand while `FEATURE_LIMIT_RENDER=true`: the next render overwrites it, and a hand edit is not audited.
5. **`gateway_tokens` mismatch or missing** (`UsageMeteringTokenCeilingMismatch` / `…Missing`). This service cannot and must not fix the ceiling (USG-INV-12). Compare `observed_value` with `desired_value` in UM-O7. `lower` by exactly `S` → Entitlements is not adding settled add-on tokens (UM-OQ-15). `missing` for an unlimited tenant → D-11 (UM-OQ-14). Any other case → page Entitlements on-call to recompute or rebuild the tenant's snapshot (Entitlements runbook), then UM-O5 to re-check. If many tenants are missing at once, suspect a Valkey eviction or failover: AI team on-call. Never write the key by hand.

### 20.3 Runbook — purchase stuck "activating" (`CommercialPurchaseNotActive`)

Follow Billing's `purchase-not-active` runbook first (Billing confirmed and published). Then: did Entitlements emit `TenantEntitlementsChanged`? Is the tenant dirty in `limit_sync_state`, rendered, acknowledged? A restore held for an ack is §20.2. The tenant is never asked to pay again (HLD §8.6.3).

### 20.4 Runbook — add-on settlement failed

1. `addon_settlements` row with `failed` and the ENT-I3 problem body.
2. `400` (validation), `404` or `405` (wrong path or method) → a defect: fix, then reset the row to `pending` (same `request_id`) with a tracked change.
3. A shortfall is not a failure; it is handled by Entitlements' runbook (ENT-D9/D11). If the cause is metering, record a correction (UM-O4) and give its id to the Entitlements operator as `disposition_ref`.

### 20.5 Runbook — feed silent or ingest lag

1. `gateway-usage-q` depth and age; DLQ contents (schema change? content fields?).
2. Depth zero and Gateway traffic present → the AI team's collector or forwarder: AI team on-call (owner of the feed, CD-11). Records are buffered on their side.
3. Depth growing → scale `ingest`; check DB latency.

### 20.6 Runbook — reconciliation delta

Open the run's findings by backend and day; compare with collector restarts, forwarder incidents and DLQ redrives for those days. A confirmed gap with a known tenant attribution → UM-O4 correction. Otherwise record the run as explained in the Finance review.

### 20.7 On-call

Commercial on-call owns this service. Escalation follows ownership of the failing component (Platform edge, 30 Nov 2026):

| Component | Escalate to |
|---|---|
| Usage feed, Gateway, AI token enforcement policy | AI team (LD-102) |
| Ingress API rate limits, gateway routing integration | Platform edge |
| Shared rate-limit Valkey availability (CD-60) | Platform Infrastructure |
| ENT-I1, ENT-I3, the token ceiling value | Entitlements |

---

## 21. Performance and Capacity

| Quantity | MVP (HLD §14.1) | Design point |
|---|---|---|
| Tenants | 50 | 5,000 |
| Gateway calls (usage records) per day | low thousands | 2,000,000 (≈ 25 / s average, 250 / s peak) |
| API samples | 50 every 60 s | 5,000 every 60 s (one `MGET` per 500 keys) |
| `TenantEntitlementsChanged` per day | tens | thousands; month close: one per tenant with add-ons |
| Month close | 50 tenants, seconds | 5,000 tenants with 8 workers ≈ 2–4 min of DB work, plus the watermark wait |

- **Ingest**: one transaction per SQS batch (≤ 10 messages, usually a few records each), one multi-row insert and a handful of counter updates; two replicas handle the design point; HPA adds replicas on depth.
- **`usage_events` growth**: ≈ 200 bytes per row with indexes → ≈ 12 GB / month at the design point, MBs at MVP; monthly partitions and 13-month retention keep it bounded (HLD §14.3).
- **Renders**: debounce and 500-tenant batches keep the configuration API call rate low; the month close is one apply per target.
- **Entitlements load**: event-driven reads plus `RESYNC_RPS` (20 / s) for the full resync — 5,000 tenants in ≈ 4 min, inside the 15-minute interval.
- **UM-T1**: one indexed counter read per resource plus `tenant_metering`; 15 s Valkey cache.





