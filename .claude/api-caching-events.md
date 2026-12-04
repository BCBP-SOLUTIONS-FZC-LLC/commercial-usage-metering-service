# API, Caching and Events

LLD §5 (API), §6 (caching) and §7 (events); the contracts are `docs/swagger/` (generated), `api/asyncapi.yaml` and `internal/adapter/outbound/eventbus/schemas/`.

## 5.1 API conventions

- Prefixes: `/api/v1/tenants/*` (gateway identity), `/api/v1/internal/*` (mesh mTLS, caller principal), `/api/v1/operator/*` (`platform_operator`). Health and docs: `/livez`, `/readyz`, `/swagger/*`, `/asyncapi`.
- Identity headers injected by the gateway and AuthZ enrichment: `x-user-id`, `x-tenant-id`, `x-tenant-roles` (comma-joined; role checks are **membership**, not equality). A route checks them itself; there is no gincommon `RequireAuth` in front.
- `gin.New()` with `UseRawPath` (route on the escaped path) and `HandleMethodNotAllowed` (wrong method on a known route is `405`, an unknown path `404 ROUTE_NOT_FOUND`).
- Bodies are JSON, capped at 16 KiB (`413` above), decoded with `gincommon.ShouldBindJSON` (`bindBody`). Operator mutations take `reason` (required) and `Idempotency-Key` (replayed 24 h, `idempotency_records`). Operator responses carry `Cache-Control: no-store`.
- **Errors are RFC 9457 problems** (`application/problem+json`) written by gincommon's global handler: `type`, `title`, `status`, `instance`, `traceId`, `errorCode`, `timestamp`, optional `detail`, `validationErrors[{field, message}]`. Handlers call `abort(c, probX, detail)`, `invalid(c, field(name, msg))` or `bindBody`; they never write an error body. Catalog: `docs/errors.md`; types: `internal/adapter/inbound/http/problems.go`. A 5xx has no `detail`.
- Tenant routes run on the app pool with `port.WithTenant(:id)`; non-tenant operator routes on the sysPool with the nil UUID (never bound as a tenant).

## 5.2 Authorization rules

| Route group | Admitted caller | Check in the handler |
|---|---|---|
| UM-T1 `GET /api/v1/tenants/:id/usage` | gateway `HTTPRoute` | `tenant_owner` or `tenant_admin` in `x-tenant-roles`; `x-tenant-id == :id` (`403 TENANT_MISMATCH`) |
| UM-I1 `GET /api/v1/internal/tenants/:id/usage` | principals in `INTERNAL_READ_PRINCIPALS` (Entitlements, Billing) | principal from the **last** `X-Forwarded-Client-Cert` element |
| UM-I2 `POST …/usage/addon-settlements` | Entitlements only (`SETTLEMENT_CALLER_PRINCIPAL`) | principal check (`403 CALLER_NOT_ADMITTED`); `Idempotency-Key` |
| `/api/v1/operator/*` | gateway `platform` JWT provider | `platform_operator` in `x-tenant-roles` and a UUID `x-user-id`, **before any database access**; `x-tenant-id == :id` (UM-O1, O4, O5) or the nil UUID (UM-O2, O3, O6, O7) |

## 5.3 Endpoint catalogue

