# Contributing

This is an internal Commercial microservice for the XpertPMS platform. This guide covers development setup, how to extend the service, test requirements, the guardrails CI enforces and the PR process for `commercial-usage-metering`. Read [ARCHITECTURE.md](ARCHITECTURE.md) first for the layers, flows and invariants, and [README.md](README.md) for the API, configuration and local event testing.

## Prerequisites

- Go 1.26.11+ (matches `go.mod`)
- Docker (PostgreSQL 19 + PgBouncer + Valkey + floci + floci-ui for local runs; testcontainers for the Postgres and integration suites)
- `golangci-lint` and `go-arch-lint` are managed as Go tools (`go tool golangci-lint`, `make arch-lint`): no separate install
- `jq` (the Claude Code guard hook needs it), `helm` and `promtool` for `make helm-check`, `trivy` for the pre-push scan
- `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` (private module access; also `GONOSUMDB` for the same prefix)
- An SSH key registered with the BCBP org so `go mod download` can fetch `platform-gincommon`, `platform-pgcommon`, `platform-events` and `platform-audit`; `GO_PRIVATE_TOKEN` for Docker builds (`gh auth login` provides one)

## Development setup

```bash
git clone git@github.com:BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service.git
cd commercial-usage-metering-service
make setup        # copies .env-example → .env and installs .githooks (pre-commit, pre-push)
make tidy         # go mod tidy
make docker-up    # PostgreSQL 19 + PgBouncer + Valkey + floci (SNS/SQS/Glue, free) + floci-ui (console)
make migrate      # apply the schema as usage_migrate (MIGRATION_DATABASE_URL)
make lint         # verify the linter passes
make test         # unit + postgres + integration (requires Docker)
make run          # the api on :8080 (needs docker-up: the consumer queues)
```

Unit tests only (no Docker): `make test-unit`. The other processes: `make run-ingest`, `make run-worker`, `make run-job JOB=<name>`.

`make setup` (or `make install-hooks`) installs three hooks from `.githooks/` (copies; re-run it after a hook changes). **`pre-commit`** refuses a commit on `main`, a staged `.env` or `.go_private_token`, and a change to a migration already on `origin/main`; for Go, module, lint, architecture or API changes it then runs `tidy`, `fmt-check`, `lint`, `arch-lint`, `invariant-checks`, `check-metrics` and the Swagger drift check (about 15 seconds; a docs-only commit skips them), and reminds you about the CHANGELOG. **`commit-msg`** blocks an empty subject and warns past 72 characters. **`pre-push`** refuses a direct push to `main`, then builds the image and runs the Trivy CVE scan as CI's "Trivy CVE scan" job does (a few minutes on a cold cache; `PREPUSH_FULL=1` also runs `make ci`). Switches: `git commit --no-verify` / `git push --no-verify`, `ALLOW_COMMIT_ON_MAIN=1`, `ALLOW_PUSH_MAIN=1`, `SKIP_TRIVY=1`; a push that only deletes remote branches is skipped. Details: [`.githooks/README.md`](.githooks/README.md).

Host ports are deliberately offset so this runs next to the IAM and Entitlements stacks: PgBouncer `5436`, direct Postgres `5437`, Valkey `6385`, floci `4571`, floci-ui `4506` (the console), the containerised app `8083`/`9093`. If `make docker-up` fails with "port is already allocated", another stack holds one of them.

## Project layout

