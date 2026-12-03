# Architecture

The code map for agents and contributors. Prose, diagrams and the failure and threat model are in [`../ARCHITECTURE.md`](../ARCHITECTURE.md); the design is LLD §3 (`docs/lld/commercial-lld-usage-metering-service.md`) plus `docs/lld/rev-0.6-pending.md`. Clean Architecture / ports and adapters: dependencies point inward; `core/domain` imports only the standard library; `cmd/*/main.go` are the composition roots.

## Package layout

```
commercial-usage-metering-service/
├── cmd/
│   ├── server/                       # the api process
│   │   ├── main.go                   # wiring: app pool (usage_app, RLS) + sysPool (usage_system), router, consumers, outbox runner, audit drainer, graceful shutdown; the only file that imports the SQS/Glue SDK clients
│   │   ├── env.go                    # required-env check (DATABASE_URL, DATABASE_SYSTEM_URL) and resolveAppEnv
│   │   ├── usage.go                  # wires UM-T1/I1 (app pool) and UM-O1/O4/O5/O7; INTERNAL_READ_PRINCIPALS
│   │   ├── reports.go                # UM-O2/O3 reconciliation, UM-O6 trial report (sysPool); RECON_* config; stale-run sweep at start
│   │   ├── settlement.go             # UM-I2 wiring; SETTLEMENT_CALLER_PRINCIPAL; FEATURE_ADDON_DRAWDOWN
│   │   ├── consumers.go              # the three platform-events consumers (entitlement-, tenant-, membership-usage-q) with Glue decode, DLQ forwarding and an inbox each
│   │   ├── outbox.go                 # outbox runner (sysPool), SNS publisher, GlueCodec
│   │   └── swagger_info.go           # global swag annotations
│   ├── ingest/                       # the usage-feed consumer
│   │   ├── main.go                   # platform-events NewSQSBatchConsumer + feed.Handler + inbox + QueueInspector; no SQS SDK import
│   │   └── progress.go               # progressObserver: feed lag → ingest_progress (UM-I2 INGEST_BEHIND reads it)
│   ├── worker/main.go                # leader-elected loops: sync/render, ceiling read-back, API sampling, resync
│   ├── jobs/
│   │   ├── main.go                   # --job=<name> dispatch; deps; Pushgateway push; the AL-5 entry per close run; queue watermark (QueueInspector)
│   │   └── maintenance.go            # partition-maintenance, outbox-prune, processed-events-prune
│   └── migrate/main.go               # postgres.MigrateSchema over MIGRATION_DATABASE_URL (pgcommon strict)
├── internal/
│   ├── core/
│   │   ├── domain/                   # standard library only
│   │   │   ├── usage.go, usage_record.go   # Resource, Payer; RawUsageRecord, IngestPolicy.Validate, RejectReason, ContentFields
│   │   │   ├── period.go, period_close.go  # period math and PeriodFor; CloseInputs and the close arithmetic
│   │   │   ├── quota.go                    # QuotaState and the §8.3 evaluation
│   │   │   ├── addon.go                    # §8.5: A, N, addon_consumed, Sc
│   │   │   ├── limits.go, render.go        # ENT-I1 state and limits; RenderTarget, desired state and hashes
│   │   │   ├── settlement.go               # SettlementKind and the deterministic request_id (UUIDv5)
│   │   │   ├── lifecycle.go, events.go     # consumed lifecycle event types; produced event types and payloads
│   │   │   ├── reconciliation.go, trial_report.go  # reconciliation and trial-report types and errors
│   │   │   ├── usage_view.go               # UM-T1 / UM-I1 body
│   │   │   ├── audit.go                    # AL-5 entry types and actors
│   │   │   └── errors.go                   # sentinel errors, Entitlements call outcomes
│   │   ├── port/                     # interfaces the core needs
│   │   │   ├── ingest.go             # TxRunner, IngestStore, observers
│   │   │   ├── inbox.go              # Inbox (ProcessOnce) and BatchInbox (ProcessBatchOnce, InvalidEventIDsError)
│   │   │   ├── sync.go               # SyncStore, LifecycleStore, renderer, ceiling and API-counter readers, gauges
│   │   │   ├── close.go              # CloseStore, SettlementStore, QueueWatermark
│   │   │   ├── entitlements.go       # EntitlementsClient (ENT-I1, ENT-I3)
│   │   │   ├── reconciliation.go     # ReconStore, ReconSource
│   │   │   └── operator.go           # QueryStore, AuditEnqueuer
│   │   └── service/                  # use cases
│   │       ├── ingest_service.go     # IngestBatch: periods, counters, late records, quota evaluation, outbox, in one transaction
│   │       ├── quota.go              # quotaEvaluator: §8.3, enqueues events in the caller's transaction
│   │       ├── sync_service.go       # ENT-I1 read, desired state, render, ack, ceiling read-back, API sampling, restores, resync
│   │       ├── close_service.go      # period close, re-close, ENT-I3 drawdown, late-usage re-close
│   │       ├── settlement_service.go # UM-I2 and ENT-I3 retry rules
│   │       ├── lifecycle_service.go  # entitlement/tenant/membership event effects (dirty marks, converted_at, freeze, purge)
│   │       ├── operator_service.go   # UM-T1/I1/O1/O7 queries, UM-O4 corrections, UM-O5 limit-sync
│   │       ├── recon_service.go      # reconciliation runs (UM-O2/O3)
│   │       ├── report_service.go     # trial-usage report (UM-O6)
│   │       └── idempotency.go        # Idempotency-Key replay (24 h)
│   ├── adapter/
│   │   ├── inbound/
│   │   │   ├── http/                 # router.go (NewRouter), usage_handler.go (UM-T1/I1/O1/O4/O5/O7 + guards), settlement_handler.go (UM-I2), report_handler.go (UM-O2/O3/O6), problems.go (RFC 9457 types)
│   │   │   ├── feed/                 # consumer.go (feed.Handler: HandleBatch, PollObserver), decode.go (DecodeEnvelope), testdata/forwarder_message.json (the AI team's real message)
│   │   │   └── consumer/consumer.go  # per-queue handlers for the three envelope queues, applied once through port.Inbox
│   │   └── outbound/
│   │       ├── postgres/             # ingest_store, close_store, sync_store, query_store, recon_store, lifecycle_store, audit.go (AuditEnqueuer), idempotency_repository.go (Inbox + BatchInbox), leader.go (advisory-lock election), tx.go (TxRunner), db.go (pools, ConfigFromEnv), migrate.go, migrations/, syspool/
│   │       ├── entitlementsclient/client.go   # ENT-I1 / ENT-I3; the retry and error classification rules
│   │       ├── ratelimitconfig/client.go      # ingress and Gateway configuration APIs (ErrNotConfigured while the Gateway URL is unset)
│   │       ├── valkey/               # ceiling_reader.go, apicount_reader.go, mget.go: read-only, MGET only (USG-INV-12)
│   │       ├── s3source/source.go    # the reconciliation CSV, read-only
│   │       ├── eventbus/             # publisher.go (outbox enqueue), codec.go (ValidatingCodec + embedded schemas/), glue_codec.go (events.GlueCodec adapter), testdata/tenant_quota_restored_glue_envelope.json (the Glue-framed sample pinned for R&G; `TestQuotaRestoredGlueEnvelope_Sample`)
│   │       └── metrics/              # registry.go (26 commercial_usage_metering_* metrics via gincommon), push.go (Pushgateway)
│   └── envx/envx.go                  # environment readers for the composition roots (standard library only)
├── api/                              # asyncapi.yaml (events; pinned copy of the feed record), embed.go
├── docs/                             # lld/ (approved LLD, rev-0.6-pending.md), swagger/, errors.md, observability/, runbooks/, contract-findings/
├── deploy/helm/                      # api, ingest, worker, 7 CronJobs (`cronjobs.holdPeriodClose` suspends the three that publish UsagePeriodClosed), migrate hook, policies, alerts; values-{dev,staging,prod}.yaml
├── deploy/observability/             # prometheus-adapter rule for the ingest-lag external metric (namespace observability)
├── test/                             # unit, postgres (testcontainers), integration, e2e, helm
├── scripts/                          # init-db.sql, init-floci.sh, glue-schemas.sh, check-metrics.sh, merge_coverage.py, patch-swagger-extensions.py
└── .claude/ .github/ .githooks/      # agent rules and hooks; CI and templates; local git hooks
```

