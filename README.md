# commercial-usage-metering-service

The Usage & Metering service of the Commercial domain: it **counts** each tenant's metered consumption (LLM tokens from the AI team's usage feed, API requests sampled from the ingress counters), **raises** quota events, **propagates** Entitlements' limits to the enforcement points, **reads back** the token ceiling Entitlements publishes, **closes** monthly periods and **reports add-on consumption** to Entitlements. It **never enforces**: the Gateway and the ingress do.

**Repository:** `github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service`
**Module:** Go 1.26.11 · private module · deployed as five commands from one image (`cmd/server` = api, `cmd/ingest`, `cmd/worker`, `cmd/jobs`, `cmd/migrate`)
**Design:** LLD **rev 0.5, approved** (`docs/lld/commercial-lld-usage-metering-service.md`) on Commercial HLD v0.73. Where the LLD and the HLD disagree, the HLD wins. Every change found while building is in [`docs/lld/rev-0.6-pending.md`](docs/lld/rev-0.6-pending.md) (B-1 to B-76); the approved LLD is not edited during the build.
**Status:** phases P0 to P8 are built and merged (scaffold, schema, domain and Entitlements client, ingest, limit path and lifecycle, period close and settlements, tenant/internal/operator APIs, reconciliation and trial report, the Helm chart). **Not deployed yet**: see [Deployment](#deployment) and the go-live gates (LLD §13.4). History: [CHANGELOG.md](CHANGELOG.md).

---

## Mental model

| This service owns | It does NOT own |
|---|---|
| `usage_events` — one row per Gateway call, insert-only, partitioned by month; PK `(month, call_id)` | Limits and entitlements, plan catalog, add-on packs, overrides (**Entitlements**) |
| `usage_periods`, `usage_counters` — the tenant's period and the per-resource counters (`used_tenant`, `used_platform`) with the quota state | The enforcement counters `quota:usage:*` (**Rate Limit Service**) and the token ceiling `quota:tenant:*` (**Entitlements**, ENT-D13): this service reads them, never writes |
| `period_totals` — immutable closed totals, revisioned; `usage_corrections` — operator corrections | Prices, invoices, payments, the invoice-side of a drawdown (**Billing**) |
| `addon_settlements` — add-on consumption reported to Entitlements (ENT-I3), one deterministic `request_id` each | The add-on balance and the FIFO drawdown itself (**Entitlements**) |
| `limit_sync_state`, `render_applies` — desired vs acknowledged limits per enforcement target | Enforcing anything (**Gateway**, **ingress**) |
| `quota_event_log` — once-only quota events | Tenant identity, roles, sessions (**IAM**; this service never calls IAM, USG-INV-11) |
| `reconciliation_runs/findings`, `trial_usage_reports` | The provider's invoice (**Finance**'s Bedrock CUR export, read-only) |
| the produced events `TenantQuotaWarning`, `TenantQuotaExceeded`, `TenantQuotaRestored`, `UsagePeriodClosed` | The usage feed's producer side (**AI team**: collector, forwarder, topic) |

---

## Why this service exists

Entitlements decides *what a tenant may use*; the Gateway and the ingress decide *whether a call is allowed*. Nobody else knows *what the tenant has used* across both resources, can tell the tenant about it, or can tell Billing what an add-on pack really cost. This service is that one place:

- The UI and Support get one usage view per tenant (UM-T1, UM-O1) with the plan quota and the add-on split.
- Finance and Billing get closed, revisioned totals (`UsagePeriodClosed`) and a reconciliation against the provider's invoice.
- Entitlements gets exactly-once add-on drawdowns (ENT-I3, UM-I2) without having to count anything itself.
- Tenants get `TenantQuotaWarning`, `TenantQuotaExceeded` and a `TenantQuotaRestored` that is sent **only** once the enforcement point really admits them again (USG-INV-5).

The boundaries are enforced structurally, not by convention: a token ceiling is only ever *read* (read-only Valkey ACL, a guard hook and a CI script), `internal/core` imports no adapter, and the Postgres role that bypasses RLS is opened in exactly one package. See [ARCHITECTURE.md](ARCHITECTURE.md) and the invariant table there.

---

## API overview

**10 business routes** plus health, docs and the event contract. Source of truth: `internal/adapter/inbound/http/router.go` and `usage_handler.go`; the OpenAPI spec is `docs/swagger/` (`make swag`).

**Middleware chain:** `gin.New()`, then `gincommon.ObservabilityMiddlewares` (panic recovery, request id, tracing, metrics, logging, timeout and the **global RFC 9457 error handler**); route guards are in the handlers (operator role and tenant checks run before any database access). Operator routes answer `Cache-Control: no-store`. Request bodies are capped at 16 KiB (`413` above).

### Tenant route (1)

| # | Method & path | Purpose |
|---|---|---|
| UM-T1 | `GET /api/v1/tenants/:id/usage` | The current period: consumption, limits, remaining, plan quota and add-on split, status, activation. `tenant_owner` / `tenant_admin`; `x-tenant-id` must equal `:id`. `404 TENANT_NOT_METERED` until the first ENT-I1 read (seconds after the first record) |

### Internal routes (2) — mesh mTLS + NetworkPolicy + a caller principal

| # | Method & path | Caller | Purpose |
|---|---|---|---|
| UM-I1 | `GET /api/v1/internal/tenants/:id/usage` | `INTERNAL_READ_PRINCIPALS` (Entitlements, Billing) | The UM-T1 body without role checks. No consumer calls it yet |
| UM-I2 | `POST /api/v1/internal/tenants/:id/usage/addon-settlements` | Entitlements' `addon-expiry` only | Settle the add-on consumption so far this period **before a pack expires**. Body `{"reason":"pack_expiry","addon_id":"<uuid>"}`, header `Idempotency-Key: settle:<addon_id>:<expires_at>:<attempt_at>`. `200 {tokens_settled}`; `503 INGEST_BEHIND` while the feed lags more than `SETTLEMENT_MAX_INGEST_LAG`; `404 TENANT_NOT_METERED`. Off until `FEATURE_ADDON_DRAWDOWN` |

### Operator routes (7) — `platform_operator` only