```
cmd/
  server/            ← api: HTTP, outbox runner, envelope consumers, audit drainer, swagger info
  ingest/            ← usage-feed batch consumer (gateway-usage-q) + ingest_progress writer
  worker/            ← leader-elected: limit render, ceiling read-back, API sampling, resync
  jobs/              ← --job=<name> CronJobs (7) + maintenance jobs
  migrate/           ← schema migrations (Helm hook), MIGRATION_DATABASE_URL
internal/
  core/domain/       ← periods, usage records, quota, add-on accounting, limits, render, settlement,
                       lifecycle, reconciliation, trial report, errors — standard library only
  core/port/         ← interfaces the core needs: repositories, clients, observers, Inbox, BatchInbox,
                       QueueWatermark, TxRunner, AuditEnqueuer
  core/service/      ← IngestService, SyncService, CloseService, SettlementService, LifecycleService,
                       OperatorService, ReconService, ReportService, quota and add-on logic
  adapter/inbound/
    http/            ← Gin handlers, router, problems.go (RFC 9457 types), health, docs
    feed/            ← platform-events batch handler for gateway-usage-q
    consumer/        ← platform-events handlers for the three envelope queues
  adapter/outbound/
    postgres/        ← stores, TxRunner, Leader, IdempotencyRepository (Inbox + BatchInbox), AuditEnqueuer,
                       migrations/, syspool/ (the only package that opens usage_system)
    entitlementsclient/ ← ENT-I1 and ENT-I3
    ratelimitconfig/ ← ingress and Gateway configuration APIs
    valkey/          ← read-only ceiling and API-counter readers (MGET only)
    s3source/        ← reconciliation CSV (read-only)
    eventbus/        ← Publisher (outbox), ValidatingCodec, GlueCodec adapter, schemas/ (embedded JSON Schema)
    metrics/         ← the 26 commercial_usage_metering_* metrics, Pushgateway push
  envx/              ← environment readers for the composition roots (standard library only)
api/asyncapi.yaml    ← AsyncAPI: produced and consumed events (the pinned copy of the feed record)
docs/swagger/        ← OpenAPI (Swagger 2.0), generated by `make swag`
docs/lld/            ← the approved LLD and rev-0.6-pending.md (every change found while building)
docs/errors.md       ← RFC 9457 error catalog
docs/runbooks/       ← one per alert
deploy/helm/         ← the chart (api, ingest, worker, 7 CronJobs, migrate hook, policies, alerts)
test/                ← unit, postgres, integration, e2e, helm (in-package _test.go files sit beside the code)
```

**Dependency rule:** `domain` ← `port` ← `service` ← `adapter` ← `cmd`. Nothing in `internal/core` may import an adapter; `service` imports `domain` and `port` only. Vendors are allow-listed per component in `.go-arch-lint.yml` (`make arch-lint`): `net/http` and gin stay in the HTTP adapter and `cmd`; only `cmd/server/main.go` imports the SQS and Glue SDK clients; `syspool` is the only importer of the system-pool constructor.

## Platform libraries are the only route

Logs, metrics, traces, the database, events and HTTP error bodies go through the platform libraries (LLD rev 0.6 B-76). Do not add a second way:

| Concern | Use | Not |
|---|---|---|
| Logging | `logger.NewLogger` (gincommon) and the logger passed in | `log`, `log/slog`, `fmt.Print*` for diagnostics |
| Metrics | `gincommon.NewCounterVec` / `NewGaugeVec` / `NewHistogramVec` | `prometheus.New*`, `MustRegister`, `DefaultRegisterer` |
| Traces | `gincommon.NewTracer` / `NewSpanTracer`, `InitTracingWithConfig` | the OpenTelemetry tracer API directly |
| Database | `pgcommon.NewPool` (via `postgres.NewAppPool` / `syspool.New`), `WithTx`, `RunInTx*`, `pgcommon.Tx` / `Rows` / `ErrNoRows`, `pgcommon.IsUnavailable`, `ConfigFromEnv[With]` | `pgx` / `pgxpool` / `pgconn` imports, `database/sql`, `*pgconn.PgError`, raw `Acquire` |
| Events, outbox, inbox, queues | platform-events: `outbox`, `inbox.Store`, `NewSQSConsumer`, `NewSQSBatchConsumer`, `QueueInspector`, `GlueCodec` | the AWS SDK for SQS or SNS, a hand-written receive loop, raw `outbox_events` SQL |
| Error responses | `gincommon.AbortWithProblem` with a type from `problems.go` | `c.JSON` with a 4xx/5xx status, `gin.H{"error": …}`, `AbortWithStatusJSON` |
| Audit | `port.AuditEnqueuer` (platform-audit outbox) | calling Audit Log directly |

