# CLAUDE.md

Guidance for Claude Code in the **Usage & Metering service** (`commercial-usage-metering`), a Go microservice in the Commercial domain of the Tender Management SaaS platform.

- **Design:** `docs/lld/commercial-lld-usage-metering-service.md`, rev 0.5, **approved** 30 Nov 2026. Read the sections that apply before changing code. Where the LLD and the Commercial HLD (v0.73, `~/XPertPMS/Commercial/commercial-hld-docs/`) disagree, the HLD wins. If you find a gap or contradiction, stop and ask; do not invent the missing piece.
- **Build plan:** `docs/usage-metering-implementation-prompt.md`. Phases P0 to P8, one branch and one PR each.
- **Templates:** `~/XPertPMS/IAM/iam-org-membership` (structure, tooling) and `~/XPertPMS/Commercial/commercial-entitlements-service` (nearest sibling, and the other side of ENT-I1, ENT-I3, UM-I2 and the ENT-D13 keys).

## Build status

| Phase | Scope | Status |
|---|---|---|
| P0 | Scaffold: module, `cmd/server` (health, metrics, shutdown), tooling, CI, Helm `api`, `.claude/` | **Built** |
| P1 | Schema, RLS, grants, partitions, migrations, `cmd/migrate`, app pool and `syspool`, `/readyz` on the pool, migrate hook | **Built** |
| P2 | Domain (periods, quota evaluation §8.3, add-on accounting §8.5, settlement request ids, effective limits); Entitlements client (ENT-I1, ENT-I3); first metric | **Built** |
| P3 | Usage-feed ingest (`cmd/ingest`); quota events; outbox (the inbox comes with the envelope consumers, P4) | **Built** |
| P4 | Entitlements events; limit path; token-ceiling read-back; API sampling; lifecycle (`cmd/worker`) | **Built** |
| P5 | Period close, settlements, UM-I2, `UsagePeriodClosed` (`cmd/jobs`) | **Built** |
| P6 | Tenant, internal and operator APIs (UM-T1, UM-I1, UM-O1, UM-O4, UM-O5, UM-O7); AL-5 through platform-audit | **Built** |
| P7 | Reconciliation (UM-O2, UM-O3), trial-usage report (UM-O6), partitions, pruning | **Built** |
| P8 | Full Helm chart, policies, alerts, runbooks | **Built** |

Update this table and the CHANGELOG in each phase's PR.

