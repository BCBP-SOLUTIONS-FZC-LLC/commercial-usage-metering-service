# Architecture

This document describes the internal structure, dependency rules and runtime data flows of `commercial-usage-metering` (the Usage & Metering service).

It is a **private Go service** (`github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service`, Go 1.26.11) in the Commercial domain of the Tender Management SaaS platform, built from the approved LLD (`docs/lld/commercial-lld-usage-metering-service.md`, rev 0.5) plus the changes in [`docs/lld/rev-0.6-pending.md`](docs/lld/rev-0.6-pending.md) (B-1 to B-76). Where the LLD and the Commercial HLD (v0.73) disagree, the HLD wins. This page is the map; the LLD section numbers (§) below point at the detail.

The service **counts** usage (LLM tokens from the AI team's feed, API requests sampled from the ingress counters), **raises** quota events (`TenantQuotaWarning`, `TenantQuotaExceeded`, `TenantQuotaRestored`), **propagates** Entitlements' limits to the ingress and the Gateway allow-list, **reads back** the token ceiling Entitlements publishes in Valkey (ENT-D13), **closes** monthly periods and reports add-on consumption to Entitlements (ENT-I3), and **settles** before a pack expires (UM-I2).

**It never enforces** (USG-INV-1: the Gateway and the ingress do), **never computes a limit** (USG-INV-2: every number comes from Entitlements), **never writes the token ceiling or the counters** (USG-INV-12), **never calls IAM** (USG-INV-11) and **never stores content or user identity** (USG-INV-10).

**Does not own:** limits and entitlements (Entitlements), prices, invoices and payments (Billing), the enforcement counters (Rate Limit Service), the token ceiling (Entitlements), the usage feed's producer side (AI team), identity and roles (IAM, AuthZ enrichment).

---

## Layer model

The service is organised in Clean Architecture layers. Inner layers have **zero knowledge** of outer layers; dependencies point inward. `.go-arch-lint.yml` enforces this and allow-lists the vendors each component may import.

```mermaid
graph TD
    subgraph cmd["Composition roots  —  cmd/ (five processes, one image)"]
        server["server/\nmain.go · env.go · usage.go · reports.go · settlement.go\nconsumers.go · outbox.go · swagger_info.go\napi: HTTP, the outbox runner, the envelope consumers, the audit drainer"]
        ingest["ingest/\nmain.go · progress.go\nusage-feed batch consumer on gateway-usage-q"]
        worker["worker/\nmain.go\nleader-elected: limit render, ceiling read-back, API sampling, resync"]
        jobs["jobs/\nmain.go · maintenance.go\n--job=<name> CronJobs (7)"]
        migrate["migrate/\nmain.go\nMIGRATION_DATABASE_URL, Helm pre-install/pre-upgrade hook"]
    end

    subgraph adapters_in["Inbound adapters  —  internal/adapter/inbound/"]
        http_h["http/\nrouter.go · usage_handler · settlement_handler · report_handler · problems.go\nUM-T1 · UM-I1 · UM-I2 · UM-O1…O7 · health · swagger\nerrors: gincommon.AbortWithProblem (RFC 9457)"]
        feed["feed/\nHandler.HandleBatch (platform-events BatchHandler)\nDecodeEnvelope · PollObserver\nvalidate → claim ids (port.BatchInbox) → ingest"]
        consumer["consumer/\nHandler per queue (platform-events consumer)\nentitlement-usage-q · tenant-usage-q · membership-usage-q\nport.Inbox exactly-once"]
    end

    subgraph adapters_out["Outbound adapters  —  internal/adapter/outbound/"]
        postgres["postgres/\nstores (ingest, close, sync, query, recon, lifecycle)\nTxRunner · Leader · IdempotencyRepository (Inbox + BatchInbox)\nAuditEnqueuer · migrations · syspool/"]
        entclient["entitlementsclient/\nENT-I1 (read limits) · ENT-I3 (drawdown)\ndeterministic request_id, retry rules"]
        rlconfig["ratelimitconfig/\nrender to ingress and Gateway configuration APIs\nApply(batch) → remote_revision · Status"]
        valkey["valkey/\nread-only: ceiling reader (ENT-D13), API counter reader\nMGET only (USG-INV-12)"]
        s3["s3source/\nreconciliation CSV (Bedrock CUR) read-only"]
        eventbus["eventbus/\nPublisher → outbox (transactional)\nValidatingCodec + events.GlueCodec\nembedded JSON Schemas"]
        metrics["metrics/\n27 commercial_usage_metering_* metrics via gincommon\nPushgateway push for CronJobs"]
    end

    subgraph core["Core  —  internal/core/"]
        service["service/\nIngestService · SyncService · CloseService · SettlementService\nLifecycleService · OperatorService · ReconService · ReportService\nquota evaluation (§8.3) · add-on accounting (§8.5)"]
        port["port/\nrepositories, clients, observers, Inbox, BatchInbox,\nQueueWatermark, TxRunner, AuditEnqueuer"]
        domain["domain/\nperiods · usage_record · quota · addon · limits · render\nsettlement · lifecycle · reconciliation · trial_report · errors\n(standard library only)"]
    end

    subgraph tests["Tests  —  test/ (+ in-package _test.go)"]
        t["unit/ · postgres/ (testcontainers) · integration/ · e2e/ · helm/"]
    end

    server --> http_h
    server --> consumer
    server --> postgres
    server --> eventbus
    server --> entclient
    server --> metrics
    ingest --> feed
    ingest --> postgres
    worker --> postgres
    worker --> entclient
    worker --> rlconfig
    worker --> valkey
    jobs --> postgres
    jobs --> entclient
    jobs --> s3
    http_h --> service
    feed --> service
    feed --> port
    consumer --> port
    service --> port
    port --> domain
    service --> domain
    postgres --> port
    entclient --> port
    rlconfig --> port
    valkey --> port
    eventbus --> port
```

**Processes.** One image, five entry points. `api` serves HTTP and runs the platform-events consumers and runners that need the database; `ingest` is the feed consumer and scales on queue depth; `worker` has one active replica (a Postgres advisory lock); the CronJobs are one binary with `--job=<name>`; `migrate` runs once per release.

**Why `internal/core` imports no adapter.** The domain has the standard library only; `port` depends on `domain` only; `service` on `domain` and `port` only. A `go-arch-lint` rule and `check-*.sh` guard scripts fail CI on any import that points outward.

---

## Package dependency graph

Arrows are Go `import` relationships (module-internal), mirroring `.go-arch-lint.yml` component by component. A vendor not listed against a component may not be imported there.

```mermaid
graph LR
    cmd(["cmd/*"])
    http_h(["adapter/inbound/http\n(gin, gincommon, swagger)"])
    feed(["adapter/inbound/feed\n(platform-events)"])
    consumer(["adapter/inbound/consumer\n(platform-events)"])
    outbound(["adapter/outbound/{postgres,\nentitlementsclient,\nratelimitconfig, s3source}\n(pgcommon, platform-events,\nplatform-audit, aws, uuid)"])
    syspool(["postgres/syspool\n(pgcommon)"])
    valkey(["adapter/outbound/valkey\n(go-redis)"])
    eventbus(["adapter/outbound/eventbus\n(platform-events, aws Glue,\njsonschema)"])
    obs(["adapter/outbound/metrics\n(gincommon, client_golang push)"])
    service(["core/service"])
    port(["core/port"])
    domain(["core/domain"])
    envx(["internal/envx"])

    cmd --> http_h
    cmd --> feed
    cmd --> consumer
    cmd --> outbound
    cmd --> syspool
    cmd --> valkey
    cmd --> eventbus
    cmd --> obs
    cmd --> service
    cmd --> envx
    http_h --> service
    http_h --> port
    feed --> service
    feed --> port
    consumer --> port
    outbound --> port
    syspool --> outbound
    valkey --> port
    eventbus --> outbound
    eventbus --> port
    obs --> port
    service --> port
    service --> domain
    port --> domain
    outbound --> domain
```

**Vendor rules that matter.** Only `cmd/*` and the outbound adapters see pgcommon; only `cmd/server/main.go` imports the SQS and Glue SDK clients (it hands them to platform-events); `net/http` and gin stay in the HTTP adapter and `cmd`; the single direct `client_golang` use is the Pushgateway client in `metrics/push.go`. `syspool` is the only package that opens the `usage_system` pool, so a handler cannot import it.

**Platform libraries are the only route** (LLD rev 0.6 B-76):

| Concern | Library | Where |
|---|---|---|
| Logs, metrics, traces | platform-gincommon v2.8.0 | `logger.NewLogger`; `gincommon.New*Vec`; `InitTracingWithConfig` in every `cmd`; `NewSpanTracer` as pgcommon's query tracer |
| HTTP error bodies | platform-gincommon (RFC 9457) | `AbortWithProblem`; types in `http/problems.go`; catalog `docs/errors.md` |
| Database | platform-pgcommon v2.1.0 | pools, `ConfigFromEnv[With]`, `WithTx`, `pgcommon.Tx/Rows/ErrNoRows`, `IsUnavailable`, `MigrationDSNFromEnvStrict` |
| Events, outbox, inbox, queues, Glue | platform-events v2.4.0 | `outbox`, `inbox.Store` (`Process`, `ProcessBatch`), `NewSQSConsumer`, `NewSQSBatchConsumer`, DLQ publisher, `QueueInspector`, `GlueCodec` |
| Audit entries (AL-5) | platform-audit v0.1.2 | `postgres.AuditEnqueuer`, drained by the api; the api logs the admission `Probe` once at start (never fatal) |

`forbidigo` rules reject `slog`, the standard `log` printers, direct `prometheus` registration, the OpenTelemetry tracer API, pgx and pgconn imports in production code, and raw pool acquisition.

---

## Request flow

Every HTTP request passes the gincommon stack before a handler. Tenant routes trust the gateway-injected `x-user-id`, `x-tenant-id` and `x-tenant-roles`; internal routes check the caller's identity; operator routes re-check the role in the handler before any database access.

```mermaid
sequenceDiagram
    participant C as Caller (gateway / Entitlements / Billing)
    participant OBS as gincommon.ObservabilityMiddlewares
    participant R as Route guard (operatorTenant / operatorPlatform / UM-I2 principal)
    participant H as Handler
    participant SVC as Service
    participant DB as PostgreSQL (app pool, RLS)

    C->>+OBS: request (+ traceparent, x-request-id)
    Note over OBS: PanicRecovery · RequestID · Tracing · Metrics · Logging · Timeout<br/>global RFC 9457 error handler (the single error boundary)
    OBS->>+R: c.Next()
    Note over R: operator: platform_operator in x-tenant-roles (membership), x-user-id a UUID,<br/>x-tenant-id == :id (tenant routes) or the nil UUID (non-tenant routes)<br/>UM-I2: x-forwarded-client-cert principal == Entitlements
    R->>+H: c.Next()
    Note over H: bind :id, body (≤ 16 KiB), Idempotency-Key; validation → problem
    H->>+SVC: use case (ctx with port.WithTenant(:id))
    SVC->>+DB: BEGIN; set_config('app.tenant_id', :id, true); queries (RLS fails closed)
    DB-->>-SVC: rows
    SVC-->>-H: result or domain error
    H-->>-R: 200/201/202 JSON, or c.Error / AbortWithProblem
    R-->>-OBS: return
    Note over OBS: problem response written as application/problem+json,<br/>logged once at WARN with traceId
    OBS-->>-C: response + X-Trace-ID
```

**Middleware order** (`NewRouter`): `gin.New()` (never `gin.Default()`), `UseRawPath` (route on the escaped path so an encoded `/` never reaches a route an Istio path rule refused), `HandleMethodNotAllowed` (a wrong method on a known route is `405`, an unknown path `404 ROUTE_NOT_FOUND`), then `gincommon.ObservabilityMiddlewares`. `/livez`, `/readyz`, `/asyncapi` and the docs are registered ahead of the business routes; a failing readiness check is a `503` problem that names the check, never its error text (DSNs can leak there).

| Route group | Guard | Pool |
|---|---|---|
| `GET /api/v1/tenants/:id/usage` (UM-T1) | gateway identity; `tenant_owner`/`tenant_admin` | app (tenant bound) |
| `GET /api/v1/internal/tenants/:id/usage` (UM-I1) | `INTERNAL_READ_PRINCIPALS` | app |
| `POST /api/v1/internal/tenants/:id/usage/addon-settlements` (UM-I2) | Entitlements' mTLS principal only (`CallerPrincipal`) | app |
| `/api/v1/operator/tenants/:id/…` (UM-O1, O4, O5) | `operatorTenant` | app (tenant bound) |
| `/api/v1/operator/usage/…` (UM-O2, O3, O6, O7) | `operatorPlatform` (nil UUID tenant) | system |

Responses on operator routes carry `Cache-Control: no-store`. Operator mutations require a non-empty `reason` and an `Idempotency-Key`, and write an AL-5 entry in the same transaction.

---

## Usage ingest (the hot path)

The AI team's forwarder publishes one `ModelCallCompleted` envelope per Gateway call to `gateway-events`; our queue `gateway-usage-q` receives it with raw delivery and an `EventType = ModelCallCompleted` filter. The consumer is platform-events' batch consumer; `feed.Handler` is its handler.

```mermaid
sequenceDiagram
    participant Q as gateway-usage-q
    participant C as events.NewSQSBatchConsumer
    participant H as feed.Handler
    participant IB as port.BatchInbox (inbox.Store.ProcessBatch)
    participant ING as IngestService
    participant DB as usage DB (system pool)
    participant DLQ as DLQ (RedrivePolicy)

    C->>Q: ReceiveMessage (≤ 10, SentTimestamp)
    C->>H: PollObserver(received, oldestSentAt, err)
    Note over H: received = 0 → Lag(0) (the "drained" signal)<br/>err ≠ nil → nothing (SQS unreachable says nothing about the queue)
    C->>C: Glue decode, parse envelope; malformed → DLQ per message
    C->>+H: HandleBatch(items)
    H->>H: DecodeEnvelope + Policy.Validate per item (§7.3.1)
    Note over H: rejected → BatchDeadLetter(reason): content, decode, invalid, future_time_clamp, past_time_clamp
    H->>+IB: ProcessBatchOnce(envelope ids)
    IB->>DB: BEGIN; INSERT processed_events … ON CONFLICT DO NOTHING (one statement)
    IB->>+ING: fn(ctx, fresh positions) — in that transaction
    ING->>DB: usage_events INSERT … ON CONFLICT (month, call_id) DO NOTHING RETURNING
    ING->>DB: ensure usage_periods; usage_counters += Σ inserted (ordered by key)
    ING->>DB: evaluate thresholds (§8.3) → quota_event_log + outbox_events
    ING-->>-IB: ok
    IB->>DB: COMMIT
    IB-->>-H: ok (or InvalidEventIDsError → dead-letter those, retry the rest)
    H-->>-C: results (Ack · DeadLetter · Retry per item)
    C->>Q: DeleteMessage (only after commit); DeadLetter → DLQ then delete
    Note over C,DLQ: receive count ≥ SQS_MAX_RECEIVE_COUNT (4) → DLQ
```

**Rules** (LLD §8.1):

1. A record counts only when its `(month, call_id)` row is inserted (USG-INV-3); a duplicate adds nothing. The inbox dedupes the *envelope id*; the unique key dedupes a record *republished under a new id*.
2. `payer = platform` adds to `used_platform` only (USG-INV-4). `payer` is required once the AI team switches the feed on (`INGEST_REQUIRE_PAYER`).
3. A record whose period is `closed` is stored `late = true` and does not touch closed counters; `late-usage-reclose` picks it up.
4. A tenant in state `offboarded` is stored but raises no event; a purged tenant's record is dropped and counted.
5. Counter updates run in `(tenant_id, period_start, resource)` order. The period row is read `FOR SHARE` (with a 5 s `lock_timeout`), so a close in flight finishes first and a record is never counted into a period whose close already committed. A deadlock, serialization failure or lock timeout re-runs the whole batch up to 3 times with jittered backoff, then the messages are redelivered. If a batch fails for another reason and holds more than one message, each message is applied alone and only the failing one is retried (a poison message cannot block its neighbours).
6. The envelope must carry a UUID `id` and the records' `tenant_id` must equal the envelope's when it names one. Bare records, arrays and nested envelopes are dead-lettered (B-73).
7. A record is rejected (`past_time_clamp`) when its period ended more than `LATE_RECORD_REVISION_WINDOW` + 1 day ago, and identifier fields have length bounds (`IdentifierMaxLen` 128, `TaskClassMaxLen` 64, `CorrelationIDMaxLen` 256, `ResidencyMaxLen` 64).
8. `ingest_progress` (written at most every 5 s per consumer from the poll observer) is what UM-I2 reads to answer `503 INGEST_BEHIND`.

---

## Write flow and transactional outbox

Every produced event is written to `outbox_events` in the transaction that changes the state it reports; nothing is published from a handler or a job directly.

```mermaid
sequenceDiagram
    participant S as Service (ingest · close · sync · UM-O4)
    participant DB as PostgreSQL
    participant P as eventbus.Publisher
    participant R as outbox.Runner (api, system pool)
    participant SNS as SNS usage-events
    participant AL as platform-audit drainer → Audit Log

    S->>DB: BEGIN (TxRunner / RunInTx)
    S->>DB: business write (counters, period_totals, limit_sync_state, …)
    S->>P: Enqueue(event) — validated against the embedded JSON Schema
    P->>DB: INSERT outbox_events (ordered by tenant)
    S->>DB: INSERT pending_audit_entries (AL-5) when the action is audited
    S->>DB: COMMIT
    loop every 500 ms
        R->>DB: poll, batch 50
        R->>SNS: publish Glue-framed (GlueCodec), EventType attribute
        R->>DB: mark published (retry: backoff 30 s capped at 5 min, 10 attempts → outbox_dead_letters)
    end
    AL->>DB: drain pending_audit_entries → Audit Log (AL-5)
```

**Produced events** (`usage-events`): `TenantQuotaWarning`, `TenantQuotaExceeded`, `TenantQuotaRestored`, `UsagePeriodClosed` (revisioned; the Billing and Audit Log consumers read it). `TenantQuotaRestored` also reaches Retrieval & Generation on `usage-rag-q` (Glue-decoded; it resumes quota-suspended runs). Notification takes the three quota events on `usage-notification-q` (not `UsagePeriodClosed`) and reads `resource`, `period_end`, `threshold_pct`, `plan_code` and `cause`; no event carries personal data. `outbox.Enqueue*` is called only from `eventbus/publisher.go` (a guard script enforces it). Published rows are pruned after 8 days by the `outbox-prune` CronJob. `outbox_dead_letters` is deliberately never pruned.

**Consumed events:**

| Queue | Events | Effect |
|---|---|---|
| `gateway-usage-q` | `ModelCallCompleted` (the usage record) | counted (above) |
| `entitlement-usage-q` | `TenantEntitlementsChanged` | mark tenant dirty (skip when `entitlement_version ≥ event version`) |
| `tenant-usage-q` | `TenantConverted`, `TenantSuspended`, `TenantReactivated`, `TenantOffboarded` | `converted_at` (envelope `time`), freeze / unfreeze rendering, terminal state; last-writer-wins on envelope `time` |
| `membership-usage-q` | `TenantMembershipsPurged` | purge the tenant's metering data (financial records kept) |

Each queue has a `-dlq` (`maxReceiveCount` 5 at the queue, consumer-side forward at 4), an SNS filter on `EventType` and a queue policy that accepts only the topic's ARN. The envelope consumers apply each event once through `port.Inbox` over `inbox.Store` (consumer = queue name); the feed uses `port.BatchInbox`. `processed_events` rows are pruned after 14 days, and finished `render_applies` rows after `RENDER_APPLIES_RETENTION_DAYS` (30) by `processed-events-prune`.

---

## Limit propagation (the worker)

Entitlements owns every limit. This service reads them (ENT-I1), renders the ones it is responsible for to the enforcement points, and **only watches** the token ceiling.

```mermaid
sequenceDiagram
    participant ENT as Entitlements
    participant VK as rate-limit Valkey (read-only)
    participant Q as entitlement-usage-q
    participant API as api (consumer)
    participant W as worker (leader)
    participant RL as ingress / Gateway config APIs
    participant OB as outbox → usage-events

    ENT->>VK: SET quota:tenant:{id}:llm_token_quota_monthly = V + Sc  (Entitlements only, ENT-D13)
    ENT--)Q: TenantEntitlementsChanged {tenant_id, version}
    API->>Q: receive; skip if entitlement_version ≥ version, else mark dirty; ack
    W->>ENT: GET ENT-I1 (2 s timeout)
    ENT-->>W: {version, state, model_tier, limits{… value, addon_balance}}
    W->>W: discard if version < stored (USG-INV-7); desired state per target + hash
    W->>RL: Apply(batch) for gateway_model_tier / ingress_api (changed tenants only) → remote_revision
    W->>RL: poll Status(remote_revision) until active
    W->>VK: MGET ceilings (gateway_tokens read-back)
    VK-->>W: published values
    W->>W: acked_version where applied / read back equal; re-evaluate quota state (§8.3)
    W->>OB: TenantQuotaRestored for restore_pending counters whose targets all hold headroom
```

| Target | What is done | Source |
|---|---|---|
| `gateway_tokens` | **check only**: read the published ceiling, compare with the expected `V + Sc`, alert on mismatch, **never write** | ENT-I1 `llm_token_quota_monthly` |
| `gateway_model_tier` | render `tier` | ENT-I1 `model_tier` |
| `ingress_api` | render `rps` and `budget` | ENT-I1 `api_rate_limit_rps`, `api_request_budget_monthly` |

**Triggers:** `TenantEntitlementsChanged`, a lifecycle event, UM-O5, the month close, and the periodic full resync (`RESYNC_INTERVAL`). Dirty tenants are debounced (`RENDER_DEBOUNCE`) and applied in batches (`RENDER_BATCH_MAX`); only tenants whose `desired_hash ≠ acked_hash` are sent.

**Leader election.** One worker renders at a time: a transaction-scoped advisory lock held by an open transaction (the pool runs behind PgBouncer in transaction mode, where a session lock would outlive its holder). A standby takes over within about one `LEADER_LEASE_TTL`; in-flight applies are re-polled by `remote_revision`.

**Ceiling read-back (§8.4.1, USG-INV-12).** Equal → acknowledged. Different or missing → telemetry (`ceiling_mismatch{kind}`, `ceiling_missing_max_age_seconds`), `mismatch_since` set, **nothing written anywhere**. A difference shorter than `CEILING_MISMATCH_GRACE` (2 min) is propagation. A token restore needs the read-back ceiling to be above `used`. The Rate Limit Service refuses calls when the key is missing (fail-closed); this service reports `missing` separately. Persistent mismatch is an Entitlements incident.

**API sampling (§8.2).** Every `API_COUNT_SAMPLE_INTERVAL` the worker `MGET`s `quota:usage:{tenant}:api_request_budget_monthly:{YYYY-MM}` for active tenants with a finite budget; `used = max(previous, sample)`.

**FEATURE_LIMIT_RENDER** gates writes to the configuration APIs (off by default; the Gateway allow-list contract, UM-OQ-11, is unagreed). The ceiling check runs and reports either way.

---

## Quota evaluation

For each touched `(tenant, period, resource)` with a finite limit `L` (§8.3):

| Condition after the update | Event (once per limit value within an episode, USG-EVT-1; a restore ends the episode) |
|---|---|
| `used ≥ L` | `TenantQuotaExceeded` (and a `TenantQuotaWarning` first if none was logged for `L`) |
| `0.8·L ≤ used < L` | `TenantQuotaWarning` |
| a limit **raised** above `used` after `exceeded` | `restore_pending`; `TenantQuotaRestored` only after every target for that resource holds headroom (USG-INV-5) |
| a limit **lowered** | re-evaluated against the new `L` |
| unlimited | state `none`; an `exceeded` state becomes `restore_pending` |

Neither event blocks anything. `quota_event_log`'s primary key `(tenant, period, resource, type, limit)` makes each event once-only.

---

## Add-on accounting, period close and settlement

Notation (§8.5): `V` effective token quota (ENT-I1), `Bal` remaining add-on balance, `Base = V − Bal`, `S` add-on tokens already reported this period, `Sc` the part Entitlements covered, `U` tenant-paid tokens used.

```
ceiling                 L = V + Sc          (published by Entitlements, checked here)
add-on capacity         C = Bal + S
add-on used to date     A = min(C, max(0, U − Base))
not yet settled         N = max(0, A − S)
```

### Monthly close (`period-close`, `0 0 1 * *` UTC)

```mermaid
sequenceDiagram
    participant J as period-close job
    participant DB as usage DB
    participant APIC as API counter source
    participant ENT as Entitlements
    participant W as worker
    participant OB as outbox → usage-events

    J->>DB: open periods with period_end ≤ now → closing (close_run_id)
    J->>APIC: final API sample for the closing month
    J->>J: wait for the ingest watermark (QueueInspector: no visible, in-flight or delayed messages, ≥ 2 min after the boundary)
    loop each tenant (CLOSE_CONCURRENCY)
        J->>DB: BEGIN; advisory lock usage:{tenant}; period + counters FOR UPDATE
        J->>DB: totals + corrections, A and N; INSERT period_totals revision 1
        J->>DB: INSERT addon_settlements (pending) if N > 0; outbox UsagePeriodClosed; status closed; COMMIT
        J->>ENT: ENT-I3 {limit_key, tokens_consumed: N, period_start, request_id}
        ENT-->>J: 201 (FIFO drawdown) → TenantEntitlementsChanged
        J->>DB: settlement recorded
    end
    J->>W: request a full new-month apply
    W->>OB: TenantQuotaRestored {window_reset} for last month's exceeded tenants once acknowledged / read back
    J->>DB: AL-5 commercial.cross_tenant_job.ran (one entry per run, own transaction)
```

- **Resumable.** Every step is keyed on `usage_periods.status` and `close_run_id`; `period-close-catchup` (`5 * * * *`) re-runs any period more than `PERIOD_OVERDUE_AFTER` past its end. SLO: every period closed and the next opened within one hour of 00:00 UTC on the 1st; `UsageMeteringPeriodOverdue` fires at 65 minutes.
- **ENT-I3 is exactly-once** (USG-INV-8): `request_id = UUIDv5(tenant | period_start | kind | seq)`, stored on a `pending` row **before** the call, and the call always sends the stored id. Retry `409`, `5xx` and timeouts with the same id; `400, 401, 403, 404, 405` set `failed`; any other `4xx` alerts (`client_error`) but retries.
- **Closed totals are immutable** (USG-INV-9): `period_totals` changes only by a new revision (late records, a correction). Detection is exact: a closed period is re-closed when used + late + corrections differs from its latest `tokens_total`. `late_tokens` survives a dropped partition, so a re-close never lowers a total.
- **Trial-ness is fixed by the conversion moment** (`converted_at` = the `TenantConverted` envelope `time`, the moment Entitlements resets at): a period ending at or before it is trial, one starting at or after it is paid.

### Mid-period settlement on pack expiry (UM-I2)

Entitlements' hourly `addon-expiry` job calls `POST …/addon-settlements` with `Idempotency-Key: settle:<addon_id>:<expires_at>:<attempt_at>`. If ingest lag exceeds `SETTLEMENT_MAX_INGEST_LAG` (read from `ingest_progress`) the answer is `503 INGEST_BEHIND`. Otherwise, under the tenant advisory lock, the service refreshes ENT-I1 if older than 60 s, computes `N`, writes a deterministic `addon_settlements` row, calls ENT-I3 and answers `200 {tokens_settled}`. Entitlements then expires the pack. UM-I2 runs on the app pool with the tenant bound, as a tenant-scoped write.

### Corrections (UM-O4) and re-close

An operator correction (`reason` of at most 1000 characters, no NUL, so its AL-5 entry fits Audit Log's 8 KiB metadata cap and is never dropped client-side; `Idempotency-Key`) appends a `usage_corrections` row; on a closed period the whole re-close (new `period_totals` revision, an additional settlement for a positive delta, a new `UsagePeriodClosed`) runs in one transaction under the tenant lock, and its AL-5 entry (`commercial.usage.corrected`, actor the operator) is in the same transaction.

---

## Lifecycle, conversion and purge

| Event | Handling |
|---|---|
| `TenantConverted` | `converted_at` = envelope `time`; with `FEATURE_CONVERSION_RESET=true` (must equal Entitlements') the period splits at that moment and counters reset; mark dirty |
| `TenantSuspended` | `state = suspended`; rendering frozen (`limit_sync_state.frozen`); counting continues |
| `TenantReactivated` (`source=operator`) | `state = active`; unfreeze; mark dirty. Billing's reactivation arrives as a `TenantEntitlementsChanged` instead |
| `TenantOffboarded` | terminal; stop rendering; no data deleted yet |
| `TenantMembershipsPurged` | purge per §15.2: delete the tenant's metering data (a tombstone in `purged_tenants` drops later records); financial records kept |

Lifecycle events apply last-writer-wins on envelope `time` against `tenant_metering.last_lifecycle_time`; `offboarded` is terminal. A trigger (`usage_offboarded_is_terminal`) backs it in the database.

---

## Reconciliation and trial report

- **UM-O2 / UM-O3** reconcile a month against the provider invoice: a Bedrock CUR CSV read from S3 (`RECON_SOURCE_BUCKET`, Finance owns the files), compared per `backend` and day with `usage_events` through `PROVIDER_MODEL_MAP` (the right-hand side is the AI team's `backend`; unmapped models block the run). Findings over `2 % or 1,000,000` tokens raise `UsageMeteringReconciliationDelta`. The run executes in the api process on the system pool, bounded by `RECON_RUN_TIMEOUT`; `202 {run_id}` answers before it finishes; a failed or stale run restarts under its `run_id`.
- **`trial-usage-report` (daily)** builds the UM-O6 report for a month once every period of it is closed; a month with an open period is skipped and built by a later run. `addon_exhausted_tenants_pct` is an upper bound that includes granted capacity (Finance applies FN-E-2 from Billing's purchase records).
- Both write one AL-5 `commercial.cross_tenant_job.ran` in the result's transaction.

---

## Data model

Database `usage`, three roles: `usage_app` (RLS enforced), `usage_system` (BYPASSRLS, the system pool only) and `usage_migrate` (DDL owner). Detail, grant matrix and database-enforced invariants: [`.claude/database-schema.md`](.claude/database-schema.md).

```mermaid
erDiagram
    tenant_metering ||--o{ usage_periods : "has"
    usage_periods ||--o{ usage_counters : "counts"
    usage_periods ||--o{ period_totals : "closes into (revisions)"
    usage_periods ||--o{ addon_settlements : "settles"
    tenant_metering ||--o{ limit_sync_state : "renders (per target)"
    usage_periods ||--o{ quota_event_log : "raises"
    usage_periods ||--o{ usage_corrections : "corrected by"
    tenant_metering {
        uuid tenant_id PK
        text state
        int entitlement_version
        jsonb effective_limits
        bool is_trial
        timestamptz converted_at
        timestamptz sync_requested_at
        timestamptz last_lifecycle_time
    }
    usage_periods {
        uuid tenant_id
        timestamptz period_start
        timestamptz period_end
        text status "open|closing|closed"
        uuid close_run_id
    }
    usage_events {
        date month PK
        uuid call_id PK
        uuid tenant_id
        bool late
        text payer
        text backend
    }
    usage_counters {
        uuid tenant_id
        text resource
        bigint used_tenant
        bigint used_platform
        text state "none|warned|exceeded"
        bool restore_pending
    }
    period_totals {
        uuid tenant_id
        timestamptz period_start
        int revision
        bigint tokens_total
        bigint late_tokens
    }
    addon_settlements {
        int seq
        uuid request_id UK "UUIDv5, deterministic"
        text kind
        bigint tokens_reported
        text status "pending|recorded|failed"
    }
    limit_sync_state {
        uuid tenant_id
        text target
        text desired_hash
        text acked_hash
        bool frozen
    }
```

| Table | Scope | Purpose |
|---|---|---|
| `tenant_metering` | RLS | per-tenant state, the last ENT-I1 read, conversion and lifecycle times |
| `usage_periods`, `usage_counters` | RLS | periods (one open, no overlap) and the per-resource counters and quota state |
| `usage_events` | RLS, partitioned by month | insert-only usage records, PK `(month, call_id)`; `usage_events_default` catches a missing partition |
| `period_totals` | RLS | immutable closed totals, revisioned |
| `addon_settlements`, `usage_corrections` | RLS | ENT-I3 reports and operator corrections |
| `limit_sync_state` | RLS | desired vs acknowledged render state per target |
| `render_applies` | global | one row per batch written to an enforcement point |
| `quota_event_log` | RLS | once-only quota events |
| `idempotency_records` | global | operator and UM-I2 replay (24 h) |
| `purged_tenants`, `ingest_progress` | global | purge tombstones; the feed's lag for UM-I2 |
| `reconciliation_runs`, `reconciliation_findings`, `trial_usage_reports` | global | reconciliation and the trial report |
| `outbox_events`, `outbox_dead_letters`, `processed_events`, `pending_audit_entries` | platform libraries | outbox, inbox (one ledger per consumer name, including `gateway-usage-q`) and the audit outbox |

**Migrations.** `postgres.MigrateSchema` runs once per release as `usage_migrate` over `MIGRATION_DATABASE_URL` (direct to Postgres: the migration advisory lock is session-scoped and PgBouncer transaction pooling breaks it; an unset variable is an error, never the app DSN). Order: `outbox.ApplySchema`, `inbox.ApplySchema`, `auditoutbox.ApplySchema`, then the domain migrations `000001`…`000008` (`000006` lets `usage_system` delete finished `render_applies` rows; `000007` sets `fillfactor` and autovacuum on the hot counter tables; `000008` adds `quota_event_log.episode` to its key). The migrate session sets `lock_timeout=10s` (`--lock_timeout` in the DSN `options`) so a migration never queues behind a long transaction while the old pods serve (`pgcommon_migrations`). A migration already on `main` is never edited (the guard hook blocks it); changes are additive and two-release backward-compatible.

**Partitions and retention.** `partition-maintenance` creates `usage_events_YYYY_MM` for the current month and the next three and drops months older than `RAW_USAGE_RETENTION_MONTHS` (13) through a SECURITY DEFINER function executable by `usage_system` only; rows in the default partition are counted and alerted, never moved automatically.

---

## Row-Level Security and GUC injection

Tenant-scoped tables have `ENABLE` and `FORCE ROW LEVEL SECURITY` with the policy `tenant_isolation USING (tenant_id = usage_current_tenant())`. `usage_current_tenant()` returns `app.tenant_id` as a uuid, or **NULL** when it is unset, empty, malformed or the nil UUID, so RLS **fails closed** (no rows, never another tenant's) and the nil UUID is never a tenant.

```mermaid
flowchart LR
    H[HTTP handler] -->|port.WithTenant :id| CTX[context]
    CTX --> POOL[usage_app pool\npgcommon GUCProvider]
    POOL -->|BEGIN; set_config app.tenant_id, :id, true| TX[transaction]
    TX --> DB[(RLS tables)]
    SYS[ingest · worker · jobs ·\noutbox · consumers · operator non-tenant routes] --> SPOOL[usage_system pool\nBYPASSRLS, no GUC]
    SPOOL --> DB
```

- The app role has no `BYPASSRLS`; the GUC is set **transaction-locally** (`set_config(…, true)`), the only form safe behind PgBouncer. A non-`LOCAL` `SET app.tenant_id` is blocked by the guard hook and `check-rls-guc.sh`.
- `usage_system` is opened only by `internal/adapter/outbound/postgres/syspool`, which arch-lint keeps out of handlers. The system pool serves ingest, the worker, the jobs, the api's outbox runner, consumers and audit drainer, and the non-tenant operator routes.
- **Known limit:** RLS fails closed by returning no rows, not by erroring; a repository that forgot to bind a tenant reads empty data (a route answers `404`). Every app-pool route binds `:id`, and `test/postgres` checks pooled-backend GUC isolation.

---

## Concurrency and idempotency

| Concern | Mechanism |
|---|---|
| Concurrent ingest | `UPDATE … SET used = used + $n` in key order; deadlock/serialization failure re-runs the batch (3 attempts) |
| Per-tenant add-on state (close, settlement, correction, re-close) | `pg_advisory_xact_lock(hashtext('usage:' \|\| tenant))`, period and counters `FOR UPDATE` |
| One active worker | transaction-scoped advisory lock held by an open transaction |
| Usage record | `(month, call_id)` insert-or-nothing (UE-1) |
| Consumed event | `(envelope id, consumer)` in `processed_events` |
| ENT-I3 call | `request_id` UUIDv5; `addon_settlements.request_id` UNIQUE; Entitlements dedupes |
| Quota event | `quota_event_log` primary key |
| Period close | `(tenant, period_start, revision)`; the status machine |
| Render | `desired_hash` vs `acked_hash`; the configuration API upserts |
| Operator mutation / UM-I2 | `Idempotency-Key` → `idempotency_records` (UM-O2's record is keyed on the route alone) |
| Ordering | SQS is unordered: ENT events are solved by re-reading ENT-I1 and the version guard (USG-INV-7); lifecycle events are last-writer-wins on envelope `time`; usage records commute |

---

## Observability stack

All logs, metrics and traces go through platform-gincommon (LLD B-76); `forbidigo` and arch-lint keep other libraries out.

- **Metrics.** Tier 1 `platform_*` come from the libraries (HTTP from gincommon, `platform_db_*` from pgcommon, messages/outbox/queue depth from platform-events, audit from platform-audit); the service's own are Tier 3 `commercial_usage_metering_*` (27, including the `worker_leader` gauge), created with `gincommon.New*Vec`, with `domain`, `service` and `environment` injected centrally. Labels never hold `tenant_id`, `call_id` or other unbounded values. `outcome` and `route` are reserved by the central vocabulary, so the service uses `result` and `contract`. CronJobs push their registry to the Pushgateway at the end of a run.
- **Checks in CI.** `check-metric-naming.sh` and `scripts/check-metrics.sh` (source), `TestScrapeComplies` (a live scrape validated with `obsregistry.Validate`), `metricslint refs -deny-deprecated` over `deploy/` and the runbooks, and the generated inventory `docs/observability/metric-registry.md` (`make metrics-registry`).
- **Traces.** `InitTracingWithConfig` in every process, including each CronJob (flushed at exit); `NewSpanTracer` gives pgcommon's query spans the same provider; the Entitlements client starts a span per call; trace context is propagated on outbound calls.
- **Logs.** gincommon's logger; one `problem response` line per error (WARN, `traceId`, `type`, `status`, `errorCode`), never the detail. No error text from an unclassified error is logged by the boundary. No content, user id or email is logged (USG-INV-10).
- **Alerts.** A PrometheusRule renders every §11.3 alert scoped to the service; each names a runbook under `docs/runbooks/` (a test requires the file). The set: `UsageMeteringPeriodOverdue`, `…FeedSilent`, `…IngestLag`, `…ContentInFeed`, `…LimitPropagationSlow`, `…LimitRenderFailing`, `…LimitVersionDrift`, `…RestoreHeld`, `…TokenCeilingMismatch`, `…TokenCeilingMissing`, `…AddonSettlementFailed`, `…ReconciliationDelta`, `…PartitionMissing`, `…EntitlementsClientError`, `…OutboxBacklog`, `…DLQNotEmpty`.
- **Health.** `/livez` (process), `/readyz` (pool reaches Postgres; ingest also probes `gateway-usage-q` through `QueueInspector.Health`).

---

## Failure domains

| Failure | Behaviour |
|---|---|
| Entitlements unreachable | Renders keep the last acknowledged state (USG-INV-6); dirty tenants retry with backoff; the close uses the last ENT-I1 read (waits, then closes with it and logs); settlements stay `pending` and retry with the same `request_id` |
| Configuration API unreachable or not acknowledging | Backoff, drift alert, restore events held |
| Token ceiling differs from `V + Sc` | Telemetry and alert after the grace; **never overwritten** (USG-INV-12); a lower ceiling holds token restores |
| Token ceiling key missing | The Rate Limit Service refuses calls (fail-closed); reported as `kind=missing`; no restore |
| Rate-limit Valkey unreachable for the read-back | Check skipped, `acked` unchanged, restores held |
| Usage feed stops | `UsageMeteringFeedSilent` (needs the Gateway traffic metric scraped); totals fill in when it drains |
| API counter source unreachable | Samples skipped; the final sample falls back to the last (known loss logged) |
| Database unavailable | Every process `503`s or stops consuming (`pgcommon.IsUnavailable` → `DB_UNAVAILABLE`); queues hold messages; RTO 30 min |
| Worker leader lost | Standby takes the lock within `LEADER_LEASE_TTL`; applies re-polled by `remote_revision`. Each liveness check is bounded by one tick, so a hung connection loses the lease instead of holding it; `worker_leader` and `UsageMeteringWorkerNoLeader` show it |
| Close job crashes | Resumes from `closing` rows; the deterministic `request_id` prevents a double drawdown |
| ENT-I3 `4xx` (validation) | Settlement `failed`, `UsageMeteringAddonSettlementFailed` |
| Poison message | Dead-lettered per message; `platform_dlq_depth` alert |
| SQS unreachable | The poll observer records nothing (no false "drained"); readiness fails |

---

## Key invariants

Full list: LLD §3.4.

| ID | Invariant | Enforced by |
|---|---|---|
| USG-INV-1 | Never enforces, never blocks | design; the invariant reviewer; no route refuses a tenant call |
| USG-INV-2 | Never computes a limit | every number from ENT-I1; no read of plans or packs |
| USG-INV-3 | A call counts once | `(month, call_id)` PK, one transaction |
| USG-INV-4 | Platform calls never count against a tenant | `payer` split in the counters |
| USG-INV-5 | Restored only when admitted | restore gate on acknowledgement / read-back |
| USG-INV-6 | Last written stays | no write of zero or default on failure |
| USG-INV-7 | Stale renders skipped | version guard |
| USG-INV-8 | Add-on consumption reported exactly once | deterministic `request_id`, UNIQUE |
| USG-INV-9 | Closed totals immutable | no UPDATE/DELETE grant on `period_totals` |
| USG-INV-10 | No content, no user | content-field rejection; no user id stored or logged |
| USG-INV-11 | No IAM calls | NetworkPolicy; no client |
| USG-INV-12 | Never authors the token limit | read-only Valkey ACL; `check-valkey-readonly.sh`; the guard hook; CHECKs on `limit_sync_state` |

---

## Deployment

### Container image — one image, five commands

`api` (`cmd/server`), `ingest`, `worker`, `jobs`, `migrate`: one image, told apart by command and `app.kubernetes.io/component`. Every pod runs as ServiceAccount `commercial-usage-metering` with `app.kubernetes.io/name: commercial-usage-metering` (must match exactly, HLD §5); `test/helm` enforces it.

### Helm chart (`deploy/helm`)

| Resource | Notes |
|---|---|
| `Deployment` api / ingest / worker | api 2 replicas, HPA on CPU; ingest HPA on queue depth or ingest lag (prometheus-adapter by default, KEDA optional); worker 2 replicas, one active; PDBs |
| `CronJob`s | `period-close` `0 0 1 * *`, `period-close-catchup` `5 * * * *`, `late-usage-reclose` `20 3 * * *`, `partition-maintenance` `0 1 * * *`, `trial-usage-report` `0 5 * * *`, `outbox-prune` `0 2 * * *`, `processed-events-prune` `30 2 * * *`; `backoffLimit: 0`, per-job deadlines |
| `Job` `migrate` | `post-install,pre-upgrade` hook; reads only `MIGRATION_DATABASE_URL` from its own Secret |
| `ExternalSecret` | one key set per process; no process reads another's credentials |
| `NetworkPolicy`, `AuthorizationPolicy`, `PeerAuthentication` | the §10.2 access matrix, pinned by `test/helm/access_matrix_test.go`; STRICT mTLS |
| `HTTPRoute`, `SecurityPolicy` | UM-T1 and operator routes on the gateway |
| `ServiceMonitor`, `PrometheusRule` | scrape (port 9090, admitted from `networkPolicy.scrapeNamespace`, `observability`) and the §11.3 alerts |

Staging and prod renders refuse to render without the release pipeline's IRSA role and Postgres CIDRs (`test/helm/testdata/values-pipeline.yaml`), and refuse the dev-only `ENTITLEMENTS_SERVICE_TOKEN` in any `optionalSecretKeys` or `externalSecret.optionalKeys` (Entitlements admits this service by its mesh principal). Both overlays set `cronjobs.holdPeriodClose: true`: `period-close`, `period-close-catchup` and `late-usage-reclose` (the jobs that publish `UsagePeriodClosed`) are suspended until Audit Log confirms the `usage-audit-q` filter (D-33); set it `false` then.

### Migration and go-live safety

- Schema changes are additive and two-release backward-compatible; the migrate hook runs before the new pods.
- **Do not deploy** to an environment until Entitlements confirms `FEATURE_CONVERSION_RESET=true` is deployed there (both default to `true`; they differ only jointly, as a rollback). Do not enable period closes in a shared environment until Audit Log confirms the `usage-audit-q` filter is set. Do not set `GATEWAY_CONFIG_BASE_URL` before the Gateway allow-list contract is agreed. Re-run the Entitlements contract test before the first deployment to each environment. Go-live gates: LLD §13.4.

---

## Testing strategy

| Layer | Location | What |
|---|---|---|
| Unit | `internal/**/_test.go`, `test/unit/` | domain (periods, quota §8.3, add-on §8.5, settlement ids), services, handlers, decoders, the feed handler (including the AI team's captured message as a fixture), metrics |
| Postgres | `test/postgres/` (testcontainers) | schema, RLS and pooled-backend GUC isolation, the exact grant matrix, DB-enforced invariants, stores, the inbox (`ProcessOnce`, `ProcessBatchOnce`), partitions, close, sync, reports |
| Integration | `test/integration/` | cross-service; the Entitlements contract test (ENT-I1, ENT-I3, UM-I2, ENT-D13) runs only when `ENTITLEMENTS_CONTRACT_URL` and `ENTITLEMENTS_CONTRACT_DB` are set |
| Helm | `test/helm/` | pod identity, the CD-19 access matrix, secrets per process, CronJobs, routes, guards, alerts and their runbooks |
| e2e | `test/e2e/` | the router wired as in `cmd/server` |

CI gates (`make ci`): tidy, fmt-check, vet, `golangci-lint` (with the `forbidigo` platform-library rules), `go-arch-lint`, `check-metrics`, `invariant-checks` (RLS GUC, Valkey read-only, database access, outbox access, events platform, events bypass), tests with a **95 % coverage gate**, build. Plus `make metrics-lint`, `make helm-check` (lint, kubeconform on four overlays, promtool) and Swagger drift. Contract note: a pinned copy of the feed schema and the produced-event schemas are derived from `api/asyncapi.yaml` (`make extract-schemas`).

---

## Consumer conformance checklist

For a team that consumes this service's events or calls its routes.

- **`UsagePeriodClosed`** is revisioned (`revision + 1`, a newer envelope `time`) and is the authoritative close signal (Billing reads last periods from it, not from UM-I1).
- **Quota events** inform, they never gate; consume `TenantQuotaRestored` only as "the enforcement point admits the tenant again".
- **UM-I1** (`GET /api/v1/internal/tenants/:id/usage`) has no consumer yet; a team that starts calling it needs a contract test against `UsageView`.
- **UM-I2** is for Entitlements' reconciler only (mTLS principal); anything but `200` or `404 TENANT_NOT_METERED` must keep the pack active.
- **Errors** are RFC 9457 problems; branch on `errorCode`, not `detail`. A `404` from this service on a tenant route can mean "not metered yet" (`TENANT_NOT_METERED`).
- **Entitlements contract:** ENT-I1 `404` is an unknown tenant only with `errorCode: "NOT_FOUND"`; `ROUTE_NOT_FOUND` and `405` are client defects.

---

## Threat model

| Threat | Mitigation |
|---|---|
| A tenant reads another tenant's usage | RLS (fail-closed) with a transaction-local GUC; `x-tenant-id == :id` on tenant routes; a mismatch is `403 TENANT_MISMATCH` |
| A non-operator calls an operator route | `platform_operator` re-checked in the handler before any database access; `x-user-id` required; `reason` on every mutation; AL-5 entry |
| A caller other than Entitlements settles a pack | UM-I2 admits only Entitlements' mTLS principal (`CALLER_NOT_ADMITTED`); Istio `AuthorizationPolicy` mirrors it; a `helm` test fails on an extra principal |
| This service writes the token ceiling or counters | read-only Valkey ACL user; `MGET` only; the guard hook, `check-valkey-readonly.sh`, CHECKs on `limit_sync_state` |
| Prompt or answer text, user id or email reaches the service | content fields rejected to the DLQ and alerted (`UsageMeteringContentInFeed`); `capability` truncated to 64 characters and never a label |
| A forged or replayed feed message | queue policy accepts only the topic's ARN; the inbox and `(month, call_id)` make replay a no-op |
| Double drawdown | deterministic `request_id`, UNIQUE, Entitlements dedupes |
| A stolen cross-tenant credential | the system pool's DSN is its own Secret key, read only by the processes that need it; `usage_system` is opened only in `syspool` |
| Error responses leak internals | the global handler drops detail on 5xx; readiness names a check, never an error; the boundary logs types, not text |
| Cardinality attack on metrics | no unbounded labels; `obsregistry.Validate` and the naming checks run in CI |
| DDL over the wrong role or pooler | `MIGRATION_DATABASE_URL` is required (no fallback to the app DSN) and direct to Postgres |

Data protection: no prompt or response content, no user id, no email, no card data. Personal-data inventory, tenant purge and retention: LLD §15. Data residency follows the platform region (§15.4).

---

## Developer tools

```bash
make setup            # .env from .env-example; git hooks
make docker-up        # Postgres (5437) + PgBouncer (5436) + Valkey (6385) + floci (4571) + floci-ui (4506, console)
make migrate          # MIGRATION_DATABASE_URL, usage_migrate
make run / run-ingest / run-worker
make run-job JOB=period-close     # period-close | period-close-catchup | late-usage-reclose | trial-usage-report | partition-maintenance | outbox-prune | processed-events-prune
make ci               # the full gate
make test-unit        # no Docker
make test-postgres    # testcontainers: schema, RLS, grants, invariants
make test-integration # cross-service
make test-helm        # chart rules
make helm-check       # lint, template, kubeconform, promtool
make metrics-lint     # naming, registry, references, inventory
make metrics-registry # regenerate docs/observability/metric-registry.md
make arch-lint        # go-arch-lint
make swag             # regenerate docs/swagger/
make extract-schemas  # event schemas from api/asyncapi.yaml
```

Claude Code guard hooks (`.claude/hooks/`) block edits to `.env`, to a migration already on `origin/main`, a non-`LOCAL` `SET app.tenant_id`, `database/sql`, the SNS/SQS SDK outside `cmd/server/main.go`, `outbox.Enqueue*` outside `eventbus/publisher.go`, `internal/core` importing an adapter, and any write to `quota:tenant:*` or `quota:usage:*`. Three read-only review agents (`invariant-reviewer`, `docs-consistency-reviewer`, `contract-checker`) run on a diff before a PR.

---

## Documentation assets

| Asset | Purpose |
|---|---|
| [`docs/lld/commercial-lld-usage-metering-service.md`](docs/lld/commercial-lld-usage-metering-service.md) | The approved design (rev 0.5) |
| [`docs/lld/rev-0.6-pending.md`](docs/lld/rev-0.6-pending.md) | Every change found while building; applied to the LLD in the next revision |
| [`docs/errors.md`](docs/errors.md) | RFC 9457 error catalog |
| [`docs/runbooks/`](docs/runbooks/README.md) | One runbook per alert, with escalation |
| [`docs/observability/metric-registry.md`](docs/observability/metric-registry.md) | Generated metric inventory |
| [`.claude/database-schema.md`](.claude/database-schema.md) | Roles, RLS, grant matrix, DB-enforced invariants, partitions |
| [`api/asyncapi.yaml`](api/asyncapi.yaml), [`docs/swagger/`](docs/swagger/) | Event and HTTP contracts |
| [`docs/contract-findings/`](docs/contract-findings/) | Cross-team contract findings and replies |
| [`CHANGELOG.md`](CHANGELOG.md), [`CONTRIBUTING.md`](CONTRIBUTING.md) | Release notes; how to extend the service |