| ID | Method and path | Pool | Notes |
|---|---|---|---|
| UM-T1 | `GET /api/v1/tenants/:id/usage` | app | current period, limits, remaining, plan and add-on split; `404 TENANT_NOT_METERED` before the first ENT-I1 read |
| UM-I1 | `GET /api/v1/internal/tenants/:id/usage` | app | same body; no consumer yet |
| UM-I2 | `POST /api/v1/internal/tenants/:id/usage/addon-settlements` | app | `{reason: "pack_expiry", addon_id}`; key `settle:<addon_id>:<expires_at>:<attempt_at>`; `503 INGEST_BEHIND` above `SETTLEMENT_MAX_INGEST_LAG`; off unless `FEATURE_ADDON_DRAWDOWN` |
| UM-O1 | `GET /api/v1/operator/tenants/:id/usage?month=` | app | counters or all closed revisions, settlements, corrections, sync state |
| UM-O2 | `POST /api/v1/operator/usage/reconciliation-runs` | sys | `202 {run_id}`; `409 RUN_EXISTS`; `provider` `bedrock`, `source_kind` `cur`/`manual`, `source_ref` `s3://<RECON_SOURCE_BUCKET>/<key>` |
| UM-O3 | `GET /api/v1/operator/usage/reconciliation-runs/:run_id` | sys | totals, findings, `error` |
| UM-O4 | `POST /api/v1/operator/tenants/:id/usage/corrections` | app | `201 {correction_id, applied_revision}`; re-closes a closed period; AL-5 `commercial.usage.corrected` in the same transaction |
| UM-O5 | `POST /api/v1/operator/tenants/:id/usage/limit-sync` | app | `202 {desired_version}`; sets `sync_requested_at`; the worker does the rest |
| UM-O6 | `GET /api/v1/operator/usage/reports/trial-usage?month=` | sys | JSON, or CSV with `Accept: text/csv`; `404 REPORT_NOT_FOUND` |
| UM-O7 | `GET /api/v1/operator/usage/sync-drift` | sys | lagging acknowledgements, worst first, `?limit` 1–1000 |

## 5.5 Status codes

| Status | `errorCode` examples |
|---|---|
| 400 | `VALIDATION_FAILED` (with `validationErrors`), `REASON_REQUIRED`, `CORRECTION_BELOW_ZERO`, `INVALID_MONTH` |
| 401 | `UNAUTHORIZED` (the docs token) |
| 403 | `INSUFFICIENT_ROLE`, `TENANT_MISMATCH`, `CALLER_NOT_ADMITTED` |
| 404 | `TENANT_NOT_METERED`, `PERIOD_NOT_FOUND`, `RUN_NOT_FOUND`, `REPORT_NOT_FOUND`, `ROUTE_NOT_FOUND` |
| 405 | `METHOD_NOT_ALLOWED` |
| 409 | `RUN_EXISTS`, `IDEMPOTENCY_KEY_REUSED` |
| 413 | a body over 16 KiB |
| 503 | `DB_UNAVAILABLE`, `ENTITLEMENTS_UNAVAILABLE`, `INGEST_BEHIND`, `SETTLEMENT_DISABLED`, `SERVICE_UNAVAILABLE` (`/readyz`) |

`OPTIMISTIC_LOCK_CONFLICT` is in LLD §5.5 but no route returns it.

## 6. Caching

**There is no cache of our own.** The UM-T1 cache (`um:usage:{tenant_id}:{period_start}`, 15 s) is not built (LLD rev 0.6 B-50): UM-T1 and UM-I1 read Postgres (a handful of indexed rows per call). The ENT-I1 result is not cached in Valkey either: the latest read is stored in `tenant_metering.effective_limits` with its `version`, which is both the renderer's input and the fallback when Entitlements is unreachable (USG-INV-6). The only Valkey the service touches is the Rate Limit Service's, through a **read-only** ACL user (`+get +mget`): the token ceilings `quota:tenant:{id}:llm_token_quota_monthly` and the API counters `quota:usage:{id}:{limit_key}:{YYYY-MM}`. Cache invariants: never a write (USG-INV-12); a missing key is reported, not repaired; the `unlimited` sentinel is configured (`CEILING_UNLIMITED_SENTINEL`). `VALKEY_URL` in `.env-example` is read by no process.

## 7. Event architecture

### 7.1 Consumed