`forbidigo` (in `.golangci.yml`), `go-arch-lint` and the `check-*.sh` guard scripts reject these. The one direct `client_golang` use is the Pushgateway client in `metrics/push.go` (gincommon has no push helper).

## Extending the service

Every change traces to an LLD section; cite it in the PR. If the code must differ from the LLD, stop and raise it: the approved LLD is **not edited during the build**, so add the change to `docs/lld/rev-0.6-pending.md` (next free `B-n`). Where the LLD and the Commercial HLD disagree, the HLD wins. A contract owned elsewhere (Entitlements, the AI team, Platform edge, IAM, Billing, Audit Log) is **not changed here**: report the disagreement (the `contract-checker` agent helps) and record it in `docs/contract-findings/`.

### Adding a domain type or rule

1. Add it to `internal/core/domain/`: standard library only (`make arch-lint` and `make invariant-checks` enforce it).
2. Keep a pure function pure: periods, quota evaluation (§8.3) and add-on accounting (§8.5) take values and return values, so they are table-testable.
3. Unit-test it next to the code or in `test/unit/` (for example `test/unit/quota_test.go`, `addon_test.go`).

### Adding a use case (service method)

1. Declare what it needs as interfaces in `internal/core/port/` (a repository, a client, an observer).
2. Implement it in `internal/core/service/`. A business write and its outbox row (and its AL-5 audit entry where it is audited) share **one transaction** (LLD §7.4): use `port.TxRunner.RunInTx`.
3. Implement the port in an outbound adapter; wire everything in the `cmd/*/main.go` that runs it (composition roots only).
4. Add unit tests with fakes for the ports; add `test/postgres/` coverage for the store; add `test/integration/` only for cross-service behaviour.

### Adding an HTTP route

1. Pick the group (LLD §5.2): `/api/v1/tenants/*` (gateway identity, tenant roles), `/api/v1/internal/*` (a caller principal, mTLS), `/api/v1/operator/*` (`platform_operator`, `reason` on mutations, `Idempotency-Key` where it is not naturally idempotent).
2. Add the handler under `internal/adapter/inbound/http/` with swag `@Summary` / `@Tags` / `@Router` annotations, and register it in `router.go` or `registerUsageRoutes`. Operator routes use `operatorTenant` (`x-tenant-id == :id`) or `operatorPlatform` (the nil UUID) so the role and tenant checks run **before any database access**.
3. Report errors with `abort(c, probX, detail)`, `invalid(c, field(name, message))` or `bindBody`: never write an error body (see "Adding an error response").
4. Tenant routes run on the app pool with `port.WithTenant(:id)`; a non-tenant route runs on the system pool and is wired in `cmd/server/usage.go` or `reports.go`.
5. Run `make swag` and commit `docs/swagger/` (CI and the pre-commit hook fail on a stale spec). Add the route to the README table. A **new caller, path or egress peer** also needs the LLD §10.2 table, the NetworkPolicy and `test/helm/access_matrix_test.go` changed together.

### Adding an error response

1. Add the type to `internal/adapter/inbound/http/problems.go` with `problem.MustType("usage", "<kebab-name>", "<Title>", <status>, "<UPPER_SNAKE_CODE>")`: one file, one place. Reuse a platform type (`platform/validation-failed`, `not-found`, …) where one fits, and **keep an existing client-facing code unchanged**.
2. Add a row to `docs/errors.md` (code, status, type, meaning) and, if it is new in a status class, LLD §5.5 via `rev-0.6-pending.md`.
3. Test it with `decodeProblem` (in `problem_test.go`): content type, status in the body, type, title, `errorCode`, `traceId`. A 5xx body must contain no internal text.
4. A `detail` is written for the caller: never put `err.Error()`, SQL, tokens or tenant data in it.

### Adding a metric