## Layer rules (enforced by `make arch-lint`, `make invariant-checks`, `forbidigo`)

| Layer | May import | Must not |
|---|---|---|
| `core/domain` | standard library | anything else |
| `core/port` | `domain` | an adapter, a vendor |
| `core/service` | `domain`, `port` | `net/http`, gin, pgx, go-redis, an adapter |
| `adapter/inbound/*` | `service`, `port`, `domain`, `api` (+ gin, gincommon, platform-events for `feed` and `consumer`) | a database package |
| `adapter/outbound/*` | `port`, `domain` (+ pgcommon, platform-events, platform-audit, aws, uuid, jsonschema, go-redis for `valkey`) | each other, except `syspool` and `eventbus` on the postgres adapter |
| `cmd/*` | everything | business logic |

Vendors by component are allow-listed in `.go-arch-lint.yml`. **Platform libraries are the only route** (LLD rev 0.6 B-76): gincommon for logs, metrics, traces and RFC 9457 errors; pgcommon for the database (no pgx or pgconn import in production code); platform-events for events, outbox, inbox, queues and Glue; platform-audit for AL-5. Only `cmd/server/main.go` imports the SQS and Glue SDK clients; `syspool` is the only package that opens the `usage_system` pool.

## Pools

| Pool | Role | Used by |
|---|---|---|
| app (`DATABASE_URL`, PgBouncer) | `usage_app`, RLS enforced, tenant GUC bound per transaction | UM-T1, UM-I1, UM-I2, UM-O1, UM-O4, UM-O5 |
| system (`DATABASE_SYSTEM_URL`) | `usage_system`, BYPASSRLS | ingest, worker, jobs, the api's outbox runner, consumers and audit drainer, UM-O2, UM-O3, UM-O6, UM-O7 |
| migrate (`MIGRATION_DATABASE_URL`, direct) | `usage_migrate`, DDL owner | `cmd/migrate` only |