Every mutation needs a non-empty `reason` (`400 REASON_REQUIRED`; over 1000 characters or with a NUL is `400 VALIDATION_FAILED`, so the AL-5 entry fits Audit Log's 8 KiB metadata cap) and, where marked, an `Idempotency-Key` (replayed for 24 h). Each is attributed to `x-user-id` and audited (AL-5).

| # | Method & path | Purpose |
|---|---|---|
| UM-O1 | `GET /api/v1/operator/tenants/:id/usage?month=YYYY-MM` | A tenant's month: counters or every closed revision, settlements, corrections, sync state per target |
| UM-O2 | `POST /api/v1/operator/usage/reconciliation-runs` | Reconcile a month against the provider's export (`reason`, `Idempotency-Key`; `202 {run_id}`; `409 RUN_EXISTS`) |
| UM-O3 | `GET /api/v1/operator/usage/reconciliation-runs/:run_id` | A run's totals and findings (`404 RUN_NOT_FOUND`) |
| UM-O4 | `POST /api/v1/operator/tenants/:id/usage/corrections` | Record a metering correction (`month`, `resource`, `delta`, `reason`, optional `shortfall_ref`); `201 {correction_id, applied_revision}`; re-closes a closed period |
| UM-O5 | `POST /api/v1/operator/tenants/:id/usage/limit-sync` | Queue a re-read of ENT-I1 and a re-render; `202 {desired_version}` |
| UM-O6 | `GET /api/v1/operator/usage/reports/trial-usage?month=` | Trial usage report: JSON, or CSV with `Accept: text/csv` (`404 REPORT_NOT_FOUND`) |
| UM-O7 | `GET /api/v1/operator/usage/sync-drift` | Tenants whose acknowledged version lags the desired one, worst first (`?limit` 1–1000) |

`x-tenant-id` is `:id` on UM-O1, O4 and O5 and the nil UUID on O2, O3, O6 and O7 (the nil UUID is never a tenant). Authorization detail: LLD §10.4.

### Infrastructure routes

| Path | Purpose |
|---|---|
| `GET /livez` | Process liveness |
| `GET /readyz` | Readiness: the pool reaches Postgres (ingest also probes `gateway-usage-q`); a failing check is a `503` problem that names the check, never its error |
| `GET /metrics` (port 9090) | Prometheus (admitted from the `observability` namespace), a dedicated listener |
| `GET /swagger/index.html` | API docs (on in dev; `DOCS_AUTH_TOKEN` guards it elsewhere; a missing token is a `401` problem) |
| `GET /asyncapi` | The event contract (`api/asyncapi.yaml`) |

---

## Input validation and errors

Every HTTP error is an [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem (`application/problem+json`) written by platform-gincommon's global handler; handlers only call `gincommon.AbortWithProblem`. The catalog of codes is [`docs/errors.md`](docs/errors.md), defined in one file (`internal/adapter/inbound/http/problems.go`).

```json
{
  "type": "https://errors.company.com/usage/reason-required",
  "title": "Reason required",
  "status": 400,
  "detail": "reason is required",
  "instance": "/api/v1/operator/tenants/7c9e…/usage/corrections",
  "traceId": "4bf92f3577b34da6a3ce929d0e0e4736",
  "errorCode": "REASON_REQUIRED",
  "timestamp": "2026-12-02T10:45:22Z"
}
```

Validation failures use the platform's type and list the fields:

```json
{
  "type": "https://errors.company.com/platform/validation-failed",
  "title": "Validation failed",
  "status": 400,
  "instance": "/api/v1/operator/tenants/7c9e…/usage/corrections",
  "traceId": "4bf92f3577b34da6a3ce929d0e0e4736",
  "errorCode": "VALIDATION_FAILED",
  "timestamp": "2026-12-02T10:45:22Z",
  "validationErrors": [
    { "field": "delta", "message": "must be a non-zero integer" }
  ]
}
```

| Status | `errorCode` examples |
|---|---|
| 400 | `VALIDATION_FAILED`, `REASON_REQUIRED`, `CORRECTION_BELOW_ZERO`, `INVALID_MONTH` |
| 403 | `INSUFFICIENT_ROLE`, `TENANT_MISMATCH`, `CALLER_NOT_ADMITTED` |
| 404 | `TENANT_NOT_METERED`, `PERIOD_NOT_FOUND`, `RUN_NOT_FOUND`, `REPORT_NOT_FOUND`, `ROUTE_NOT_FOUND` |
| 405 | `METHOD_NOT_ALLOWED` (a known route, the wrong method) |
| 409 | `RUN_EXISTS`, `IDEMPOTENCY_KEY_REUSED` |
| 413 | a body over 16 KiB |
| 503 | `DB_UNAVAILABLE`, `ENTITLEMENTS_UNAVAILABLE`, `INGEST_BEHIND`, `SETTLEMENT_DISABLED`, `SERVICE_UNAVAILABLE` (`/readyz`) |

Branch on `errorCode`, not `detail`. A 5xx never carries `detail`.

### Notable validation rules

- `:id`, `x-user-id` and run ids must be UUIDs; the nil UUID is never a tenant.
- Corrections: `month` is `YYYY-MM` and not in the future; `resource` is `llm_tokens` or `api_requests`; `delta` is a non-zero integer; the correction may not take a total below zero (`CORRECTION_BELOW_ZERO`).
- Reconciliation: `month` must have ended; `provider` is `bedrock`; `source_kind` is `cur` or `manual`; `source_ref` must be `s3://<RECON_SOURCE_BUCKET>/<key>` (no `..`).
- `Idempotency-Key` is required on UM-I2, UM-O2, UM-O4 and UM-O5; reusing a key with a different request is `409 IDEMPOTENCY_KEY_REUSED`.
- Usage-feed records (not an HTTP route): a record naming `prompt`, `completion`, `messages` or `content` at any depth is rejected to the DLQ and alerts (USG-INV-10); `capability` is truncated to 64 characters.

---

## Architecture

The full document, with diagrams of every flow, is **[ARCHITECTURE.md](ARCHITECTURE.md)**. The short version:

```
cmd/server/     api: HTTP, outbox runner, envelope consumers, audit drainer
cmd/ingest/     usage-feed batch consumer (gateway-usage-q)
cmd/worker/     leader-elected: limit render, token-ceiling read-back, API sampling, resync
cmd/jobs/       --job=<name> CronJobs (7)
cmd/migrate/    schema migrations (Helm hook)
internal/core/ domain (stdlib only) → port → service
internal/adapter/
  inbound/      http · feed (platform-events batch handler) · consumer (platform-events handlers)
  outbound/     postgres (+ syspool) · entitlementsclient · ratelimitconfig · valkey (read-only)
                s3source · eventbus (outbox, Glue, schemas) · metrics
test/           unit · postgres (testcontainers) · integration · e2e · helm
```

### Dependency rules (enforced by `go-arch-lint` in CI)

`domain` imports the standard library only; `port` imports `domain`; `service` imports `domain` and `port`; adapters implement ports and never import each other except `syspool` and `eventbus` (which build on the postgres adapter). `cmd/*/main.go` are the only composition roots. Vendors are allow-listed per component: `net/http` and gin stay in the HTTP adapter and `cmd`; the SQS and Glue SDK clients are created only in `cmd/server/main.go`.

### Storage and messaging

| Resource | Use |
|---|---|
| PostgreSQL (`usage`) via PgBouncer | App pool `usage_app` (RLS, tenant bound per transaction) and system pool `usage_system` (BYPASSRLS: ingest, worker, jobs, outbox runner, consumers, non-tenant operator routes). Migrations over a direct connection as `usage_migrate` |
| rate-limit Valkey (**read-only** ACL user) | The token ceilings and the API request counters, `MGET` only. No Valkey of our own is used |
| SNS `usage-events` | Produced events, Glue-framed (registry `usage-events`), through the transactional outbox |
| SQS `gateway-usage-q`, `entitlement-usage-q`, `tenant-usage-q`, `membership-usage-q` (+ `-dlq`) | Consumed events; each queue has a DLQ (`maxReceiveCount` 5), an SNS filter and a queue policy accepting only its topic |
| S3 `RECON_SOURCE_BUCKET` | Finance's Bedrock CUR exports, read-only |
| Pushgateway | CronJob metrics at the end of a run |

### Shared library dependencies

| Library | Used for |
|---|---|
| `platform-gincommon/v2` v2.8.0 | Logger, **all metrics**, tracing, RFC 9457 errors, request middleware |
| `platform-pgcommon/v2` v2.1.0 | Pools, config from the environment, transactions and retry, error classification, migrations, query spans |
| `platform-events/v2` v2.4.0 | Outbox, inbox (dedup), the SQS consumers (envelope and batch), DLQ forwarding, queue inspector, Glue codec |
| `platform-audit` v0.1.2 | The AL-5 audit outbox and its drainer |

These are the **only** route to logs, metrics, traces, the database, events and error bodies; `forbidigo`, `go-arch-lint` and guard scripts keep it that way (LLD rev 0.6 B-76).

---

## Integrating with other services

### 1. Entitlements — the other half of the contract

This service *reads* ENT-I1 (`GET /api/v1/internal/tenants/:id/entitlements`, 2 s timeout) and *calls* ENT-I3 (add-on drawdown, deterministic `request_id`, same id on every retry). Entitlements calls UM-I2 before a pack expires and publishes `TenantEntitlementsChanged` (we mark the tenant dirty and re-read, we never trust the event body) and the token ceiling `quota:tenant:{id}:llm_token_quota_monthly = V + Sc` (we only read it back). `FEATURE_CONVERSION_RESET` **must equal Entitlements'**: both default to `true`. The contract test `test/integration/entitlements_contract_test.go` runs against a real Entitlements; re-run it before the first deployment to each environment ([results](docs/contract-findings/2026-12-01-entitlements-contract-test-results.md)).

### 2. AI team — the usage feed

The feed is one `ModelCallCompleted` platform envelope per Gateway call on `gateway-usage-q`, with a **UUID `id`** and the usage record as `data` (a record, `{"records":[…]}` or an array). Anything else is dead-lettered (LLD B-73). Hand-off and replies: [`docs/contract-findings/2026-12-02-handoff-to-ai-team-usage-feed-envelope.md`](docs/contract-findings/2026-12-02-handoff-to-ai-team-usage-feed-envelope.md). The feed stays **off** until the AI team says it is live; keep `INGEST_REQUIRE_PAYER=false` until then. The Gateway allow-list renderer is built against the unagreed `{tenant_id, tier}` body (UM-OQ-11) and stays off while `GATEWAY_CONFIG_BASE_URL` is unset.

### 3. Billing — events only

Billing consumes `UsagePeriodClosed` (revisioned: a late record or a correction produces `revision + 1` with a newer envelope time). It may call UM-I1 (no caller yet). We never call Billing.

### 4. Audit Log — `usage-audit-q`

The AL-5 entries (`commercial.cross_tenant_job.ran`, `commercial.usage.corrected`) go through platform-audit's outbox; the api's drainer delivers them, and the api logs platform-audit's admission probe once at start (a refusal is never fatal; entries wait). **Do not enable period closes in a shared environment** until Audit Log confirms the `usage-audit-q` filter for `UsagePeriodClosed` is set there.

### 5. Platform edge — gateway, ingress and Valkey

The ingress configuration API (`ratelimitconfig`) and the read-only rate-limit Valkey are Platform edge's; UM-O3 to UM-O7 are accepted into the gateway catalogue. A new caller, path or egress peer needs the LLD table, the NetworkPolicy and `test/helm/access_matrix_test.go` changed together.

### 6. Subscribing to our events

| Event | SNS topic | Notes |
|---|---|---|
| `TenantQuotaWarning` | `usage-events` | At 80 % (`QUOTA_WARNING_PCT`) of a finite limit, once per limit value within an episode (a `TenantQuotaRestored` starts the next) |
| `TenantQuotaExceeded` | `usage-events` | At 100 %; informs, never gates (the Gateway already refuses) |
| `TenantQuotaRestored` | `usage-events` | Only when every enforcement target admits the tenant again (`cause`: `limit_raised`, `window_reset`, …) |
| `UsagePeriodClosed` | `usage-events` | Per tenant and period, revisioned; filtered to Billing and Audit Log |

**Notification** consumes the three quota events on `usage-notification-q` (filter on `EventType`; not `UsagePeriodClosed`) for the warning, exceeded and restored emails. It reads `resource`, `period_end`, `threshold_pct`, `plan_code` and, on a restore, `cause`; none carries personal data, and Notification reads the billing contact and branding from Billing and Entitlements itself. `test/unit/notification_contract_test.go` pins these fields.

**Retrieval & Generation** (AI team) consumes `TenantQuotaRestored` on `usage-rag-q` to resume runs suspended on quota: `resource = llm_tokens` resumes them, `api_requests` is acknowledged and ignored. It decodes Glue (their PR #32, merged). It calls no API of ours and touches no quota key. Platform provisions the subscription (`EventType = TenantQuotaRestored`, raw delivery). Check: [`docs/contract-findings/2026-12-03-retrieval-generation-compat-check.md`](docs/contract-findings/2026-12-03-retrieval-generation-compat-check.md).

Events are plain envelopes (platform-events), Glue-framed outside dev, with an `EventType` message attribute for SNS filters. Schemas: `internal/adapter/outbound/eventbus/schemas/` (derived from `api/asyncapi.yaml` by `make extract-schemas`).

### 7. Background jobs you may observe

7 CronJobs, one Helm manifest, each `cmd/jobs --job=<name>` on the same image:

| CronJob (`--job=`) | Schedule (UTC) | Purpose |
|---|---|---|
| `period-close` | `0 0 1 * *` | Close every period that ended, report add-on consumption (ENT-I3), open the new month, request the new-month render |
| `period-close-catchup` | `5 * * * *` | Resume any period overdue past `PERIOD_OVERDUE_AFTER` (a crashed close) |
| `late-usage-reclose` | `20 3 * * *` | Re-close a period that has late records not yet included, within `LATE_RECORD_REVISION_WINDOW` (14 days) |
| `partition-maintenance` | `0 1 * * *` | Create `usage_events` partitions (this month + 3), drop those past `RAW_USAGE_RETENTION_MONTHS` (13) |
| `trial-usage-report` | `0 5 * * *` | Build the UM-O6 report for a fully closed month |
| `outbox-prune` | `0 2 * * *` | Delete published `outbox_events` older than 8 days |
| `processed-events-prune` | `30 2 * * *` | Delete `processed_events` older than 14 days per consumer, `idempotency_records` older than 24 h, and finished `render_applies` older than `RENDER_APPLIES_RETENTION_DAYS` (30) |

Each close job writes one AL-5 entry per run and pushes its metrics to the Pushgateway at the end.

---

## Local development

### Prerequisites

- Go 1.26.11+ (matches `go.mod`)
- Docker (Postgres + PgBouncer + Valkey + floci + floci-ui; testcontainers for the Postgres tests)
- `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` and an SSH key registered with the org (the `platform-*` modules are private)
- `jq` (the Claude Code guard hook needs it); `golangci-lint` is a Go tool (`go tool golangci-lint`), no separate install

### Setup

```bash
git clone git@github.com:BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service.git
cd commercial-usage-metering-service
make setup        # .env from .env-example; install git hooks
make docker-up    # PostgreSQL 19 :5437, PgBouncer :5436, Valkey :6385, floci :4571 (SNS/SQS/Glue), floci-ui :4506 (console)
make migrate      # apply the schema as usage_migrate (MIGRATION_DATABASE_URL)
make run          # api on :8080, metrics on :9090 (needs docker-up: the consumer queues)
```

Host ports are offset so this runs next to IAM and Entitlements.

### Common commands

```bash
make run-ingest                  # the feed consumer (needs gateway-usage-q from floci)
make run-worker                  # leader-elected worker (FEATURE_LIMIT_RENDER is off by default)
make run-job JOB=period-close    # a CronJob: period-close | period-close-catchup | late-usage-reclose |
                                 #   trial-usage-report | partition-maintenance | outbox-prune | processed-events-prune
make ci                          # tidy, fmt-check, vet, lint, arch-lint, check-metrics, invariant-checks,
                                 #   test-ci, coverage-gate (95 %), build
make test-unit                   # no Docker
make test-postgres               # schema, RLS, grants, invariants (testcontainers)
make test-integration            # cross-service; the Entitlements contract test skips unless configured
make test-helm                   # chart rules
make helm-check                  # helm lint + template + kubeconform (four overlays) + promtool
make metrics-lint                # naming, registry, references in alerts and runbooks, inventory
make metrics-registry            # regenerate docs/observability/metric-registry.md
make arch-lint                   # go-arch-lint
make swag                        # regenerate docs/swagger/ (commit it)
make extract-schemas             # event schemas from api/asyncapi.yaml
make schema-register             # register the produced schemas in the Glue registry (floci or AWS)
make schema-verify               # check each resolves to an AVAILABLE version (before a deploy)
make help                        # every target, grouped
```

### Running a single test

```bash
go test ./internal/adapter/inbound/feed/ -run TestForwarderMessage -v
go test -tags integration ./test/postgres/ -run TestInbox -count=1
go test -tags helm ./test/helm/ -run TestAuthorizationPolicy_Matrix
```

### Calling the API locally

The gateway injects identity headers in a cluster; locally you send them yourself.

```bash
TENANT=aaaaaaaa-0000-4000-8000-000000000001
OPERATOR=bbbbbbbb-0000-4000-8000-000000000002

# UM-T1: a tenant's current usage
curl -s localhost:8080/api/v1/tenants/$TENANT/usage \
  -H "x-user-id: $OPERATOR" -H "x-tenant-id: $TENANT" -H "x-tenant-roles: tenant_owner"

# UM-O4: a correction (operator, with a reason and an Idempotency-Key)
curl -s -X POST localhost:8080/api/v1/operator/tenants/$TENANT/usage/corrections \
  -H "x-user-id: $OPERATOR" -H "x-tenant-id: $TENANT" -H "x-tenant-roles: platform_operator" \
  -H "Idempotency-Key: demo-1" -H "Content-Type: application/json" \
  -d '{"month":"2026-11","resource":"llm_tokens","delta":-1000,"reason":"duplicate span batch"}'

# UM-O7: limit drift across tenants (x-tenant-id is the nil UUID)
curl -s localhost:8080/api/v1/operator/usage/sync-drift \
  -H "x-user-id: $OPERATOR" -H "x-tenant-id: 00000000-0000-0000-0000-000000000000" -H "x-tenant-roles: platform_operator"
```

A tenant with no ENT-I1 read yet is `404 TENANT_NOT_METERED`; set `ENTITLEMENTS_BASE_URL` to a running Entitlements (or its dev token, `ENTITLEMENTS_SERVICE_TOKEN`) to see real limits. There is no local rate-limit Valkey: leave `APICOUNT_VALKEY_URL` unset and the worker's ceiling check reports `result=error` and raises no mismatch.

### Developer tools

- **Swagger UI** at `http://localhost:8080/swagger/index.html` (dev).
- **Claude Code guard hooks** (`.claude/hooks/`): block `.env` edits, an edit to a migration already on `origin/main`, a non-`LOCAL` `SET app.tenant_id`, `database/sql`, the SQS/SNS SDK outside `cmd/server/main.go`, `outbox.Enqueue*` outside `eventbus/publisher.go` and any write to `quota:tenant:*` / `quota:usage:*` (USG-INV-12).
- **Review agents** (`.claude/agents/`, read-only): `invariant-reviewer`, `docs-consistency-reviewer`, `contract-checker`; run on a diff before a PR.

---

## Testing the event pipeline locally

Produced events go **transactional outbox → SNS → SQS**; consumed events arrive on the four queues. `scripts/init-floci.sh` creates the local topology when `make docker-up` starts floci: the topic `usage-events`, the upstream topics `gateway-events`, `entitlement-events`, `iam-tenant-events` and `iam-membership-events`, the four owned queues each with a `-dlq`, raw delivery, the `EventType = ModelCallCompleted` filter on `gateway-usage-q`, and the Glue registry `usage-events` with one schema per produced event.

```
usage record  ──▶ SNS gateway-events ──(raw, EventType filter)──▶ SQS gateway-usage-q
                                                                      │  batch consumer (≤ 10 per receive)
                                                                      ▼
                                           inbox claim + usage_events + counters + outbox_events  (one tx)
                                                                      │  outbox runner (500 ms)
                                                                      ▼
                                              SNS usage-events (Glue-framed)  ──▶ subscribers
```

### Step 1 — Start infrastructure and the processes

```bash
make docker-up && make migrate
make run &          # api: consumers + outbox runner
make run-ingest &   # the feed consumer
```

### Step 2 — Publish a usage record

The body must be a platform envelope with a UUID `id` (a captured AI-team message is in `internal/adapter/inbound/feed/testdata/forwarder_message.json`; give it a fresh `id` and `call_id`, and a recent `timestamp`).

```bash
export AWS_ENDPOINT_URL=http://localhost:4571 AWS_REGION=ap-south-1 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
aws sns publish \
  --topic-arn arn:aws:sns:ap-south-1:000000000000:gateway-events \
  --message file://my-message.json \
  --message-attributes '{"EventType":{"DataType":"String","StringValue":"ModelCallCompleted"}}'
```

### Step 3 — Inspect the effect

```bash
psql postgres://usage_system:devpassword@localhost:5437/usage -c \
  "SELECT tenant_id, resource, used_tenant, used_platform, state FROM usage_counters;"
psql postgres://usage_system:devpassword@localhost:5437/usage -c \
  "SELECT event_id, consumer FROM processed_events WHERE consumer='gateway-usage-q' ORDER BY processed_at DESC LIMIT 5;"
psql postgres://usage_system:devpassword@localhost:5437/usage -c \
  "SELECT id, event_type, published_at FROM outbox_events ORDER BY id DESC LIMIT 5;"
```

A message that cannot be applied (not an envelope, a non-UUID `id`, a content field, a future timestamp) lands in `gateway-usage-q-dlq`:

```bash
aws sqs receive-message --queue-url http://localhost:4571/000000000000/gateway-usage-q-dlq --attribute-names All
```

### Troubleshooting events

| Symptom | Likely cause |
|---|---|
| Nothing arrives in `gateway-usage-q` | The message lacks the `EventType` attribute (the subscription filters on it), or the topic is not `gateway-events` |
| The record goes to the DLQ with reason `decode` | The body is not an envelope (a bare record or array); the library parses an envelope only |
| Reason `invalid` | A non-UUID envelope `id`, a record without `payer` while `INGEST_REQUIRE_PAYER=true`, or a record `tenant_id` that differs from the envelope's |
| Reason `future_time_clamp` / `past_time_clamp` | A `timestamp` more than `MAX_FUTURE_SKEW` (300 s) ahead, or in a period that ended more than `LATE_RECORD_REVISION_WINDOW` (14 days) + a day ago (it can no longer be re-closed) |
| Counters do not move, no error | The `id` was already claimed (the inbox skipped a duplicate) or the `call_id` already exists for that month (UE-1) |
| `outbox_events` rows stay unpublished | No `SNS_TOPIC_USAGE_EVENTS_ARN` (in dev the runner then publishes nowhere and marks them published) |
| `/readyz` is `503` on ingest | `gateway-usage-q` is unreachable or has no DLQ (a `RedrivePolicy` is required at start) |

---

## Testing

### Canonical tests (do not break)

| Test | What it pins |
|---|---|
| `test/postgres` `TestGrants_MatchTheMatrix` | The exact grant matrix per role (a missing **or extra** privilege fails) |
| `test/postgres` RLS and invariant tests | Fail-closed RLS, pooled-backend GUC isolation, DB-enforced invariants |
| `test/helm` access matrix and pod identity | Every caller, path and egress peer; the ServiceAccount and pod label on every pod |
| `internal/adapter/outbound/metrics` `TestScrapeComplies` | A live scrape validated against the platform metric registry |
| `internal/adapter/inbound/feed` `TestForwarderMessage_IsAccepted` | The AI team's real forwarder message is accepted |
| `internal/adapter/inbound/http` `problem_test.go` | The RFC 9457 contract on 400, 401, 404, 405, 413, 500 and business codes |
| `test/integration` Entitlements contract test | ENT-I1, ENT-I3, UM-I2 and the ENT-D13 keys against a real Entitlements (opt-in) |

### Coverage

`make ci` fails below **95 %** (`.github/scripts/coverage-gate.sh`). Unit tests need no Docker; the Postgres tests use testcontainers.

---

## Environment variables

Defaults and the full list: LLD §12 and `.env-example`. The main ones:

| Variable | Default | Purpose |
|---|---|---|
| `SERVICE_NAME` / `APP_ENV` / `HTTP_PORT` / `METRICS_PORT` | `commercial-usage-metering` / `dev` / `8080` / `9090` | Service identity (metrics label, spans), environment (`dev`, `staging`, `prod`), the two listeners |
| `BUILD_VERSION` | ldflags | On `platform_build_info` and traces; Helm sets it to the image tag |
| `DOCS_ENABLED` / `DOCS_AUTH_TOKEN` | on in dev / — | Swagger UI; the token guards it elsewhere |
| `DATABASE_URL` | — | App pool (`usage_app`, RLS), through PgBouncer. Required |
| `DATABASE_SYSTEM_URL` | — | System pool (`usage_system`, BYPASSRLS). Required by every process but `migrate` |
| `MIGRATION_DATABASE_URL` | — | **Direct** DSN as `usage_migrate` (migration locks are session-scoped). The only DSN `cmd/migrate` reads; **required, never falls back to the app DSN** |
| `PG_STATEMENT_TIMEOUT` / `PG_JOB_STATEMENT_TIMEOUT` | `5s` / `30s` | Statement timeout per pool (jobs use the second); also `PG_MAX_CONNS` etc. from pgcommon |
| `AWS_REGION` / `AWS_ENDPOINT_URL` | `ap-south-1` / — | AWS clients; the endpoint override is floci locally |
| `SNS_TOPIC_USAGE_EVENTS_ARN` / `GLUE_REGISTRY` | — / `usage-events` | Produced events (required outside dev) |
| `GATEWAY_USAGE_QUEUE_URL` | — | The feed queue (ingest, and the close job's drained check) |
| `ENTITLEMENT_USAGE_QUEUE_URL` / `TENANT_USAGE_QUEUE_URL` / `MEMBERSHIP_USAGE_QUEUE_URL` | — | The api's envelope consumers (required outside dev) |
| `INGEST_WORKERS` / `MAX_FUTURE_SKEW` / `INGEST_REQUIRE_PAYER` / `TASK_CLASS_MAP` | `2` / `300s` / `false` / empty | Feed consumer concurrency, the future-time bound, payer strictness (turn on when the AI team goes live), the `model_profile → task_class` map. The past bound is `LATE_RECORD_REVISION_WINDOW` (see the close settings) |
| `SQS_MAX_RECEIVE_COUNT` / `SQS_VISIBILITY_TIMEOUT` / `SQS_QUEUE_DEPTH_INTERVAL` | `4` / `60s` (ingest) / `0` | Consumer DLQ forwarding threshold, visibility window, the queue-depth sampler |
| `QUOTA_WARNING_PCT` / `FEATURE_QUOTA_EVENTS` | `80` / `true` | Warning threshold; quota events on or off |
| `FEATURE_CONVERSION_RESET` | `true` | **Must equal Entitlements'**: reset at the `TenantConverted` moment |
| `ENTITLEMENTS_BASE_URL` / `ENTITLEMENTS_TIMEOUT` / `ENTITLEMENTS_DRAWDOWN_TIMEOUT` / `ENTITLEMENTS_SERVICE_TOKEN` | — / `2s` / `12s` / — | ENT-I1, ENT-I3, and the dev-only token (D-4) |
| `APICOUNT_VALKEY_URL` / `APICOUNT_SOURCE` / `CEILING_UNLIMITED_SENTINEL` | — / `valkey_ent_d13` / `unlimited` | The rate-limit Valkey (read-only ACL) for ceilings and API counters |
| `CEILING_CHECK_INTERVAL` / `CEILING_MISMATCH_GRACE` / `API_COUNT_SAMPLE_INTERVAL` | `60s` / `2m` / `60s` | Read-back and sampling cadence |
| `RATELIMIT_CONFIG_BASE_URL` / `GATEWAY_CONFIG_BASE_URL` / `FEATURE_LIMIT_RENDER` | — / — / `false` | Configuration APIs (§18.2); leave the Gateway one **unset** until UM-OQ-11 |
| `RENDER_DEBOUNCE` / `RENDER_BATCH_MAX` / `RENDER_ACK_TIMEOUT` / `RESYNC_INTERVAL` / `RESYNC_RPS` / `LEADER_LEASE_TTL` | `2s` / `500` / `30s` / `15m` / `20` / `15s` | Worker render and resync tuning |
| `FEATURE_ADDON_DRAWDOWN` | `false` | ENT-I3 calls and UM-I2; off: `addon_consumed` is 0 |
| `PERIOD_CLOSE_INGEST_GRACE` / `PERIOD_CLOSE_MAX_WAIT` / `PERIOD_OVERDUE_AFTER` / `CLOSE_CONCURRENCY` / `CLOSE_ENT_MAX_AGE` | `2m` / `30m` / `65m` / `8` / `5m` | Period close |
| `LATE_RECORD_REVISION_WINDOW` / `SETTLEMENT_MAX_INGEST_LAG` / `SETTLEMENT_CALLER_PRINCIPAL` | `336h` / `120s` / the Entitlements principal | Late re-close window, UM-I2 lag bound and admitted caller |
| `INTERNAL_READ_PRINCIPALS` | Entitlements, Billing | Callers admitted to UM-I1 |
| `RECON_SOURCE_BUCKET` / `RECON_CSV_COLUMNS` / `PROVIDER_MODEL_MAP` / `RECON_DELTA_PCT` / `RECON_DELTA_TOKENS` / `RECON_RUN_TIMEOUT` | — / Finance's layout / `{}` / `2` / `1000000` / `10m` | Reconciliation (unset bucket: UM-O2 refuses every source) |
| `RAW_USAGE_RETENTION_MONTHS` / `RENDER_APPLIES_RETENTION_DAYS` | `13` / `30` | `usage_events` partitions kept (minimum 4); how long finished `render_applies` rows are kept |
| `AUDIT_LOG_BASE_URL` / `AUDIT_SOURCE_SERVICE` / `AUDIT_DELIVERY_INTERVAL` | — / this service / `5s` | AL-5 delivery (unset: entries wait in `pending_audit_entries`) |
| `PUSHGATEWAY_URL` | — | CronJobs push their metrics here at the end of a run |
| `OUTBOX_POLL_INTERVAL` etc. | 500 ms | platform-events' own outbox names |

A process refuses to start without its required variables (a clear list, exit 1); secrets are read per process (`secretKeys.*` in Helm).

---

## Security

- **Identity:** mesh mTLS (STRICT) for every in-cluster call; tenant and operator routes trust the gateway-injected `x-user-id`, `x-tenant-id`, `x-tenant-roles`; UM-I2 and UM-I1 check the caller's principal. The operator role is **re-checked in the handler** before any database access.
- **Tenant isolation:** Postgres RLS with a transaction-local GUC, fail-closed; `x-tenant-id == :id` on tenant routes. The BYPASSRLS role is opened in one package.
- **Never a writer of limits:** read-only Valkey ACL user, `MGET` only; the token ceiling and counters have one author each, neither is this service (USG-INV-12).
- **No content, no user:** prompts, answers, user ids and emails are rejected, never stored or logged; `capability` is truncated and never a metric label (USG-INV-10).
- **Audit:** operator mutations and cross-tenant jobs write AL-5 entries through platform-audit (`commercial.usage.corrected`, `commercial.cross_tenant_job.ran`).
- **Errors:** RFC 9457 with no internals on a 5xx; readiness names a check, never an error.
- Threat model and mitigations: [ARCHITECTURE.md](ARCHITECTURE.md#threat-model); LLD §10.

---

## Observability

All logs, metrics and traces go through platform-gincommon. The full description is in [ARCHITECTURE.md](ARCHITECTURE.md#observability-stack).

### Metrics

- **Tier 1** `platform_*` come from the libraries (HTTP, `platform_db_*`, messages / outbox / queue depth, audit).
- **Tier 3** `commercial_usage_metering_*` (27): ingest (`ingest_records_total`, `ingest_lag_seconds`, `late_records_total`, `tokens_ingested_total`), quota events, the limit path (`limit_render_latency_seconds`, `limit_version_drift`, `render_applies_total{target,result}`), the ceiling read-back (`ceiling_mismatch{kind}`, `ceiling_reads_total{result}`), Entitlements calls (`entitlements_requests_total{contract,result}`), close and settlements, reconciliation and partitions, and `worker_leader` (1 on the active worker). Labels are bounded: never `tenant_id` or `call_id`; `outcome` and `route` are reserved, so the service uses `result` and `contract`.
- Inventory: [`docs/observability/metric-registry.md`](docs/observability/metric-registry.md) (generated by `make metrics-registry`; CI fails when stale).

### Alerts and runbooks

A PrometheusRule (`deploy/helm/templates/prometheusrule.yaml`) renders every LLD §11.3 alert plus the operational ones added by the production-readiness review (`UsageMeteringCronJobFailed`, `…CronJobStale`, `…ReplicasUnavailable`, `…WorkerNoLeader`; runbook `docs/runbooks/jobs-and-workers.md`), scoped to the service; **each names a runbook** under [`docs/runbooks/`](docs/runbooks/README.md) and a test checks the file exists. `UsageMeteringFeedSilent` renders only with `prometheusRule.gatewayTrafficExpr` set (the Gateway traffic metric, once Prometheus scrapes it).

### Tracing and logs

OpenTelemetry through gincommon in every process, including each CronJob (flushed at exit); pgcommon's query spans share the provider; the Entitlements client starts a span per call. Logs are structured; one `problem response` line per HTTP error (type, status, `errorCode`, `traceId`), never the detail. SLOs: LLD §11.1.

---

## Deployment

### Container image — one image, five commands

`api`, `ingest`, `worker`, `jobs`, `migrate`, told apart by command and `app.kubernetes.io/component`. **Every pod** runs as ServiceAccount `commercial-usage-metering` with `app.kubernetes.io/name: commercial-usage-metering` (other services' policies match it exactly; `test/helm` enforces it).

### Helm chart (`deploy/helm`, LLD §13)

| Resource | Notes |
|---|---|
| Deployments `api`, `ingest`, `worker` | api HPA on CPU; ingest HPA on queue depth or ingest lag; worker 2 replicas, one active; PDBs |
| 7 CronJobs, `Job` `migrate` | `backoffLimit: 0`, per-job deadlines; migrate is a `post-install,pre-upgrade` hook with its own Secret |
| ExternalSecrets (OpenBao) | One key set per process; the migrate DSN is its own Secret |
| NetworkPolicy, Istio `AuthorizationPolicy`, `PeerAuthentication` | The §10.2 access matrix, pinned by `test/helm/access_matrix_test.go` |
| `HTTPRoute`, `SecurityPolicy` | UM-T1 and the operator routes on the gateway |
| `ServiceMonitor`, `PrometheusRule` | Scrape and alerts |

Staging and prod renders refuse to render without the release pipeline's IRSA role and Postgres CIDRs (`test/helm/testdata/values-pipeline.yaml`). `make helm-check` and `make test-helm` run in CI.

### Migration safety

Backward-compatible two-release changes only. `cmd/migrate` runs once per release as `usage_migrate` over `MIGRATION_DATABASE_URL`. A migration already on `main` is never edited (the guard hook blocks it); add `NNNNNN_<name>.{up,down}.sql`.

### Before the first deployment to an environment

1. Entitlements confirms `FEATURE_CONVERSION_RESET=true` is deployed there (both sides must match; `false` is only ever set jointly, as a rollback).
2. Audit Log confirms the `usage-audit-q` filter is set before period closes are enabled: staging and prod render with `cronjobs.holdPeriodClose: true` (the three jobs that publish `UsagePeriodClosed` are suspended); set it `false` once confirmed. `UsageMeteringPeriodOverdue` fires while a month stays unclosed.
3. Re-run the Entitlements contract test against that environment's Entitlements.
4. The AWS topology exists: the topic, the four queues with DLQs, subscriptions with raw delivery and the `EventType` filters, and the Glue registry (LLD rev 0.6 B-70).
5. The AI team confirms the feed is live (then `INGEST_REQUIRE_PAYER=true`); `GATEWAY_CONFIG_BASE_URL` stays unset until UM-OQ-11 is agreed.

Go-live gates: LLD §13.4.

---

## CI

| Workflow | Runs |
|---|---|
| `ci.yml` | `Validate / Test`, `Validate / Quality`, image build (cache), Trivy CVE scan and SBOM, smoke tests, PR summary, image push to GHCR |
| `validate-quality.yml` | tidy, fmt, vet, `golangci-lint` (with the platform-library `forbidigo` rules), `go-arch-lint`, `check-metrics`, `metrics-lint`, the invariant scripts, Swagger drift, Helm checks |
| `validate-test.yml` | unit, Postgres (testcontainers) and e2e tests, the coverage gate |
| `changelog-check.yml` | A `CHANGELOG.md` entry per PR |
| `release.yml` | Tagged releases |

Invariant scripts (`make invariant-checks`): RLS GUC binding, Valkey read-only, database access, outbox access, the events platform isolation, and the events bypass check.

---

## Docker

### What the bundled `docker-compose.yml` starts

| Service | Host port | Purpose |
|---|---|---|
| `postgres` (19) | 5437 | The `usage` database; `scripts/init-db.sql` creates the roles |
| `pgbouncer` (1.26) | 5436 | Transaction pooling in front of Postgres (the app pool) |
| `valkey` (9.2) | 6385 | Not used by any process (the UM-T1 cache is not built); kept for parity |
| `floci` (2.6) | 4571 | SNS, SQS and Glue; `scripts/init-floci.sh` creates the topology |
| `floci-ui` (0.9) | 4506 | Web console for floci: queues, topics and message counts |
| `app` | 8083 / 9093 | The image itself; `docker compose up app` builds it (needs `GO_PRIVATE_TOKEN`) |

### Building the service image

```bash
DOCKER_BUILDKIT=1 docker build --secret id=go_private_token,env=GO_PRIVATE_TOKEN -t commercial-usage-metering .
```

### Health and readiness

`/livez` and `/readyz` on `HTTP_PORT`; Kubernetes probes use them (the chart's probes and the Istio `AuthorizationPolicy` allow them).

### Minimum required environment variables

```
DATABASE_URL, DATABASE_SYSTEM_URL            (api, ingest, worker, jobs)
MIGRATION_DATABASE_URL                       (migrate)
GATEWAY_USAGE_QUEUE_URL                      (ingest)
ENTITLEMENT_USAGE_QUEUE_URL, TENANT_USAGE_QUEUE_URL, MEMBERSHIP_USAGE_QUEUE_URL, SNS_TOPIC_USAGE_EVENTS_ARN   (api, outside dev)
ENTITLEMENTS_BASE_URL                        (worker, jobs, api for UM-I2 and UM-O4)
```

---

## Cross-service dependencies

### 1. Synchronous outbound calls (this service → other services)

| Target | Call | Failure behaviour |
|---|---|---|
| Entitlements | ENT-I1 read (2 s), ENT-I3 drawdown (12 s) | ENT-I1: keep the last acknowledged render (USG-INV-6); `404 NOT_FOUND` only is an unknown tenant. ENT-I3: retry `409`, `5xx`, timeouts with the **same** `request_id`; `400/401/403/404/405` set `failed`; any other `4xx` alerts but retries |
| Ingress rate-limit configuration API | Apply, Status | Backoff, drift alert; restores held |
| Gateway allow-list configuration API | Apply, Status | Off while `GATEWAY_CONFIG_BASE_URL` is unset (UM-OQ-11) |
| Audit Log | AL-5 delivery (api drainer) | Entries wait in `pending_audit_entries` |
| S3 | Read the reconciliation CSV | The run fails with `last_error`; restartable |

### 2. Inbound callers (other services → this service)

| Caller | Route | Notes |
|---|---|---|
| API gateway (Envoy) | UM-T1, UM-O1 to UM-O7 | Injects the identity headers; operator routes on the `platform` JWT provider |
| Entitlements (API and reconciler pods) | UM-I1, UM-I2 | mTLS principal; the reconciler pod needs a native sidecar under STRICT mTLS |
| Billing | UM-I1 | `GET` only; no caller yet |
| Observability | `/metrics` | Port 9090 |

### 3. Async event dependencies

| Direction | Topic → queue | Events |
|---|---|---|
| Consume | AI team `gateway-events` → `gateway-usage-q` | `ModelCallCompleted` |
| Consume | Entitlements → `entitlement-usage-q` | `TenantEntitlementsChanged` |
| Consume | `iam-tenant-events` → `tenant-usage-q` | `TenantConverted`, `TenantSuspended`, `TenantReactivated`, `TenantOffboarded` |
| Consume | `iam-membership-events` → `membership-usage-q` | `TenantMembershipsPurged` |
| Produce | `usage-events` | `TenantQuotaWarning`, `TenantQuotaExceeded`, `TenantQuotaRestored`, `UsagePeriodClosed` |

### 4. Infrastructure dependencies

PostgreSQL (RDS) behind PgBouncer; the rate-limit Valkey (read-only); SNS, SQS and Glue (VPC endpoints); S3 (the reconciliation bucket); OpenBao + External Secrets; Istio and Envoy Gateway; Prometheus (ServiceMonitor, Pushgateway for CronJobs).

---

## Out of scope

- **Enforcing limits** (Gateway, ingress); **computing or authoring limits and the token ceiling** (Entitlements); **the enforcement counters** (Rate Limit Service).
- **Prices, invoices, payments** (Billing); **the add-on balance and drawdown logic** (Entitlements).
- **Identity, roles, sessions, audit storage** (IAM, Audit Log): this service never calls IAM.
- **Per-call content, user-level usage** (never stored); **per-user or per-request billing detail**.
- **The usage feed producer** (AI team's collector and forwarder) and the **Gateway allow-list's own API** (AI team, UM-OQ-11).
- **A UM-T1 cache** (not built, B-50): UM-T1 and UM-I1 read Postgres.

---

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md): how to add a domain type, a use case, a route, a metric, an error response, a migration or an event, and the PR checklist. Every change traces to an LLD section; if the code must differ from the LLD, add the change to `docs/lld/rev-0.6-pending.md` (the approved LLD is not edited during the build). Run `make ci` and the read-only review agents on the diff before opening a PR.

## License / ownership

Internal to BCBP Solutions FZC LLC; owned by the Commercial team (Usage & Metering). Not for external distribution.