1. Create it in `internal/adapter/outbound/metrics/registry.go` with the gincommon constructors: name `commercial_usage_metering_*`, counters `_total`, histograms `_seconds`, a help string, bounded labels. **Never** `tenant_id`, `call_id`, `request_id` or another unbounded label. `outcome` and `route` are reserved by the central vocabulary: use `result` and `contract`.
2. Add the label to `scripts/check-metrics.sh`'s allow-list only with an LLD change.
3. Exercise it in `TestScrapeComplies` (a live scrape validated with `obsregistry.Validate`), then run `make metrics-registry` (regenerates `docs/observability/metric-registry.md`; CI fails when stale) and `make metrics-lint`.
4. An alert on it goes in `deploy/helm/templates/prometheusrule.yaml` and **names a runbook** under `docs/runbooks/` (a Helm test checks the file exists). A new `platform_*` or domain-shared metric is not ours to invent: it needs observability governance approval.

### Adding a migration

1. Add `NNNNNN_<name>.up.sql` and `.down.sql` under `internal/adapter/outbound/postgres/migrations/`. Numbering is monotonic; a migration already on `main` is **never edited** (the guard hook blocks it): add a new one.
2. A tenant-scoped table gets `ENABLE` and `FORCE ROW LEVEL SECURITY`, the `tenant_isolation` policy using `usage_current_tenant()`, `REVOKE ALL FROM PUBLIC`, and grants to `usage_app` / `usage_system` for exactly the DML used (LLD §4.3). Update the grant matrix in `test/postgres` (`TestGrants_MatchTheMatrix` fails on a missing **or extra** privilege) and add RLS tests.
3. Changes are additive and two-release backward-compatible (LLD §19.1): no destructive change in the same release as the last read or write of the object. New indexes on large tables use `CREATE INDEX CONCURRENTLY` (outside a transaction); add a constraint to a populated table `NOT VALID` first and `VALIDATE` in a later release.
4. The platform libraries own `outbox_events`, `outbox_dead_letters`, `processed_events` and `pending_audit_entries` (`ApplySchema`); do not redefine them.
5. Apply it with `make migrate` against the compose stack. Migrations use `MIGRATION_DATABASE_URL`, direct to Postgres (a session advisory lock does not survive PgBouncer transaction pooling); it is required and never falls back to the app DSN.
6. Update `.claude/database-schema.md` (table catalogue, grants, invariants) and the CHANGELOG.

### Adding a produced event

1. Add the message and payload to `api/asyncapi.yaml`, then run `make extract-schemas` and commit both the YAML and `internal/adapter/outbound/eventbus/schemas/`. Schemas are validated at enqueue time (`ValidatingCodec`).
2. Enqueue it through `eventbus.Publisher` **inside the business transaction** (`outbox.Enqueue*` is called only from `eventbus/publisher.go`; a guard script and the hook enforce it). Never publish from a handler or a job directly.
3. A new `usage-events` type that should be audited is handed off to Audit Log **before it is published**; and a type Billing or Notification consume is handed off to them (see `docs/contract-findings/`).
4. The Glue schema must be registered in each environment's registry before the first publish (the codec fails fast at start when a produced type is not `AVAILABLE`).

### Adding or changing a consumed event