| Queue (= inbox consumer name) | Topic | Events | Handling |
|---|---|---|---|
| `gateway-usage-q` | AI team `gateway-events` | `ModelCallCompleted` (the usage record) | `feed.Handler` (platform-events batch consumer): an **envelope with a UUID `id`**; ids claimed with `port.BatchInbox`, records counted in the same transaction; rejects dead-lettered per message; bare records, arrays and nested envelopes are rejected |
| `entitlement-usage-q` | Entitlements | `TenantEntitlementsChanged` | mark the tenant dirty (skip when `entitlement_version ≥ version`); the worker re-reads ENT-I1 |
| `tenant-usage-q` | `iam-tenant-events` | `TenantConverted`, `TenantSuspended`, `TenantReactivated`, `TenantOffboarded` | `converted_at` = envelope `time`; freeze/unfreeze; terminal offboarded; last-writer-wins on envelope `time` |
| `membership-usage-q` | `iam-membership-events` | `TenantMembershipsPurged` | purge the tenant's metering data (financial records kept) |

Each queue has a `-dlq` (queue `maxReceiveCount` 5, consumer-side forward at `SQS_MAX_RECEIVE_COUNT` 4), an SNS filter on `EventType`, raw delivery, and a queue policy accepting only the topic's ARN. A message that can never be applied is dead-lettered per message; any other failure is retried; an event type we do not act on is acknowledged.

### 7.2 Produced (`usage-events`, via `eventbus.Publisher` → outbox → SNS, Glue-framed)

| Event | Payload fields | When |
|---|---|---|
| `TenantQuotaWarning` | `tenant_id`, `resource`, `used`, `limit`, `threshold_pct`, `period_start`, `period_end`, `plan_code`, `is_trial` | `used ≥ 0.8·L`, once per limit value within an episode (a restore starts the next) |
| `TenantQuotaExceeded` | the same | `used ≥ L` |
| `TenantQuotaRestored` | `tenant_id`, `resource`, `cause` (`limit_raised`, `window_reset`, …), limits | only when every target admits the tenant again (USG-INV-5). Consumers: R&G on `usage-rag-q` (resumes quota-suspended runs for `llm_tokens`), Audit Log, Notification (already emitted, so `usage.quota_restored` ships when Notification wires its queue) |
| `UsagePeriodClosed` | `tenant_id`, `period_start`, `period_end`, `period_kind`, `revision`, `tokens_total`, `tokens_platform`, `api_requests_total`, `addon_consumed`, `limits`, `is_trial`, `plan_code`, `ingest_complete`, `close_run_id` | per tenant and period; `revision + 1` for a late record or a correction |

Notification (`usage-notification-q`) filters on `EventType` for the first three types and reads `resource`, `period_end`, `threshold_pct`, `plan_code` and `cause`; `test/unit/notification_contract_test.go` pins them. The `EventType` message attribute carries the type; payloads are open (`additionalProperties: true`). The actor of every produced event is the system actor (D-30). A new `usage-events` type that should be audited is handed off to Audit Log **before** it is published; one Billing or Notification consume is handed off to them.

### 7.4 Envelope

The platform-events envelope: `id` (UUID v7 on produced events), `type`, `source`, `tenant_id`, `time`, `data`, optional `correlation_id`, `trace_id`, `dataschema`. Produced events carry the schema's Glue version in the framing, not in the body.

### 7.5 Event invariants

- Every produced event is enqueued in the business transaction (never published directly); `outbox.Enqueue*` is called only from `eventbus/publisher.go`.
- A consumed event is applied once per `(envelope id, consumer)`; the usage record is additionally deduped on `(month, call_id)`.
- Quota events are once-only per `(tenant, period, resource, type, limit)`.
- `converted_at` is the `TenantConverted` envelope `time`; `FEATURE_CONVERSION_RESET` equals Entitlements'.
- `UsagePeriodClosed` is revisioned and immutable per revision (USG-INV-9).
- Contracts owned elsewhere are not changed here: report a disagreement (`contract-checker` agent, `docs/contract-findings/`).