**After P8 — production-readiness review (LLD B-77, PR #14, branch `fix/production-readiness`).** Ingest locks the period `FOR SHARE` against an in-flight close; poison-message isolation in the feed; the `past_time_clamp` reject (`LATE_RECORD_REVISION_WINDOW` + 1 day); leader-check timeout and `worker_leader` gauge; migration `000006` and `render_applies` pruning (`RENDER_APPLIES_RETENTION_DAYS`); release deploys only stable tags, by digest, with a health gate and rollback; four new alerts. Before go-live: set `USAGE_METERING_OPERATOR_JWT_ISSUER` and `_JWKS_URI`, add reviewers to the `production` environment, and run the release workflow once. Details: CHANGELOG and `docs/lld/rev-0.6-pending.md` (B-77).

**Since then (3 Dec):** Entitlements and Audit Log contract checks (B-78, B-79; PRs #15, #16). PR #17: the Retrieval & Generation (R&G) check (B-80). R&G is compatible on the feed record, the `TenantQuotaRestored` envelope and Glue framing, and the Valkey keys (it touches none); it calls no UM API. Their `usage-rag-q` Glue fix is merged (PR #32, `99db4f5`). Still open: the `gateway-usage-q` subscription must have `RawMessageDelivery=true` (B-70), and the `usage-rag-q` subscription (`EventType = TenantQuotaRestored`, raw) is Platform's. Local stack: `floci-ui` console on :4506.

## What the service is (LLD §2)

It **counts** usage (LLM tokens from the AI team's feed, API requests sampled from the ingress counters), **raises** quota events (`TenantQuotaWarning`, `TenantQuotaExceeded`, `TenantQuotaRestored`), **propagates** Entitlements' limits to the ingress and the Gateway allow-list, **reads back** the token ceiling Entitlements publishes in Valkey (ENT-D13), **closes** monthly periods and reports add-on consumption to Entitlements (ENT-I3), and settles before a pack expires (UM-I2).

It **never enforces** (USG-INV-1), **never computes a limit** (USG-INV-2), **never writes the token ceiling or the counters** (USG-INV-12), **never calls IAM** (USG-INV-11), and **never stores content or user identity** (USG-INV-10). The full invariant list is LLD §3.4.

## Commands

```bash
make setup          # .env from .env-example; install git hooks
make docker-up      # Postgres (5437) + PgBouncer (5436) + Valkey (6385) + floci (4571) + floci-ui (4506, console)
make migrate        # apply migrations (MIGRATION_DATABASE_URL, usage_migrate)
make run            # api on :8080 (HTTP_PORT), metrics on :9090 (needs docker-up: floci consumer queues)
make run-ingest     # ingest (needs docker-up: floci gateway-usage-q)
make run-worker     # worker (leader-elected; FEATURE_LIMIT_RENDER off by default)
make run-job JOB=period-close  # a CronJob: period-close | period-close-catchup | late-usage-reclose | trial-usage-report | partition-maintenance | outbox-prune | processed-events-prune
make ci             # tidy, fmt-check, vet, lint, arch-lint, check-metrics, invariant-checks, test-ci, coverage-gate (95 %), build
make metrics-lint   # naming, registry, `metricslint refs` over deploy/ and runbooks, inventory is current
make test-unit      # no Docker
make test-postgres  # schema, RLS, grants, invariants (testcontainers)
make test-integration  # cross-service; the Entitlements contract test skips unless configured
make test-helm      # chart rules: pod identity, CD-19 access matrix, secrets, CronJobs, routes, guards, alerts
make helm-check     # helm lint + template + kubeconform (four overlays) + promtool
make metrics-registry  # regenerate docs/observability/metric-registry.md (CI checks it)
make arch-lint      # go-arch-lint (.go-arch-lint.yml)
make swag           # regenerate docs/swagger/ (commit it)
```

## Architecture (LLD §3)

Clean Architecture: `internal/core/domain` (standard library only) → `core/port` (domain only) → `core/service` (domain and port only). Adapters implement ports; `cmd/*/main.go` are composition roots. `.go-arch-lint.yml` allow-lists vendors per component, so `net/http`, pgx and go-redis stay in adapters and `cmd` (LLD §3.2). Add a component and its `canUse` when a phase adds a package.

Processes: `api` (`cmd/server`), `ingest` (`cmd/ingest`), `worker` (`cmd/worker`, one active by advisory lock), `cmd/jobs --job=<name>` CronJobs, `cmd/migrate` Helm hook. One image.

## Rules that matter most

- **Platform libraries only (LLD rev 0.6 B-76).** Logs, metrics and traces go through platform-gincommon (its logger, `gincommon.New*Vec`, `NewTracer`/`NewSpanTracer`); the database through platform-pgcommon (pools, `ConfigFromEnv[With]`, `Tx`/`Rows`/`ErrNoRows` aliases, `IsUnavailable`, `MigrationDSNFromEnvStrict`); events, outbox, inbox dedup, DLQ, queue stats and Glue framing through platform-events (v2.4.0); error bodies through gincommon's RFC 9457 problems. `forbidigo`, arch-lint and the guard scripts enforce it: no `slog`/`log`, no `prometheus` registration, no pgx or pgconn imports in production code, only `cmd/server/main.go` imports the SQS SDK. The one direct `client_golang` use is the Pushgateway push.
- **Usage feed (B-73):** `inbound/feed` is the platform-events batch handler for `gateway-usage-q`. The body is an envelope with a UUID `id` (else dead-lettered); a receive's ids are claimed with `port.BatchInbox` and its records counted in the same transaction; `(month, call_id)` (UE-1) still dedupes a republish. Lag and the drained signal come from the poll observer, never from idleness.
- **Errors (B-74):** handlers call `gincommon.AbortWithProblem`; no handler writes an error body. Problem types live in `internal/adapter/inbound/http/problems.go`, the catalog is `docs/errors.md`. Validation uses `invalid(c, field(...))` and `bindBody`, not a service type.
- **Metrics (B-75):** Tier 3 names `commercial_usage_metering_*`; `outcome` and `route` are reserved by the central label vocabulary, so use `result` and `contract`. `TestScrapeComplies` validates a live scrape; a new metric means `make metrics-registry`.

- **Pools:** tenant-scoped work runs on the app pool (`usage_app`, RLS, GUC bound transaction-locally by pgcommon (`set_config(…, true)`)). Ingest, the worker, the jobs, the api's outbox runner, consumers and audit drainer, and non-tenant operator routes (UM-O2, UM-O3, UM-O6, UM-O7) use the sysPool (`usage_system`, BYPASSRLS). The nil UUID is never bound as a tenant (LLD §4.3).
- **Migration DSN:** `MIGRATION_DATABASE_URL` (the platform name, B-72), required; never the app DSN.
- **ENT-I3:** deterministic `request_id` (UUID v5 over tenant, period, kind, seq). A `pending` row is written before the call, and the call always sends the id stored on that row. Retry `409`, `5xx` and timeouts with the **same** id. `400`, `401`, `403`, `404`, `405` set `failed`. Any other 4xx is alerted (`client_error`) but retried (LLD §18.1.2).
- **ENT-I1:** only `404` with `errorCode: "NOT_FOUND"` is an unknown tenant. `ROUTE_NOT_FOUND`, `405` and other `4xx` are client defects (LLD §8.4 step 2).
- **Conversion:** `converted_at` is the `TenantConverted` envelope `time`, the moment Entitlements resets at (LLD §8.8). `FEATURE_CONVERSION_RESET=true`.
- **Operator routes:** re-check `platform_operator` (membership in comma-joined `x-tenant-roles`) and `x-user-id` before any database access; `x-tenant-id == :id` on tenant routes, the nil UUID on the others; `reason` required on UM-O2, UM-O4, UM-O5 (LLD §10.4). Tenant routes run on the app pool with `port.WithTenant(:id)`; the non-tenant routes are wired on the sysPool: UM-O7 in `cmd/server/usage.go`, UM-O2, UM-O3 and UM-O6 in `cmd/server/reports.go`. UM-O2's idempotency record is keyed on the route alone (`UM-O2:<key>`, no tenant bound; `idempotency_records` has no RLS).
- **AL-5:** entries go through `port.AuditEnqueuer` (`postgres.AuditEnqueuer` over platform-audit's outbox); the api's drainer delivers them. UM-O4 and the resync enqueue in the business transaction; the close jobs write one entry per run in a separate transaction after the run (also when the run aborts early), and a failed enqueue fails the job. UM-O2 (completed or failed) and `trial-usage-report` (only when it builds a report) enqueue in the result's transaction (B-61). Entry types, actors and targets: LLD §10.6 and rev-0.6 B-48.
- **Pod identity:** every pod runs as ServiceAccount `commercial-usage-metering` with `app.kubernetes.io/name: commercial-usage-metering`; workloads differ by `app.kubernetes.io/component` (`api`, `ingest`, `worker`, `jobs`, `migrate`) (LLD §13.1). `test/helm` enforces it.
- **Chart (P8):** `test/helm/access_matrix_test.go` pins the §10.2 matrix: a new caller, path or egress peer needs the LLD table, the policy and the test changed together. Each process reads only its own `secretKeys.*`; the migrate DSN is in its own Secret. Staging and prod renders need `test/helm/testdata/values-pipeline.yaml` (the release pipeline's IRSA role and Postgres CIDRs). Every alert names a runbook under `docs/runbooks/`, and a test checks the file exists. A new metric means `make metrics-registry`.
- **`FEATURE_CONVERSION_RESET` must equal Entitlements' (LLD §8.8):** both default to `true` (P-6; Entitlements' reply of 1 Dec 2026, Entitlements PR #29). Don't deploy to an environment until Entitlements confirms `true` is deployed there. `false` is only ever set jointly, as a rollback. With the flags different, a conversion splits our period while the Gateway counter is not reset, and the `window_reset` restore resumes runs the Gateway still refuses.
- **`UsagePeriodClosed` hold (Audit Log D-33):** don't enable period closes in a shared environment until Audit Log confirms the `usage-audit-q` filter is set there. Staging and prod render `cronjobs.holdPeriodClose: true` (suspends `period-close`, `period-close-catchup`, `late-usage-reclose`); set it `false` only after that confirmation. A new `usage-events` type that should be audited is handed off to Audit Log before it is published.
- **LLD changes:** the approved LLD isn't edited during the build. Add each change to `docs/lld/rev-0.6-pending.md`.
- **Contracts owned elsewhere are not changed here.** If Entitlements, the AI team or Platform edge code disagrees with the LLD, report it (contract-checker agent).
- **Retrieval & Generation (AI team) consumes `TenantQuotaRestored` on `usage-rag-q`** (Glue-decoded; `resource = llm_tokens` resumes runs, `api_requests` is acked). It calls no UM API and writes no quota key. Check: `docs/contract-findings/2026-12-03-retrieval-generation-compat-check.md`.
- **Open with the AI team:** usage feed (UM-OQ-12) is built against the LLD schema behind a pinned copy and a contract test; the Gateway allow-list renderer (UM-OQ-11) is built against the unagreed §18.2 body `{tenant_id, tier}` and stays off while `GATEWAY_CONFIG_BASE_URL` is unset; don't set it before the contract is agreed.

## Contract test against a real Entitlements (LLD §18.7)

`test/integration/entitlements_contract_test.go` runs only when `ENTITLEMENTS_CONTRACT_URL` and `ENTITLEMENTS_CONTRACT_DB` (and `ENTITLEMENTS_CONTRACT_TOKEN` for a dev instance) are set; otherwise it skips. To run it, export Entitlements' `origin/main` with `git archive` into a scratch directory (never change their checkout). Then start its `docker compose` stack under another project name, with an override file that remaps the ports and sets `IAM_ORG_BASE_URL` and `TEMPORAL_HOST_PORT=""`. Point the variables at it.

As of Entitlements `e574af6` (PR #28), all four tests pass, including with an empty Valkey ([results](../docs/contract-findings/2026-12-01-entitlements-contract-test-results.md)). EC-1 to EC-4 are closed. The earlier failures on `75e8bbf` are in [`docs/contract-findings/2026-11-30-entitlements.md`](../docs/contract-findings/2026-11-30-entitlements.md). Re-run it before the first deployment to each environment.

## Git

Check the branch and that its PR is still open (`gh pr view`) before every commit and push. Never commit on `main`; if a phase's PR has merged, branch from `origin/main`.

## Hooks and agents

`.claude/settings.json` wires:
- **PreToolUse `.claude/hooks/guard-invariants.sh`** (needs `jq`). It blocks edits to `.env`, edits to a migration already on `origin/main`, a non-LOCAL `SET app.tenant_id`, `database/sql` or raw pgx pools in production Go, the SNS/SQS SDK outside `cmd/server/main.go`, `outbox.Enqueue*` outside `eventbus/publisher.go`, `internal/core` importing an adapter, and any write to `quota:tenant:*` / `quota:usage:*` (USG-INV-12). Bash edits are not seen; CI stays the gate.
- **PostToolUse `.claude/hooks/gofmt.sh`**: `gofmt -w` on each edited Go file.

Agents (read-only), run before a PR with a diff file (`git diff main...HEAD > <scratch>/review.diff; git diff HEAD >> <scratch>/review.diff`):
- **`invariant-reviewer`**: USG-INV-*, RLS and pools, outbox and inbox, idempotency, authorization, conversion moment, layering, pod identity.
- **`docs-consistency-reviewer`**: docs against code and each other.
- **`contract-checker`**: this service's contracts against Entitlements, IAM, the AI team, Platform edge, Billing and Audit Log.

Reference files (read the one that applies before changing code):

| File | What it holds |
|---|---|
| [`architecture.md`](architecture.md) | The package tree with each file's purpose, the layer rules and the pools |
| [`key-files.md`](key-files.md) | The critical files and what to know before touching them |
| [`api-caching-events.md`](api-caching-events.md) | Routes, authorization, status codes, "no cache of our own", consumed and produced events |
| [`request-flows.md`](request-flows.md) | Ingest, quota, limit path, add-on accounting, close, settlement, conversion, reconciliation, concurrency, retention |
| [`operations.md`](operations.md) | Security, SLOs, metrics and alerts (with runbooks), configuration, deployment, testing, integration points |
| [`database-schema.md`](database-schema.md) | Roles, RLS, the grant matrix, DB-enforced invariants, partitions, per-phase table use |
| [`../docs/errors.md`](../docs/errors.md), [`../ARCHITECTURE.md`](../ARCHITECTURE.md), [`../docs/runbooks/`](../docs/runbooks/README.md) | The error catalog; the architecture with diagrams; one runbook per alert and the escalation |