1. Add the handler in `internal/adapter/inbound/consumer/` (envelope queues, applied once through `port.Inbox`) or, for the usage feed, in `inbound/feed/` (`port.BatchInbox`). The consumers, DLQ forwarding, deletes and retries are platform-events': do not write a receive loop or call the SQS SDK.
2. Decide the failure class: a message that can never be applied is dead-lettered per message (`BatchDeadLetter` / the handler's DLQ path); anything else is retried. An event type we do not act on is acknowledged.
3. Lifecycle events use the envelope `time` (never `reason` or `export_s3_key`). The usage feed requires an envelope with a UUID `id`; the contract with the AI team is `docs/contract-findings/2026-12-02-handoff-to-ai-team-usage-feed-envelope.md`, and a real forwarder message is pinned in `inbound/feed/testdata/`.
4. Update the AsyncAPI consumed schema and the event table in `ARCHITECTURE.md` and the README.

### Adding a CronJob

1. Add the job name to the `jobs` list in `cmd/jobs/main.go` and its body (close jobs write one AL-5 entry per run, in a separate transaction after the run, also when the run aborts early; a failed enqueue fails the job).
2. Add the CronJob to `deploy/helm/templates/cronjobs.yaml` (UTC schedule, `concurrencyPolicy: Forbid`, `backoffLimit: 0`, a per-job `activeDeadlineSeconds`) and to `test/helm/workloads_test.go`. Every pod keeps the ServiceAccount `commercial-usage-metering` and `app.kubernetes.io/name: commercial-usage-metering`, with the component label `jobs`.
3. Jobs push their metrics to `PUSHGATEWAY_URL` at the end of a run; a job that reads a queue, Valkey or Entitlements reads only its own `secretKeys.jobs`.
4. Document it in the README job table and `ARCHITECTURE.md`; add a runbook for any alert.

### Adding an environment variable

1. Add it to `.env-example` with a comment on purpose and accepted values (LLD §12 names the defaults).
2. Read it through `internal/envx` in the composition root; add it to the process's `required` list only if it is needed at start (a process refuses to start without its required variables, with a clear list).
3. Add it to the README environment table and to the Helm values and the right process's `secretKeys.*` or `env` (each process reads only its own keys; the migrate DSN is its own Secret).
4. Prefer the platform libraries' own names (`PG_*`, `SQS_*`, `OUTBOX_*`) over inventing one.

## Testing requirements

| Layer | Location | Docker | Notes |
|---|---|---|---|
| Unit | `test/unit/`, in-package `_test.go` | No | Fakes for the ports; table tests for periods, quota (§8.3), add-on (§8.5), settlement ids, decoders, handlers, the feed handler, metrics |
| PostgreSQL / RLS | `test/postgres/` (`-tags=integration`) | Yes | Real Postgres via testcontainers, run as `usage_migrate`/`usage_app`/`usage_system` (never a superuser): schema, RLS isolation and fail-closed, the exact grant matrix, DB-enforced invariants, stores, the inbox, partitions, close, sync, reports |
| Integration | `test/integration/` (`-tags=integration`) | Yes | Cross-service; the Entitlements contract test runs only when `ENTITLEMENTS_CONTRACT_URL` and `ENTITLEMENTS_CONTRACT_DB` are set |
| E2E | `test/e2e/` (`-tags=e2e`) | Yes | The router wired as in `cmd/server` |
| Helm | `test/helm/` (`-tags=helm`) | No | Pod identity, the CD-19 access matrix, secrets per process, CronJobs, routes, guards, alerts and their runbooks (`make test-helm`) |
| Smoke | `make test-smoke` | No (image only) | CI-only: the built image is ≤ 200 MB and exits non-zero on missing required env vars (`.github/scripts/smoke-tests.sh`) |

All unit tests must pass without Docker (`make test-unit`). Run the race detector before a PR (`make race`; `make ci` does it through `test-ci`).

### Canonical test cases

These are load-bearing for the service's correctness and security; do not break them without a design conversation:

- **`test/postgres` `TestGrants_MatchTheMatrix`**: the exact privilege matrix per role. A missing or extra privilege fails.
- **`test/postgres` RLS tests**: no row without a bound tenant (fail-closed), no cross-tenant leak across a pooled PgBouncer backend, the nil UUID never a tenant.
- **`test/postgres` invariant tests**: one open period and no overlap (UP-1), `(month, call_id)` dedupe (UE-1), insert-only events, immutable `period_totals`, unique `request_id` (USG-INV-8), `gateway_tokens` never rendered.
- **`test/postgres` `TestInbox_OncePerConsumer` and `TestInbox_BatchOnce`**: an event runs once per consumer; a batch claims ids in one statement; a failed batch leaves no claim; a non-UUID id claims nothing.
- **`internal/adapter/inbound/feed` `TestForwarderMessage_IsAccepted`**: the AI team's real forwarder message passes the decoder and the batch handler.
- **`internal/adapter/inbound/http` `problem_test.go`**: the RFC 9457 contract on 400, 401, 404, 405, 413, a panic (no leaked text) and the preserved business codes.
- **`internal/adapter/outbound/metrics` `TestScrapeComplies`**: a live scrape validated against the platform metric registry.
- **`test/helm` access matrix and pod identity**: every caller, path and egress peer; the ServiceAccount and label on every pod.
- **`test/integration/entitlements_contract_test.go`**: ENT-I1, ENT-I3, UM-I2 and the ENT-D13 keys against a real Entitlements. To run it, export Entitlements' `origin/main` with `git archive` into a scratch directory (never change their checkout), start its compose stack under another project name with remapped ports, and point `ENTITLEMENTS_CONTRACT_URL` and `_DB` at it. Re-run it before the first deployment to each environment.

Run a single test:

```bash
go test ./internal/adapter/inbound/feed/ -run TestForwarderMessage -v
go test ./test/unit/... -run TestQuota -v
go test -tags integration ./test/postgres/ -run TestInbox -count=1 -v
go test -tags helm ./test/helm/ -run TestAuthorizationPolicy_Matrix -v
```

### Coverage gate

`make ci` fails below **95 %** of statements on the merged `coverage.out` (unit, Postgres and integration suites; `.github/scripts/coverage-gate.sh`, `COVERAGE_THRESHOLD` overrides it locally). `make cover-func` prints a per-function summary and `make cover` an HTML report. Aim for coverage where it matters (decoders, RLS-guarded stores, the close and settlement paths, the problem contract) rather than padding trivial code.

### Testcontainers note

The Postgres and integration suites start real containers; Docker must be running. They use no compose services of their own, so `make docker-up` is not needed to run them. `go test -short ./...` skips what needs Docker.

### PgBouncer protocol note

Production runs behind PgBouncer in transaction mode, so the pools use `PGBouncerMode` and the tenant GUC is set with `set_config('app.tenant_id', …, true)` inside each transaction. Test helpers that seed data use a raw pool against the direct Postgres container (the extended protocol), and the app and system pools through pgcommon, so an RLS test exercises the same path production does.

## Linting

```bash
make lint          # golangci-lint, with and without the integration,e2e,helm tags
make arch-lint     # go-arch-lint (.go-arch-lint.yml)
make check-metrics # metric names, labels, suffixes, tiers
make metrics-lint  # naming, registry, references in alerts and runbooks, inventory
make invariant-checks
```

`.golangci.yml` enables `bodyclose`, `exhaustive`, `forbidigo`, `nilerr`, `noctx`, `revive`, `unconvert` and `unparam` on top of the standard set. The `forbidigo` rules are the platform-library and database guardrails above (`slog`, `log`, `prometheus` registration, the OpenTelemetry tracer API, pgx/pgconn connect and parse, `*pgconn.PgError`, the pgx types, the `stdlib` bridge, raw `Acquire`; tests may build fake `PgError`s and use the driver). Exported symbols in packages meant for reuse need godoc; every new package gets a package doc comment.

`make invariant-checks` runs the source gates: no session-level `app.tenant_id` binding (RLS-6), no write to a `quota:*` Valkey key and no write command in the reader files (USG-INV-12), no `net/http`, `database/sql`, pgx or go-redis under `internal/core`, the database, outbox and events-platform isolation checks, and the events-bypass check (no SNS/SQS SDK outside `cmd/server/main.go`).

## Guardrails and forbidden patterns

- **Do not commit `.env` or `.go_private_token`.** Both are in `.gitignore`; the guard hook blocks `.env` edits (edit `.env-example`).
- **Never write `SET app.tenant_id`.** The app pool binds it transaction-locally through pgcommon; a session-scoped `SET` breaks RLS-6 under PgBouncer. Always `set_config(…, true)` / `SET LOCAL`. The nil UUID is never bound as a tenant.
- **Never write the token ceiling or the counters.** `quota:tenant:*` and `quota:usage:*` are read-only here (USG-INV-12): `MGET` only, a read-only ACL user, a guard hook and a CI script. A mismatch produces telemetry and an alert, never a write.
- **Never enforce, never compute a limit.** No code path refuses or delays a tenant's call (USG-INV-1); every limit comes from ENT-I1 (USG-INV-2). Never write zero, unlimited or a default on a failed render (USG-INV-6).
- **Never call IAM** and never present `commercial-system` to it (USG-INV-11).
- **Never store or log content or user identity** (USG-INV-10): no prompt, answer, user id or email; `capability` is truncated to 64 characters and never a label.
- **Operator routes** re-check `platform_operator` and `x-user-id` before any database access; mutations need a `reason`.
- **ENT-I3:** a deterministic `request_id` (UUID v5), a `pending` row written **before** the call, and the call always sends the id stored on that row. Retry `409`, `5xx` and timeouts with the **same** id; `400, 401, 403, 404, 405` set `failed`; any other `4xx` alerts (`client_error`) but retries. **ENT-I1:** only `404` with `errorCode: "NOT_FOUND"` is an unknown tenant; `ROUTE_NOT_FOUND` and `405` are client defects.
- **Conversion:** `converted_at` is the `TenantConverted` envelope `time`. `FEATURE_CONVERSION_RESET` must equal Entitlements' (both `true`).
- **Every state change and its event share one transaction** (LLD §7.4). No dual writes; no "publish first, commit later."
- **Never edit a migration already on `origin/main`.**
- **Never commit on `main`.** Branch first; check the branch and that its PR is still open (`gh pr view`) before every commit and push.

## Documentation update checklist

When a change touches a contract or a flow, update:

| What changed | Documents to update |
|---|---|
| New HTTP route | the handler and `router.go` · swag annotations (`make swag`, commit `docs/swagger/`) · README route table · `docs/errors.md` for a new code · the LLD §10.2 table, NetworkPolicy and `test/helm/access_matrix_test.go` for a new caller |
| New problem type | `problems.go` · `docs/errors.md` · `rev-0.6-pending.md` if it is a new status class |
| New produced event | `api/asyncapi.yaml` · `make extract-schemas` and commit the schemas · README events table · `ARCHITECTURE.md` events section · a hand-off to the consumers (Audit Log, Billing) |
| Changed consumed event or the feed contract | `api/asyncapi.yaml` · the handler and its tests · `docs/contract-findings/` (the hand-off or reply) · README integrations |
| New environment variable | `.env-example` · README environment table · Helm values and `secretKeys` · LLD §12 via `rev-0.6-pending.md` |
| New migration | `.claude/database-schema.md` (catalogue, grants, invariants) · CHANGELOG · the grant matrix test |
| New or changed metric or alert | `make metrics-registry` · `docs/observability/metric-registry.md` · the runbook under `docs/runbooks/` · LLD §11 via `rev-0.6-pending.md` |
| New CronJob | `cmd/jobs` · `deploy/helm/templates/cronjobs.yaml` · `test/helm` · README job table · `ARCHITECTURE.md` deployment table |
| Changed flow or a new port or client | `ARCHITECTURE.md` (sequence diagram, port or adapter section) · `.claude/CLAUDE.md` if a rule changes |
| Any change that differs from the approved LLD | `docs/lld/rev-0.6-pending.md` (the LLD is not edited during the build) |
| Any change to behaviour, a default, a contract, a name or a path | `CHANGELOG.md` `[Unreleased]` (a dated section, newest first) |

Before a PR, run the read-only review agents on a diff file (`git diff main...HEAD > <scratch>/review.diff; git diff HEAD >> <scratch>/review.diff`): **`invariant-reviewer`** (USG-INV-*, RLS and pools, outbox and inbox, layering), **`docs-consistency-reviewer`** (docs against code and each other) and **`contract-checker`** (the contracts with Entitlements, IAM, the AI team, Platform edge, Billing and Audit Log).

## Branch naming

Feature branches follow one of these forms:

- `feat/<short-topic>`: a new capability
- `fix/<short-topic>`: a bug fix
- `docs/<short-topic>`: a documentation-only change
- `test/<short-topic>`: tests or fixtures only
- `chore/<short-topic>`: dependencies, tooling, CI, refactors with no behavioural change

Base new branches off the latest `main`. When a change is stacked on another open PR, target that PR's branch; the repository squash-merges and deletes merged branches, so after the lower PR merges, merge `origin/main` into the upper branch (resolve with `-X ours` after checking that main's tree equals the lower branch's final tree, then remove any file the upper branch had deleted) and push without forcing.

## Pull request checklist

- [ ] `make ci` passes locally: `tidy`, `fmt-check`, `vet`, `lint`, `arch-lint`, `check-metrics`, `invariant-checks`, `test-ci` (race detector included), the 95 % coverage gate and `build`
- [ ] `make metrics-lint` passes if a metric, alert, runbook or label changed; `make helm-check` and `make test-helm` pass if `deploy/` changed
- [ ] New behaviour is covered in the right layer (`test/unit`, `test/postgres`, `test/integration`); a new table has RLS tests and a grant-matrix update
- [ ] No session-scoped `SET app.tenant_id`; no new cross-tenant data path; no pgx/pgconn, `slog`, `prometheus` or SQS/SNS SDK import where the guardrails forbid it
- [ ] `make swag` run if a handler annotation changed; `make extract-schemas` run and the schemas committed if `api/asyncapi.yaml` changed
- [ ] `CHANGELOG.md` `[Unreleased]` updated (`.github/workflows/changelog-check.yml` fails a PR that touches `internal/`, `api/`, `deploy/` or `cmd/` without an entry)
- [ ] `docs/lld/rev-0.6-pending.md` updated for any difference from the approved LLD; the documentation checklist above reviewed
- [ ] The three review agents were run on the diff
- [ ] The PR description lists any behaviour visible to API consumers or other teams and any open item with another team (Entitlements, the AI team, Platform edge, Audit Log, Billing, Finance)

## Commit style

Keep messages concise and describe the *why*. Use a short imperative subject line (≤ 72 characters), then a body when the reason is not obvious. Reference the LLD section, invariant or `B-n` when it clarifies the change:

```
Consume the usage feed through platform-events batch consumer

Claim a receive's envelope ids in one statement and count the unseen
records in the same transaction; the inbox dedupes the envelope id,
(month, call_id) still dedupes a republished record. (LLD rev 0.6 B-73.)
```

```
Rename the migration DSN to MIGRATION_DATABASE_URL via pgcommon (B-72)
Enforce the Enterprise Platform Observability Standard in CI (B-75)
Adopt RFC 9457 Problem Details through platform-gincommon (B-74)
Pin the AI team's forwarder message as a feed decoder test
Align the docs with the platform-library, events, errors and metrics changes
```

## Deployment

The service is deployed as five commands of one image: the `api`, `ingest` and `worker` Deployments, seven CronJobs and the `migrate` hook (`deploy/helm`, LLD §13). It has **never been deployed**; see "Known go-live dependencies" in [CHANGELOG.md](CHANGELOG.md) and the go-live gates in LLD §13.4 before any deployment. Releases are handled by the platform CD pipeline.

**On a pull request and on push to `main`** (`ci.yml`):
1. `Validate / Test` (`validate-test.yml`: unit, Postgres and e2e suites with the race detector, merged coverage and the 95 % gate) and `Validate / Quality` (`validate-quality.yml`: `go mod verify`, the invariant and metric scripts, `vet`, `lint`, `arch-lint`, Swagger drift, Helm render and the access matrix, `promtool`) run in parallel.
2. The image is built (`linux/amd64`, distroless, layers cached in GHA and GHCR).
3. Trivy (CRITICAL/HIGH/UNKNOWN, fixed only, SARIF to the Security tab, CycloneDX SBOM) and the smoke tests run once the image exists.
4. A PR summary is posted; on `main`, the image is pushed to GHCR.

**On a `v*` tag** (`release.yml`): validate, build the binary (the CHANGELOG must have a section for the tag), build and scan the image, then publish the release with checksums and the SBOM.

Staging and prod chart renders need the release pipeline's IRSA role and Postgres CIDRs (`test/helm/testdata/values-pipeline.yaml`). A change that affects another team's deployment (a new caller, queue, schema, a feature flag that must match theirs such as `FEATURE_CONVERSION_RESET`) is raised with that team before it ships.
