# Architecture

`commercial-usage-metering` counts metered usage, raises quota events, propagates Entitlements' limits, closes periods and settles add-on consumption. It never enforces. The design is the LLD (`docs/lld/commercial-lld-usage-metering-service.md`, rev 0.5, approved) plus the changes in [`docs/lld/rev-0.6-pending.md`](docs/lld/rev-0.6-pending.md). This page is the map.

## Processes (one image)

| Process | Command | Role |
|---|---|---|
| `api` | `cmd/server` | HTTP (tenant, internal and operator routes), the outbox runner, the envelope consumers (`entitlement-usage-q`, `tenant-usage-q`, `membership-usage-q`), the audit drainer |
| `ingest` | `cmd/ingest` | The usage-feed batch consumer on `gateway-usage-q` |
| `worker` | `cmd/worker` | One active replica (a Postgres advisory lock): limit rendering, ceiling read-back, API sampling, resync |
| `jobs` | `cmd/jobs --job=<name>` | CronJobs: period close, re-close, trial report, partitions, pruning |
| `migrate` | `cmd/migrate` | Schema migrations, a Helm hook |

## Layers

`internal/core/domain` (standard library only) → `core/port` (domain only) → `core/service` (domain and port only). Adapters implement ports; `cmd/*/main.go` are the composition roots. `.go-arch-lint.yml` allow-lists the vendors of every component.

## Which library owns what

| Concern | Owner | Where it shows |
|---|---|---|
| Logs, metrics, traces | platform-gincommon | `logger.NewLogger`; `gincommon.New*Vec` in `adapter/outbound/metrics`; `InitTracingWithConfig` in every `cmd`; `NewSpanTracer` for query spans |
| Error bodies | platform-gincommon (RFC 9457) | `AbortWithProblem`; types in `adapter/inbound/http/problems.go`; catalog `docs/errors.md` |
| Database | platform-pgcommon | `postgres.NewAppPool`, `syspool.New`; `pgcommon.Tx`; `IsUnavailable`; `MigrationDSNFromEnvStrict` |
| Events, outbox, inbox | platform-events | `eventbus.Publisher` (outbox, Glue via `GlueCodec`); `port.Inbox` and `port.BatchInbox` over `inbox.Store`; the consumers; `QueueInspector` |
| Audit entries (AL-5) | platform-audit | `postgres.AuditEnqueuer`, drained by the api |

Exceptions, deliberate and short: the Pushgateway client (`metrics/push.go`) and the Glue/SQS clients that `cmd/server/main.go` hands to platform-events.

## Pools

Tenant work runs on the app pool (`usage_app`, RLS, the tenant GUC bound per transaction). Ingest, the worker, jobs, the api's outbox, consumers and audit drainer, and the non-tenant operator routes run on the system pool (`usage_system`, BYPASSRLS), whose DSN and statement timeout pgcommon reads through `ConfigFromEnvWith`.

## The usage feed (the hot path)

```
Gateway span → collector → AI forwarder → SNS gateway-events → SQS gateway-usage-q
  → events.NewSQSBatchConsumer (Glue decode, envelope parse, DLQ at receive 4)
  → feed.Handler.HandleBatch: validate each envelope's records
      rejected → BatchDeadLetter(reason)         (never holds back its neighbours)
  → port.BatchInbox: claim the envelope ids (one statement) and, in that transaction,
    IngestBatch counts the unseen records (period, counters, quota evaluation, outbox)
  → ack all; on failure retry the accepted ones
  poll observer: an empty receive records lag 0 (UM-I2 INGEST_BEHIND reads it)
```

The inbox dedupes by envelope id; `(month, call_id)` (UE-1) dedupes a record republished under a new id.

## Errors and metrics, in one line each

- Every HTTP error is an `application/problem+json` problem written by gincommon's global handler; handlers only call `AbortWithProblem`.
- Every metric is created through gincommon and checked three ways: source (`check-metric-naming.sh`, `check-metrics.sh`), live scrape (`TestScrapeComplies`, `obsregistry.Validate`) and references (`metricslint refs` over `deploy/` and the runbooks).

## Invariants and where they are enforced

The USG-INV-* list is LLD §3.4. Enforcement: arch-lint (layers, vendors), `forbidigo` (platform libraries only, no pgx or pgconn), the `check-*.sh` guard scripts (RLS GUC binding, Valkey read-only, database, outbox, events bypass), the Postgres tests (RLS, grants, DB-enforced invariants) and the read-only review agents in `.claude/agents/`.
