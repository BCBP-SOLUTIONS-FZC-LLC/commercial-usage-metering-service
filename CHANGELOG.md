# Changelog

All notable changes to this service are documented here. Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versioning follows SemVer ([VERSIONING.md](VERSIONING.md)).

This service has never been deployed to any environment: there is no released version yet, so everything lives under `[Unreleased]`. The file records what is true now and what is still outstanding, newest first. The build itself followed phases P0 to P8 from the approved LLD (`docs/lld/commercial-lld-usage-metering-service.md`, rev 0.5; plan in `docs/usage-metering-implementation-prompt.md`); each phase's entry is kept below with its PR. Every change the build found against the LLD is listed in `docs/lld/rev-0.6-pending.md` (B-1 to B-80); the approved LLD itself is not edited during the build. Section titles carry the date and, where there is one, the PR or LLD change.

## [Unreleased]

### Added (2026-12-05 — Notification hand-off, LLD rev 0.6; tests and docs only)

- The Notification hand-off asks nothing of this service, but Notification builds `usage.quota_warning`, `usage.quota_exceeded` and `usage.quota_restored` from our events on `usage-notification-q`. **`test/unit/notification_contract_test.go`** pins the three event type names, the fields its templates read (`resource`, `period_end`, `threshold_pct`, `plan_code`, `cause`), the absence of personal data (USG-EVT-4) and the `usage-notification-q` subscription (exactly the three quota events, not `UsagePeriodClosed`) in `api/asyncapi.yaml`.
- Answer to Notification: `TenantQuotaRestored` is already built (USG-INV-5); Commercial HLD v0.74 drops its "to build" status for the producer.
- No code, event, schema or route change.

### Fixed (2026-12-04 — quota event key, LLD B-82)

- **A restore, or a second exceed, at a limit seen before in the period was silently dropped.** `quota_event_log` was keyed `(tenant, period, resource, event_type, limit_value)`. When a limit returned to an earlier value (a pack, its expiry, another pack: 1000 → 2000 → 1000 → 2000), the second `TenantQuotaExceeded` was dropped as a duplicate, and `CompleteRestore` cleared `restore_pending` and committed with **no** `TenantQuotaRestored`, so Retrieval & Generation never resumed the runs it had suspended on quota.
- **Fix:** migration `000008_quota_event_episode` adds `episode` (the number of `TenantQuotaRestored` already logged for the tenant, period and resource) to the key. USG-EVT-1 now holds within an episode, and every restore ends one, so a limit that comes back is announced and restored again; a redelivery inside an episode is still dropped. `CompleteRestore` now fails the transaction instead of clearing `restore_pending` if its row cannot be logged. Backward-compatible with the previous release (its inserts take `episode` 0 under `ON CONFLICT DO NOTHING`); the down migration keeps only episode 0.
- **Test:** `TestSync_LimitReturnsToAnEarlierValue` (it failed on the old key: both events were dropped).

### Changed (2026-12-03 — PostgreSQL 19)

- **Local stack and tests run PostgreSQL 19** (`postgres:19-alpine`; the compose file had 17 and the testcontainers harness 16). The schema, RLS, grants, partitions and all migrations apply unchanged and `test/postgres` passes on 19.0. Postgres 18+ images keep `PGDATA` under `/var/lib/postgresql/<major>/docker`, so the compose volume is now mounted at `/var/lib/postgresql`; a local volume made by an older major cannot be reused (`docker compose down -v` once, which drops local data).
- **Every local image is pinned to its latest release:** `postgres:19-alpine`, `edoburu/pgbouncer:v1.26.1-p0` (was `latest`), `valkey/valkey:9.2-alpine` (was 8), `floci/floci:2.6.0-compat` (was 2.1.0-compat), and the new `floci/floci-ui:0.9.0` (console on `localhost:4506`; `make docker-up` starts it). The stack was booted on these and the seven migrations applied on Postgres 19.
- **`scripts/init-floci.sh`: the SNS subscription attributes are JSON.** floci 2.6's AWS CLI rejects the shorthand with an inline JSON `FilterPolicy` (`ParamValidation`, exit 252), so floci shut itself down at start. Verified: `gateway-usage-q` is subscribed with `RawMessageDelivery=true` and the `EventType = ModelCallCompleted` filter.
- **Not changed:** the managed database's engine version is Platform's (RDS); confirm 19 is offered and planned there, and rehearse the upgrade (`pg_upgrade` or a blue/green switchover) in staging before go-live. `usage_drop_event_partitions`, the one function that detaches and drops partitions, is covered by the suite but has not run against a production-sized table on 19.

### Known go-live dependencies (open)

- **Entitlements: `FEATURE_CONVERSION_RESET` (blocks rollout).** Both services default it to `true` (P-6; Entitlements PR #29). Do not deploy to an environment until Entitlements confirms `true` is deployed there. `false` is only ever set jointly, as a rollback; with the flags different, a conversion splits our period while the Gateway counter is not reset, and the `window_reset` restore resumes runs the Gateway still refuses (LLD §8.8).
- **Audit Log: the `usage-audit-q` filter (blocks enabling period closes).** Do not enable period closes in a shared environment until Audit Log confirms the filter for `UsagePeriodClosed` is set there (D-33). A new `usage-events` type that should be audited is handed off to Audit Log before it is published.
- **AWS topology and Glue (blocks a staging deploy).** The topic, the four queues with DLQs, the subscriptions with raw delivery and the `EventType = ModelCallCompleted` filter on `gateway-usage-q`, and the registration of the `usage-events` schemas in CI are not built (`deploy/messaging`, LLD rev 0.6 B-70). The api refuses to start without its Glue schemas.
- **AI team: the usage feed.** The feed stays off until the AI team says it is live; `INGEST_REQUIRE_PAYER` stays off until then. Open with them: the production Gateway routes (they must set `preserveXRequestID` for `call_id` to be the caller's id), the eight Bedrock `backend` values and the inference-profile question (with Product), and the Gateway allow-list contract (UM-OQ-11; `GATEWAY_CONFIG_BASE_URL` stays unset until it is agreed). `UsageMeteringFeedSilent` renders only when Prometheus scrapes the Gateway's `gen_ai_server_request_duration_seconds` and `prometheusRule.gatewayTrafficExpr` is set.
- **AI team (Retrieval & Generation): automatic resume.** Their `usage-rag-q` consumer had no `glue=True` (`runtime.py:61` at `18cf335`), so every `TenantQuotaRestored` would have been dead-lettered. Fixed and merged in their PR #32 (`99db4f5`, `glue=True` at `runtime.py:66`). Still open: the Worker Pool workflow client (until then the messages park in the DLQ), the `usage-rag-q` subscription (`EventType = TenantQuotaRestored`, raw delivery) and raw delivery on `gateway-usage-q` (their e2e script ran with wrapped delivery and corrected in R&G PR #33, open and not yet rerun against floci); follow-up and a sample envelope in `docs/contract-findings/2026-12-03-retrieval-generation-reply.md`.
- **Finance and Billing: the rerank billing unit.** Rerank carries no token count; if it is to be reconciled, its billing unit must come from them.
- **Entitlements contract test.** Re-run `test/integration/entitlements_contract_test.go` against a real Entitlements before the first deployment to each environment ([results](docs/contract-findings/2026-12-01-entitlements-contract-test-results.md)).
- **platform-gincommon gaps (reported, not worked around).** Error responses never carry `tenantId` (gincommon takes it only from its verified `RequestContext`, and this service reads `x-tenant-id` itself); the `swag` spec is Swagger 2.0 and cannot take gincommon's OpenAPI 3 `problem.OpenAPIComponents()`, so error responses are not yet in the spec; there is no Pushgateway helper, so `metrics/push.go` keeps the one direct `client_golang` use.
- **Operator routes' gateway JWT (blocks a staging or prod deploy).** The chart now refuses to render without `gateway.operator.jwt.issuer` and `jwksURI`; the release pipeline needs the variables `USAGE_METERING_OPERATOR_JWT_ISSUER` and `USAGE_METERING_OPERATOR_JWKS_URI` (Platform edge's platform-realm JWT provider). Also set required reviewers on the `production` GitHub environment, and confirm the kube-state-metrics series the new alerts use exist in the target Prometheus.
- **Not run:** `scripts/init-floci.sh` was changed for the `gateway-events` topic and the filter but not run against floci.

### Added (2026-12-03 — Retrieval & Generation compatibility check, LLD B-80)

- `docs/contract-findings/2026-12-03-retrieval-generation-compat-check.md`: this service against `llm-retrieval-generation` `99db4f5`. Compatible on the feed record, dedupe, the `TenantQuotaRestored` envelope, Glue and payload, and the Valkey keys; no HTTP calls either way. Open: provisioning (raw delivery, the `usage-rag-q` subscription).
- `docker-compose.yml`: `floci-ui` (`floci/floci-ui`, console on `localhost:4506`; now 0.9.0) beside floci; `make help`, README and CONTRIBUTING list the port.
- Docs aligned: README (§6 consumers), ARCHITECTURE, `.claude/` (status, counterparts, events), LLD rev-0.6-pending B-80.

### Added (2026-12-03 — Retrieval & Generation follow-up)

- `TestQuotaRestoredGlueEnvelope_Sample` pins a Glue-framed `TenantQuotaRestored` envelope (`internal/adapter/outbound/eventbus/testdata/`), the sample promised to the AI team, and checks that platform-events' decode codec recovers the payload.
- `docs/contract-findings/2026-12-03-retrieval-generation-reply.md`: the contract re-check against `llm-retrieval-generation` `18cf335` found one mismatch, on their side (`glue=True` on `usage-rag-q`); it also answers their open question (`resource` is `llm_tokens`).

### Added (2026-12-02 — the `.claude` agent notes)

- **Five reference notes under `.claude/`**, the set `CLAUDE.md` and the build plan always named: `architecture.md` (the package tree with each file's purpose, layer rules, pools), `key-files.md` (the critical files and what to know before touching them), `api-caching-events.md` (routes, authorization, status codes, "no cache of our own", consumed and produced events), `request-flows.md` (ingest, quota, limit path, add-on accounting, close, settlement, conversion, reconciliation, concurrency, retention) and `operations.md` (security, SLOs, the 26 metrics and the alerts with their runbooks, configuration, deployment, testing, integration points). `CLAUDE.md` now indexes them.
- **Agents:** `invariant-reviewer` gains "How to check" and a severity scale and its invariant numbering is fixed (it had a stray `15a`); `docs-consistency-reviewer` also checks the new notes, `ARCHITECTURE.md`, `CONTRIBUTING.md`, `VERSIONING.md` and the `.github` and `.githooks` READMEs.

### Changed (2026-12-02 — git hooks: guards, a commit-msg hook and a README)

- **`pre-commit`** now refuses a commit on `main` (`ALLOW_COMMIT_ON_MAIN=1` overrides), a staged `.env` or `.go_private_token`, and a change to a migration already on `origin/main`; it runs `arch-lint`, `invariant-checks` and `check-metrics` besides `tidy`, `fmt-check`, `lint` and the Swagger drift check; it skips the Go gates for a docs-only commit; and it reminds you of the CHANGELOG when production code is staged without it. About 15 seconds with Go changes.
- **New `commit-msg`** hook: blocks an empty subject, warns past 72 characters or without a blank line before the body.
- **`pre-push`** refuses a direct push to `main` (`ALLOW_PUSH_MAIN=1`), keeps the Trivy scan (`SKIP_TRIVY=1`) and gains an opt-in `PREPUSH_FULL=1` that runs `make ci` first. The protected-branch guard is not skipped by `SKIP_TRIVY`.
- **`make setup` / `make install-hooks`** install every hook in `.githooks/`, so the new hook is picked up; `.githooks/README.md` documents each hook, its switches and how to change one. The hook logic was exercised in a scratch repository with a stub `make`.

### Changed (2026-12-02 — the Makefile is documented and complete; Glue schema targets)

- **Header and per-target comments.** The Makefile opens with its purpose and the variables you may override (`JOB`, `TEST_POSTGRES_PARALLEL`, `COVERAGE_THRESHOLD`, `GO_PRIVATE_TOKEN`, `SCHEMA_GOV_IMAGE`, `GLUE_REGISTRY`, …), and every target says what it does, what it needs and which gate it belongs to.
- **`make help` is grouped and complete** (Setup, Quality gates, Tests, Run locally, Build/image/chart, Contracts and docs, Housekeeping). It was missing `test-e2e`, `test-helm`, `helm-access-check`, `coverage-gate` and `docker-build`, said `helm-check` renders three value combinations (it renders the base and the dev, staging and prod overlays) and still described the schema registration targets as coming in phase P3.
- **`make schema-register` and `make schema-verify`** (`scripts/glue-schemas.sh`): register the four produced events' schemas in the Glue registry (create or add a version, floci or real AWS), and check that each resolves to an `AVAILABLE` version, which is what the api's codec requires at start. Run `schema-verify` against an environment before deploying to it (LLD rev 0.6 B-70). The script's flow is tested with a stub `aws` CLI only; it has not run against floci or AWS (no `aws` CLI here, and port 4571 was in use).

### Fixed (2026-12-03 — review of security, correctness and operations, LLD B-81)

- **The feed's inbox was never pruned.** `processed-events-prune` listed the three api queues only; since B-73 every `ModelCallCompleted` envelope claims a `processed_events` row under `gateway-usage-q`, so the highest-volume consumer grew without bound. It is now pruned (14 days).
- **A stopped feed consumer no longer leaves ingest looking healthy.** If `consumer.Start` returned, ingest only logged it and kept answering `/livez`, counting nothing. The process now exits so Kubernetes restarts it.
- **`task_class` metric label is bounded** to the `TASK_CLASS_MAP` values plus `unknown` (`metrics.SetTaskClasses`); the feed's free-text class could grow the series count.
- **NUL bytes in feed text fields are rejected** (`invalid`) instead of failing the Postgres insert and dead-lettering sibling records.
- **UM-I2's idempotency key is tenant-scoped** (`UM-I2:<tenant>:<key>`), like the other routes.
- **The worker's `APICOUNT_VALKEY_URL` error no longer echoes the value** (it could hold a password).
- **Alerts:** `UsageMeteringOutboxStale` (oldest pending outbox event > 5 min) and `UsageMeteringFeedRejects` (a feed reject other than `content` or `purged_tenant`, which is lost usage until redriven).
- **The migrate session sets `lock_timeout=10s`** (DSN `options=--lock_timeout=10s`; an operator's own `options` is kept), so a future `ALTER TABLE` cannot queue behind a long ingest or close transaction and stall the old pods. A DSN in key=value form is unchanged.
- **Migration `000007_hot_row_tuning`:** `fillfactor` 70 (`usage_counters`) and 80 (`usage_periods`, `tenant_metering`) with early autovacuum, so the ingest path's repeated updates can be HOT. Storage parameters only; existing pages are not rewritten.
- **UM-O2 is bounded:** at most two reconciliations execute at once per process, and a CUR export with more than 100,000 distinct (model, day) pairs is refused (`invalid reconciliation source`).
- **Probes** carry `timeoutSeconds: 3` (the Kubernetes default of 1 s made every replica unready together when Postgres or SQS slowed).

Reported, not changed here (design or contract decisions): see `docs/lld/rev-0.6-pending.md` B-81.

### Fixed (2026-12-03 — Audit Log contract re-check, LLD B-79)

- The reconciliation failure text drops NUL characters before it is stored and put in the AL-5 entry (platform-audit would otherwise drop the entry).
- The `holdPeriodClose` comment and the `period-overdue` runbook say the hold is chart-only (a UM-O4 correction on a closed period, or a job run by hand, still publishes `UsagePeriodClosed`).
- The `Probe` comment says warning level, as the code does.

### Fixed (2026-12-03 — Audit Log contract check, LLD B-79)

- UM-O2, UM-O4 and UM-O5 reject a `reason` over 1000 characters or holding a NUL with `400 VALIDATION_FAILED` (field `reason`). It goes into the AL-5 entry's metadata, which Audit Log caps at 8 KiB; platform-audit drops an invalid entry client-side, so the correction would have committed with no `security_3y` record.
- The api runs platform-audit's admission `Probe` once at start (never fatal, not scheduled) and logs the result, so a refused AL-5 admission is seen at start instead of as a growing `pending_audit_entries` backlog.
- `cronjobs.holdPeriodClose` (true in staging and prod) suspends `period-close`, `period-close-catchup` and `late-usage-reclose` until Audit Log confirms the `usage-audit-q` filter (D-33); the hold was documentation only. Set it `false` to enable closes. `UsageMeteringPeriodOverdue` fires while a month stays unclosed.
- Naming: "monitoring" becomes "observability" in the docs; `deploy/monitoring/` is now `deploy/observability/`, and the chart value `networkPolicy.monitoringNamespace` is `networkPolicy.scrapeNamespace` (value `observability`, the namespace Prometheus scrapes `/metrics` from; it is also where the OTel collector and Pushgateway run); the prometheus-adapter rule ConfigMap is in `observability` too. Only the Prometheus Operator API group `monitoring.coreos.com` keeps its name.
- Open (Audit Log): tag `v0.6.0` with the AL-5 admission and the D-33 filter, and confirm the per-environment SNS filter.

### Fixed (2026-12-03 — Entitlements contract check, LLD B-78)

- The dev-only `ENTITLEMENTS_SERVICE_TOKEN` is no longer an optional env var on staging and prod pods: `optionalSecretKeys` is empty in the base values, set in `values-dev.yaml`, and the chart fails to render it outside dev (test in `test/helm`).
- The ENT-I3 timeout comment now says Entitlements no longer waits on IAM; the 12 s value is unchanged.
- `scripts/init-floci.sh` subscribes `entitlement-usage-q` with the filter `{"EventType":["tenant_entitlements_changed"]}` (it had none; R-6). Nothing is deployed to production, so there is no AWS subscription to change; the AWS provisioning must use the same filter.
- Open: turn `FEATURE_ADDON_DRAWDOWN` on before Entitlements' `FEATURE_ADDON_EXPIRY_SETTLEMENT`; re-run the contract test against Entitlements `ab18f6b` before the first deploy.

### Fixed (2026-12-03 — production-readiness review, LLD B-77)

A review of the whole service (security, money logic, operations) found no critical vulnerability; these are what it did find, all fixed.

- **Ingest could count into a period after its close committed (silent billing loss).** Ingest read the period with a plain `SELECT`, the close holds it `FOR UPDATE`: a record that saw `closing` was stored on time and its counter moved after the close committed, so the tokens were in no `period_totals` revision and `late-usage-reclose` skipped them. Ingest now reads the period `FOR SHARE` (`findPeriodShared`); `TestIngest_WaitsForCloseInFlight` fails without it.
- **Ingest locking.** The period read waits at most 5 s (`lock_timeout`) behind a close and the batch is re-run (deadlock, serialization or lock timeout) after a short jittered pause.
- **Worker.** The leader's health check is bounded by one tick (a blackholed connection no longer leaves two leaders); a panic in a periodic job is logged and the job runs again at its next interval instead of killing the leader; `RemoveStopped` no longer stops at the first failing target and its backoff is under the mutex; new gauge `worker_leader` and alert `UsageMeteringWorkerNoLeader`.
- **Feed.** a record whose period ended longer ago than `LATE_RECORD_REVISION_WINDOW` (+ a day) is dead-lettered `past_time_clamp` (it could not be re-closed and opened an old period; measured from the period end, as the close does, so a record of a still-open or recently closed period is countable however old its timestamp); identifier fields are length-bounded (`task_class` is a metric label), free text is cut; one poison message in a receive no longer retries and eventually dead-letters its neighbours.
- **Settlement.** `RecordSettlement` accepts a row an operator marked `failed` while the call was in flight and checks the rows affected (a lost update left `tokens_covered` unset and the expected ceiling understated); a recorded drawdown now asks the worker to re-read ENT-I1.
- **Retention.** Migration `000006` and `processed-events-prune` delete finished `render_applies` older than `RENDER_APPLIES_RETENTION_DAYS` (30). `outbox_dead_letters` is deliberately not pruned (a dead letter can be a financial event that needs replay).
- **HTTP.** The docs token is compared in constant time and `DOCS_ENABLED` without `DOCS_AUTH_TOKEN` outside dev aborts start; the reconciliation failure reason is redacted and cut; UM-O6's CSV neutralises formula injection.
- **Release workflow.** The deploy gate no longer runs for pre-release tags; Helm deploys by digest and the digest check fails unless all three workloads run the signed digest; `--timeout` is 20 m (the migrate deadline is 15 m); the health gate fails on an empty result and checks availability, and any failure after the upgrade rolls back; the kubeconfig goes through `env:`; the Trivy DB cache refreshes; images are pushed under a `scan-<sha>` tag and the release, `main` and `latest` tags are applied only after the Trivy scan passes; every Action is pinned to a commit SHA.
- **Chart.** A staging or prod render fails without `gateway.operator.jwt.issuer` and `jwksURI` (operator routes must be JWT-protected at the gateway) and with the dev-only `ENTITLEMENTS_SERVICE_TOKEN`; api `terminationGracePeriodSeconds` 75 (the drain is up to 45 s); `GOMEMLIMIT` at 80 % of the memory limit; a hostname topology spread; a `startupProbe`; new alerts `UsageMeteringCronJobFailed`, `UsageMeteringCronJobStale`, `UsageMeteringReplicasUnavailable`; runbooks `jobs-and-workers.md` and `backup-restore.md`.

**Reviewed and left as is:** the idempotency `Save` is already `ON CONFLICT DO NOTHING` (two concurrent requests with one key run the work twice but the deterministic ids bound it); an empty envelope `tenant_id` is still accepted (the AI team's contract sets it, and making it required needs their confirmation); a close that fails on an inconsistent ENT-I1 read (`Bal > V`) still blocks that tenant until the read is fixed (alerted); `GO_PRIVATE_TOKEN` is still written to `~/.git-credentials` on the ephemeral runner; the production environment's required reviewers are a GitHub setting.

### Added (2026-12-02 — the AI team's forwarder message is a test fixture, #12)

- **`TestForwarderMessage_IsAccepted`** runs the message captured from the AI team's raw-delivery queue (`internal/adapter/inbound/feed/testdata/forwarder_message.json`) through `events.Envelope` parsing, `DecodeEnvelope`, the ingest policy and the batch handler, and checks the envelope id is a UUID. It confirms the top-level `correlation_id` (a known platform-events envelope field) and `usage_reported` in `data` are accepted.
- **Reply recorded** in `docs/contract-findings/2026-12-02-ai-team-envelope-reply.md`: what it settles (envelope, UUID v7 id, `EventType` attribute, tenant match) and what stays untested (their `eventcommon` tracks platform-events v2.2.1 while we consume v2.4.0; nothing has run on a real queue or against real SNS).

### Changed (2026-12-02 — docs: README, ARCHITECTURE, CONTRIBUTING, `.claude`, CHANGELOG)

- **README rewritten in detail** (mental model, every route, errors, local development and event testing, environment variables, integrations, deployment, cross-service dependencies), and the local floci topology follows the feed contract: the upstream topic is `gateway-events` and the `gateway-usage-q` subscription filters `EventType = ModelCallCompleted` with raw delivery (`scripts/init-floci.sh`; not run against floci, port 4571 was in use).
- **Docs aligned** with the platform-library, events, Problem Details and observability changes: new `ARCHITECTURE.md`, README, CONTRIBUTING, `.claude/CLAUDE.md` and the review agents, `api/asyncapi.yaml` (the feed is an envelope), and LLD change B-76 in `docs/lld/rev-0.6-pending.md`. The approved LLD is unchanged, as the project rule requires.
- **`ARCHITECTURE.md` is a detailed architecture document** (layer model, package dependency graph, request flow, the usage-feed hot path, the outbox, the limit path, close and settlement, data model, RLS, concurrency, observability, failure domains, invariants, deployment, testing, a consumer checklist and a threat model, with nine mermaid diagrams).
- **This changelog is restructured** into dated, newest-first sections with a list of open go-live dependencies; the phase entries are kept with their PRs.

### Changed (2026-12-02 — Enterprise Platform Observability Standard in CI, #10, LLD B-75)

- **Enterprise Platform Observability Standard, enforced in CI.** `TestScrapeComplies` validates a live scrape (every metric this service emits) with `obsregistry.Validate`; it found four metrics whose `outcome` and `route` labels clashed with the central label vocabulary, so they are renamed: `result` (was `outcome`) on `entitlements_requests_total`, `render_applies_total`, `ceiling_reads_total` and `addon_settlements_total`, and `contract` (was `route`) on `entitlements_requests_total` (values unchanged; alerts, runbook and inventory updated; LLD change B-75; never deployed, so no parallel period). `make metrics-lint` now also runs `metricslint refs -deny-deprecated` over `deploy/` and the runbooks, and the naming check reads the gincommon constructors (it matched nothing before and passed vacuously).
- **Inventory and allow-list:** `docs/observability/metric-registry.md` is regenerated, and `scripts/check-metrics.sh`'s label allow-list now names `result` and `contract` (and no longer `outcome` or `route`).

### Changed (2026-12-02 — RFC 9457 Problem Details through platform-gincommon, #9, LLD B-74)

- **RFC 9457 Problem Details, wholly through platform-gincommon** (no service-specific error model existed; the service already used `problem.MustType` and `AbortWithProblem`). All problem types now live in `internal/adapter/inbound/http/problems.go`; the error catalog is `docs/errors.md`. **Breaking for API consumers:** (1) validation failures use the platform's `platform/validation-failed` type (was `usage/validation-failed`), keep `errorCode` `VALIDATION_FAILED`, and list `validationErrors[{field, message}]` instead of one free-text `detail`; (2) a body over 16 KiB is `413`, not `400`; (3) a failing `/readyz` returns a problem (`503`, `SERVICE_UNAVAILABLE`, `detail` `readiness check failed: <name>`) instead of `{"status":"unhealthy","check":…}`; (4) a missing docs token on `/swagger` returns `401` with a problem body. Request bodies are decoded by `gincommon.ShouldBindJSON` (an empty, malformed or mistyped body is a field-level validation error). Every other business code is unchanged.
- **Tests:** `problem_test.go` checks the content type, status, type, title, code and `traceId` on 404 (`ROUTE_NOT_FOUND`), 405, 401, 400 with field-level `validationErrors`, 413, a panic (a generic 500 with no leaked text), `TENANT_MISMATCH` and a preserved business code (`REASON_REQUIRED`); the two outdated oversize-body assertions now expect `413`.
- **Docs:** `docs/errors.md` is the error catalog (service and platform codes, type URIs).

### Changed (2026-12-02 — the usage feed through platform-events v2.4.0, #9, LLD B-73)

- **Events, outbox and dedup go through platform-events only; platform-events v2.3.0 → v2.4.0** (the release built for our request, `docs/contract-findings/2026-12-02-platform-events-requests.md`). The usage feed is an `events.NewSQSBatchConsumer` handler with the envelope ids claimed by `inbox.Store.ProcessBatch`, so our own SQS receive loop, delete batches and queue-attribute reads are gone; the feed body must now be a platform envelope with a UUID id (LLD change B-73). The close job's drained check uses `QueueInspector.Stats`, `/readyz` uses `QueueInspector.Health`, and produced events are framed by `events.GlueCodec`. Only `cmd/server/main.go` imports the SQS SDK now (the guard script, hook and arch-lint no longer exempt the feed). New `port.BatchInbox` and a Postgres test for it.
- **The feed's contract narrows:** the body must be a platform envelope with a UUID `id` (bare records, arrays and an envelope nested in `data` are dead-lettered; `data` may be a record, `{"records":[…]}` or an array). `port.BatchInbox` and `InvalidEventIDsError` are new; a deadlock or serialization failure re-runs the batch up to 3 times; the poll observer, never idleness, records "drained" (UM-I2 `INGEST_BEHIND` reads it). Lint, arch-lint, the events-bypass script and the guard hook no longer exempt the feed from the SQS-SDK rule; `inbound_feed` may no longer import the AWS SDK.
- **Tests:** the feed tests are rewritten for the batch handler (batch and rejects, a duplicate envelope, a failed batch retried, an invalid id dead-lettered, a future record, the poll observer); `TestInbox_BatchOnce` covers `ProcessBatchOnce` on a real Postgres (duplicates, a repeat within one call, a failed batch leaving no claim, a non-UUID id).
- **Hand-off:** `docs/contract-findings/2026-12-02-handoff-to-ai-team-usage-feed-envelope.md` tells the AI team what the consumer now needs.

### Changed (2026-12-02 — platform libraries are the only route, #9, LLD B-72 and B-76)

- **Logs, metrics and traces go through platform-gincommon only.** Metric variables use gincommon's types, and the Pushgateway push reads `gincommon.MetricsGatherer()` (the registry `/metrics` serves). `cmd/jobs` initialises tracing (flushed at exit). Both Postgres pools set pgcommon's `Tracer` to `gincommon.NewSpanTracer`, so query spans share the HTTP spans' provider. A lint rule (`forbidigo`) rejects `log/slog`, the standard `log` printers, `prometheus` registration and the OpenTelemetry tracer API outside gincommon. The Pushgateway client is the one direct `client_golang` use (gincommon has no push).
- **Database access goes through pgcommon only.** Already true in code (pools, transactions and retries, error classification, migrations, env defaults); a `forbidigo` rule now also rejects direct `pgx`/`pgxpool`/`pgconn` connect or config parse, `*pgconn.PgError` outside tests, the `stdlib` bridge and raw `Acquire`. The one `pgconn` use left is `*pgconn.ConnectError` in `markUnavailable`, which pgcommon has no helper for.
- **Migration DSN renamed `DATABASE_MIGRATE_URL` → `MIGRATION_DATABASE_URL`** (the platform and sibling-service name; LLD change B-72). Read through `pgcommon.MigrationDSNFromEnv`, but an unset value stays an error instead of falling back to the app DSN. The Helm migrate Secret key is renamed with it. A `TODO(pgcommon)` marks the `pgconn.ConnectError` check for `pgcommon.IsConnectError()`.
- **platform-pgcommon v2.0.2 → v2.1.0, platform-gincommon v2.7.0 → v2.8.0**, adopting what we asked for: `pgcommon.IsUnavailable` replaces our `pgconn.ConnectError` and `net.Error` checks (the `TODO(pgcommon)` is resolved); `MigrationDSNFromEnvStrict` replaces our own `MIGRATION_DATABASE_URL` reader (never the app DSN); `ConfigFromEnvWith` reads the system pool's `DATABASE_SYSTEM_URL` and its statement timeout (`PG_STATEMENT_TIMEOUT`, or `PG_JOB_STATEMENT_TIMEOUT` for jobs), so `postgres.StatementTimeout` is gone and `syspool.New` takes the timeout variable name and default. The stores use `pgcommon.Tx`, `Rows`, `TxOptions` and `ErrNoRows`: no production file imports `pgx` or `pgconn` any more, and a lint rule keeps it so. `leader.go` returns `errors.Join` of the health-check and lead errors (newer errcheck).
- **Guard rails:** `forbidigo` rejects `slog`, the standard `log` printers, `prometheus` registration, the OpenTelemetry tracer API, direct pgx/pgconn connect and parse, `*pgconn.PgError` (tests excepted), the `stdlib` bridge, raw `Acquire`, and the pgx types (`pgcommon.Tx`, `Rows`, `TxOptions` and `ErrNoRows` are used instead). `leader.go` returns `errors.Join` of the health-check and lead errors (newer errcheck).

### Added (2026-12-02 — cross-team contract findings, #9)

- **AI team:** the reply to their usage-feed schema and `backend` note (`…-ai-team-usage-feed-reply.md`), their review of it (`…-usage-feed-review-reply.md`, recorded with the Gateway traffic metric `gen_ai_server_request_duration_seconds` named in `values.yaml` and the feed-silent runbook), and the envelope hand-off.
- **Platform-events:** the request for a batch consumer, a poll observer, queue statistics and a Glue encoder (`…-platform-events-requests.md`), answered by v2.4.0.
- **LLD rev 0.6 pending list:** B-70 to B-76 (the AWS topology, the feed, the migration DSN, platform-events, Problem Details, the label vocabulary, the platform libraries).

### Security

- OpenTelemetry `v1.46.0` → `v1.47.0` (otel, sdk, trace, metric, otlptrace; GO-2026-6974, GO-2026-6975, reachable per govulncheck).

### Added (2026-12-01 — P8 deploy and observability, #8)

- **Full Helm chart** (LLD §13):
  - **Workloads:** `api`, `ingest` and `worker` Deployments from one template, with `maxUnavailable: 0`, zone spread and §13.2 resources. Seven CronJobs (UTC, `Forbid`, `backoffLimit: 0`) and the `migrate` hook. Every pod runs as ServiceAccount `commercial-usage-metering` with the fixed name label, told apart by `component` (`api`, `ingest`, `worker`, `jobs`, `migrate`).
  - **Scaling:** api HPA 2–4 on CPU. ingest HPA 2–6 on `ingest_lag_seconds` through prometheus-adapter, or a KEDA ScaledObject (`ingest.autoscaling.mode`, B-65). PDBs `minAvailable: 1`.
  - **Istio:** native sidecars on every pod but the migrate hook, so CronJob pods exit (B-64). PeerAuthentication STRICT; the metrics port alone is PERMISSIVE for a plaintext scrape.
  - `kubeVersion` is now `>=1.30.0-0`.
- **Secrets** (§10.5, B-66): two ExternalSecrets from OpenBao. Each process reads only its own keys (the dev-only Entitlements token only where Entitlements is called); `MIGRATION_DATABASE_URL` is in the migrate hook's own Secret.
- **Policies** (§10.2, B-67):
  - The AuthorizationPolicy admits exactly the table: the gateway on `/api/v1/tenants/*` and `/api/v1/operator/*`; Entitlements on `/api/v1/internal/*`; Billing on `GET /api/v1/internal/tenants/{*}/usage`; metrics and probes. ingest and the worker take metrics and probes only.
  - One NetworkPolicy per workload with least-privilege egress. Only the api reaches an IAM service (Audit Log, USG-INV-11).
- **Gateway:** HTTPRoutes for UM-T1 and UM-O1 to UM-O7 (anchored path and method per route). SecurityPolicies: CORS on the tenant route, and the `platform` JWT provider on the operator route once configured.
- **Render guards:** staging and prod fail to render when any of these holds:
  - the mesh, a policy or the NetworkPolicy is off;
  - the IRSA role is missing or uses the placeholder account;
  - `networkPolicy.postgresCIDRs` is empty;
  - the production finance bucket is set outside prod.
- **Observability** (§11, B-68):
  - ServiceMonitor for the three processes.
  - PrometheusRule with every §11.3 alert, scoped to `service="commercial-usage-metering"`, each with its runbook (a test requires one per alert). `UsageMeteringFeedSilent` waits for the AI team's Gateway metric (`prometheusRule.gatewayTrafficExpr`).
  - New worker gauges `addon_settlements_failed` and `addon_settlement_pending_max_age_seconds`.
  - CronJobs push their metrics to `PUSHGATEWAY_URL` at the end of each run.
  - `docs/observability/metric-registry.md` is generated (`make metrics-registry`) and checked in CI.
- **Runbooks** (§20, B-69): `docs/runbooks/`, one per alert, with the on-call escalation table. Adds `partition-missing`.
- **IRSA:** `deploy/iam/policy.json` and README (SNS, SQS, DLQs, Glue, S3 `GetObject` on the reconciliation bucket).
- **CI and release:**
  - `helm-check` renders all four overlays with `test/helm/testdata/values-pipeline.yaml` and runs promtool on the rules; CI installs promtool.
  - `make helm-access-check` adds the CD-19 access matrix and chart contract tests.
  - The release deploys with the account values from environment variables instead of `existingSecret`, and waits on all three rollouts.
- **Fixed:** the metric-naming lint matched `ServiceName:` in a test file.
- **Fixed:** the api and ingest now initialise platform-events' metrics (`events.InitMetrics`); without it `platform_dlq_depth` and `platform_outbox_pending_events` were never recorded. The api samples queue depth (`SQS_QUEUE_DEPTH_INTERVAL=60s`).
- **Before the first deployment:**
  - the go-live gates (LLD §13.4);
  - D-H2 and the gateway proxy identity (Platform edge);
  - the OpenBao paths `commercial/<env>/usage-metering` and `…-migrate`;
  - **still not built** (promised for P8 in the P3 entry): Glue registration of the `usage-events` schemas in CI and the `gateway-usage-q` subscription with raw delivery (`deploy/messaging`). Both are needed before a staging deploy; tracked as B-70.

### Added (2026-12-01 — P7 reconciliation, trial-usage report, partitions, pruning, #8)

- **UM-O2** `POST /api/v1/operator/usage/reconciliation-runs` and **UM-O3** `GET …/reconciliation-runs/:run_id` (§8.11), sysPool, nil-UUID operator routes.
  - UM-O2 needs `reason`; `provider` `bedrock`, `source_kind` `cur` or `manual`, `month` ended, `source_ref` `s3://<RECON_SOURCE_BUCKET>/<key>` (B-55). `202 {run_id}`; the run executes in the api process within `RECON_RUN_TIMEOUT`.
  - The run parses the CUR CSV (`RECON_CSV_COLUMNS`, default the layout Finance approved; B-55), maps model ids through `PROVIDER_MODEL_MAP` (exact key, else the longest `prefix*` suffix wildcard; an unmapped id is an `unmapped_model` finding, over threshold), sums the month's `usage_events` by backend and day (statement timeout raised to `RECON_RUN_TIMEOUT`), and writes totals, findings (`RECON_DELTA_PCT` 2 % or `RECON_DELTA_TOKENS` 1,000,000) and the AL-5 entry (`reconciliation.completed`; system actor, no operator id in metadata) in one transaction.
  - A failure (or a panic) marks the run `failed` with `last_error` (UM-O3 `error`) and writes `reconciliation.failed`; it can be started again with the same source under the same `run_id` (B-57). So can a run still `running` after twice `RECON_RUN_TIMEOUT` (a pod restart interrupted it); at api start such runs are marked failed. Otherwise `409 RUN_EXISTS`.
  - S3 through `aws-sdk-go-v2/service/s3` (`internal/adapter/outbound/s3source`); `AWS_ENDPOINT_URL` switches to path-style for floci.
- **UM-O6** `GET /api/v1/operator/usage/reports/trial-usage?month=` (§8.13): JSON, or CSV with `Accept: text/csv`; `404 REPORT_NOT_FOUND` (B-59).
- **`cmd/jobs`** new jobs:
  - **`trial-usage-report`** builds the previous month once: one row per trial tenant and the four P-4A metrics (add-on exhaustion over all trial tenants, as HLD P-4A says); skipped while any period of the month is open (`not_closed`, B-61). The report and its AL-5 entry commit together.
  - **`partition-maintenance`** creates partitions for this month and the next three, drops those past `RAW_USAGE_RETENTION_MONTHS` (13, minimum 4) under a 5 s `lock_timeout`, and logs rows in `usage_events_default` (B-56).
  - **`outbox-prune`** (8 days) and **`processed-events-prune`** (14 days, the three consumer queues; also `idempotency_records` past 24 h, B-60).
- **Migration `000005`:** `usage_drop_event_partitions(date)` (SECURITY DEFINER, `usage_system` only, refuses a cut-off later than three months ago), `reconciliation_runs.last_error`, `period_totals.late_tokens` and `trial_profile`, `tenant_metering.last_trial_profile`.
- **Fixed (close, P5):** the trial part of a converted tenant closes as trial, with its profile, though the post-conversion ENT-I1 read has cleared the tenant's flags; `UsagePeriodClosed.is_trial` follows (B-63). A re-close keeps the late tokens of the last revision once the month's raw rows are dropped (B-62).
- **Metrics** (B-58): `reconciliation_delta_tokens{provider}` and `reconciliation_over_threshold_findings{provider}` (api gauges, set on the replica that ran the run), `partition_default_rows` (worker gauge).
- **Config:** `RECON_SOURCE_BUCKET`, `RECON_CSV_COLUMNS`, `PROVIDER_MODEL_MAP`, `RECON_DELTA_PCT`, `RECON_DELTA_TOKENS`, `RECON_RUN_TIMEOUT`, `RAW_USAGE_RETENTION_MONTHS` (`.env-example`).
- **Swagger** regenerated (UM-O2, UM-O3, UM-O6).
- **Not in P7:** the CUR columns await Finance (UM-OQ-13). CronJob manifests, alert rules and policies for the new routes come with P8. Rows in the default partition are not moved automatically (B-56).

### Added (2026-12-01 — P6 tenant, internal and operator APIs; AL-5, #8)

- **UM-T1** `GET /api/v1/tenants/:id/usage` and **UM-I1** `GET /api/v1/internal/tenants/:id/usage` (§5.4): the open period's usage, limit (V + Sc), remaining, plan quota and add-on split, status (`QUOTA_WARNING_PCT`), activation per target and ingest freshness.
  - UM-T1 needs `tenant_owner` or `tenant_admin` in `x-tenant-roles` (membership) and `x-tenant-id == :id`. UM-I1 admits the principals in `INTERNAL_READ_PRINCIPALS` (default Entitlements and Billing), from the last `X-Forwarded-Client-Cert` element.
  - Both read on the app pool with the path tenant bound. `404 TENANT_NOT_METERED` when the tenant has no open period or no ENT-I1 read yet (B-53). `addon.balance_remaining` is C − A (§8.5).
  - Every new route, and UM-I2, answers `503 DB_UNAVAILABLE` on a lost database connection (§5.5), 500 otherwise.
- **Operator routes** (§5.3, §10.4). Every one re-checks `platform_operator` and `x-user-id` before any database access; tenant routes need `x-tenant-id == :id`, the others the nil UUID.
  - **UM-O1** `GET …/operator/tenants/:id/usage?month=YYYY-MM`: per period, counters and every closed revision with its limits; settlements, corrections and sync state (B-51). `400 INVALID_MONTH`, `404 PERIOD_NOT_FOUND`.
  - **UM-O4** `POST …/usage/corrections` (§8.12): `Idempotency-Key`, `reason` required. One transaction under the tenant lock inserts the correction, re-closes a closed period (revision + 1, `UsagePeriodClosed`, a `late_reclose` settlement if add-on use rises, reported after commit) and enqueues `commercial.usage.corrected`. A period not closed applies it at its close (B-46). `201 {correction_id, applied_revision}`; `400 CORRECTION_BELOW_ZERO`, `REASON_REQUIRED`, `INVALID_MONTH`, `VALIDATION_FAILED`; `404 PERIOD_NOT_FOUND`; `409 IDEMPOTENCY_KEY_REUSED` (also for the same `correction_id` with a different correction after 24 h). A duplicate answers as the first request, before the below-zero check.
  - **UM-O5** `POST …/usage/limit-sync`: `Idempotency-Key`, `reason` required. Records a sync request for the worker; `202 {desired_version}` (B-47).
  - **UM-O7** `GET /api/v1/operator/usage/sync-drift?limit=`: targets whose acknowledged version lags, worst first, on the sysPool.
  - UM-O4 and UM-O5 replay their stored response for 24 h under a tenant-scoped key; `409 IDEMPOTENCY_KEY_REUSED`.
- **AL-5 through platform-audit v0.1.2** (§10.6), outbox mode:
  - `commercial.usage.corrected` (actor the operator, target `{usage_correction, <id>}`) in UM-O4's transaction.
  - `commercial.cross_tenant_job.ran` (actor `CommercialSystemActor()`, `platform_tenant`) once per run of `period-close`, `period-close-catchup` and `late-usage-reclose` (also a run that aborts early; a failed enqueue fails the job), and once per resync run that requested a re-read (B-48, B-49).
  - The api runs the drainer on the sysPool. `AUDIT_LOG_BASE_URL` unset: delivery off, entries wait. `AUDIT_SOURCE_SERVICE` and `AUDIT_CALLER_DOMAIN` default to `commercial-usage-metering` and `commercial`. Startup checks enqueue access in api, worker and jobs.
- **Domain and ports:** `BuildUsageView`, `CorrectionID` (UUID v5), `AuditEntry`; `port.QueryStore`, `port.AuditEnqueuer`; `CloseService.RecloseInTx`. `api_requests_total` at close includes API corrections.
- **Re-close window:** a snapshot counts only late records ingested before `period_end + LATE_RECORD_REVISION_WINDOW` (`CloseStore.LateWindow`), so an operator correction to an old period does not fold in late records left to reconciliation (B-46).
- **Swagger** regenerated (the six P6 routes; seven with UM-I2).
- **Not in P6:** UM-O2, UM-O3 (reconciliation) and UM-O6 (trial-usage report) come with P7. The UM-T1 Valkey cache (§6) is not built (B-50). AuthorizationPolicy and NetworkPolicy for the new routes come in P8.

### Added (2026-12-01 — P5 period close, add-on settlements, UM-I2, #8)

- **`cmd/jobs --job=<name>`** (CronJobs, sysPool, `PG_JOB_STATEMENT_TIMEOUT`; `make run-job JOB=…`). Each job exits non-zero when any tenant failed.
  - **`period-close`** (§8.6):
    - Marks ended open periods `closing` with the run id.
    - Takes the final API sample (§8.2 step 4).
    - Waits for `gateway-usage-q` to drain, from `PERIOD_CLOSE_INGEST_GRACE` after the boundary for at most `PERIOD_CLOSE_MAX_WAIT`, and records `ingest_complete`.
    - Refreshes an ENT-I1 read older than `CLOSE_ENT_MAX_AGE`, retrying for up to `CLOSE_ENT_WAIT` (B-40).
  - **Per-tenant close:** one transaction under the tenant advisory lock (§9.1), with the period and its counters locked.
    - Inside it: `period_totals` revision 1, a `pending` settlement when N > 0, `UsagePeriodClosed`, and `closed`. Exceeded counters are armed for the `window_reset` restore.
    - Runs `CLOSE_CONCURRENCY` tenants at a time.
    - Afterwards ENT-I3 is called for every pending settlement, then every tenant gets a sync request, so the worker renders the new month and emits the restores (§8.6 steps 4–6).
  - **`period-close-catchup`:** closes periods overdue by `PERIOD_OVERDUE_AFTER` and retries pending settlements with their stored `request_id` (USG-INV-8).
  - **`late-usage-reclose`** (§9.4): writes revision + 1 for every closed period inside `LATE_RECORD_REVISION_WINDOW` whose total (used + late + corrections) differs from its latest revision. It adds a `late_reclose` settlement for the rise of `addon_consumed`, and a `UsagePeriodClosed` with the new revision. Late records outside the window are counted in `late_records_total{beyond_window="true"}`.
- **Settlements** (§4.2.6, §18.1.2): a `pending` row is written before the call. A non-retryable 4xx makes it `failed`; anything else stays pending and is retried.
- **UM-I2** `POST /api/v1/internal/tenants/:id/usage/addon-settlements` (§5.4, §8.7), on the app pool with the path tenant bound for RLS:
  - **Admission:** only `SETTLEMENT_CALLER_PRINCIPAL`, taken from the last `X-Forwarded-Client-Cert` element.
  - **Idempotency:** `Idempotency-Key` with a 24-hour replay of a `200` (`idempotency_records`), and `409 IDEMPOTENCY_KEY_REUSED`.
  - **Errors:** `503 INGEST_BEHIND` above `SETTLEMENT_MAX_INGEST_LAG`, `404 TENANT_NOT_METERED`, `503 ENTITLEMENTS_UNAVAILABLE`, `503 SETTLEMENT_DISABLED` while `FEATURE_ADDON_DRAWDOWN` is off (B-33, the default), `403 CALLER_NOT_ADMITTED`, `400 VALIDATION_FAILED`. Swagger regenerated.
  - **Settling:** an earlier pending settlement is reported first. N is computed under the tenant lock, and ENT-I3 is called before answering.
- **Domain:** `ComputeClose` (§8.5 at close and re-close) and the `UsagePeriodClosed` payload (§7.2.4).
- **Schema:** `000004_close_inputs` adds `tenant_metering.entitlements_read_at` and `ingest_progress`. Ingest records its lag per consumer, throttled to every 5 s, and reports 0 lag on an empty receive.
- **Restores:** a `window_reset` restore, for a month rollover as for a conversion, waits for evidence from after the reset.
- **Metrics:**
  - **Worker:** `periods_overdue`.
  - **Jobs:** `period_close_duration_seconds`, `addon_settlements_total{kind,outcome}` and `addon_tokens_reported_total{kind}`. How CronJob metrics reach Prometheus is decided in P8.
- **Not in P5:**
  - AL-5 `commercial.cross_tenant_job.ran` (§8.6 step 7) comes in P6.
  - The CronJob manifests come in P8.
  - `UsagePeriodClosed` stays off in a shared environment until Audit Log confirms the `usage-audit-q` filter there (D-33).
- **`periods_overdue`** follows `PERIOD_OVERDUE_AFTER` (the worker reads it too).
- **Review fixes:**
  - UM-I2 answers `INGEST_BEHIND` while an ended period is not closed, so a pack is never expired before its tokens are reported (B-42).
  - Failed settlements stay in `S`, so they are never reported twice (B-44).
  - ENT-I3 gets its own 12 s timeout (`ENTITLEMENTS_DRAWDOWN_TIMEOUT`, B-41).
  - A month-rollover API restore no longer waits for an ingress ack that never comes (B-37).
  - A re-close keeps the period's limits (B-45).
  - Unknown limits are `{}`, not unlimited `null` (B-43).
  - The ENT-I1 refresh wait is shared per run (B-40).
  - Beyond-window late records are counted once.
- **Departures from the LLD:** `docs/lld/rev-0.6-pending.md` B-31 to B-45.

### Added (2026-12-01 — P4 Entitlements events, limit path, ceiling read-back, API sampling, lifecycle, #8)

- **Consumers in the api process** (`internal/adapter/inbound/consumer`; LLD §3, §7.3.2, §7.3.3):
  - Queues: `entitlement-usage-q`, `tenant-usage-q` and `membership-usage-q`, on platform-events with Glue decoding.
  - Each event runs once through an inbox per queue (`port.Inbox`, on the sysPool).
  - Messages that can never be applied go to the DLQ at once. Other failures are retried and forwarded at `SQS_MAX_RECEIVE_COUNT`.
  - Event types this service doesn't act on are acknowledged.
  - The queue URLs are required outside dev.
  - **`TenantEntitlementsChanged`:** requests a sync unless `entitlement_version` is already at the event's version. Both the as-built `tenant_entitlements_changed` type and the LLD's name are accepted.
  - **Lifecycle:** applied last-writer-wins on the envelope time, and `offboarded` is terminal. `reason` and `export_s3_key` are never read. Billing's `TenantReactivated` is skipped.
- **Worker** (`cmd/worker`, `make run-worker`): one active replica, elected through a transaction-scoped advisory lock (PgBouncer-safe). Readiness does not depend on holding the lease (§11.6). Its loop:
  - **ENT-I1 sync** (§8.4 steps 1–3):
    - Re-reads the effective set, discarding a lower version (TM-1, USG-INV-7).
    - Stores the read and builds the desired state per target: `gateway_tokens` = V + Sc, `gateway_model_tier`, and `ingress_api` = rps and budget.
    - Re-evaluates the open counters against the new limits (§8.3). A raised limit makes an exceeded counter restorable.
    - `404 NOT_FOUND` clears the request and renders nothing. Unavailable, rejected and invalid reads keep the request, with backoff from 1 s to 30 s.
    - ENT-I1 reads are spaced at `RESYNC_RPS`. A full resync runs every `RESYNC_INTERVAL`.
  - **Render** (§8.4 steps 4–5, §18.2), behind `FEATURE_LIMIT_RENDER` (default off):
    - Applies batches of at most `RENDER_BATCH_MAX` to the ingress configuration API (`ratelimitconfig`, the contract Platform edge agreed), with the apply id as `Idempotency-Key`.
    - Polls the revision until `active_everywhere`, or until `RENDER_ACK_TIMEOUT`.
    - Acknowledges only rows still holding the hash that was sent. Failures count attempts, with backoff from 2 s to 60 s.
    - The Gateway allow-list has no configuration API yet (UM-OQ-11). Its rows stay pending and the drift is reported.
  - **Token-ceiling read-back** (§8.4.1, ENT-D13):
    - Read-only MGET of `quota:tenant:{id}:llm_token_quota_monthly` in chunks of 500, on the rate-limit Valkey. The `valkey` package's client has no write method (USG-INV-12).
    - A match acknowledges the row. `lower`, `higher` and `missing` set `mismatch_since`; nothing is ever written.
    - Runs after each sync, and every `CEILING_CHECK_INTERVAL` for unmatched rows. Frozen and inactive tenants are not checked.
    - Without `APICOUNT_VALKEY_URL` (the read-only credential is not issued yet), it reports `ceiling_reads_total{outcome="error"}` and raises no mismatch.
  - **Restores** (§8.4 step 6, USG-INV-5):
    - `TenantQuotaRestored` is sent once the target acknowledged and the value admits the tenant. For tokens, that means the ceiling read back is above `used`. A `higher` ceiling admits.
    - The restore is logged in `quota_event_log` and enqueued in one transaction.
    - Held while `FEATURE_LIMIT_RENDER` is off (§12) and for frozen tenants.
  - **API sampling** (§8.2): every `API_COUNT_SAMPLE_INTERVAL`, for active tenants with a finite budget. Takes `max(previous, sample)` and evaluates it. A failed read is skipped.
  - **Removal:** offboarded and purged tenants are removed from the rendered targets (`LimitRenderer.Remove`, behind the flag), and their read-back rows are dropped (§8.9, §15.2).
- **Lifecycle** (§8.8, §8.9, §15.2):
  - **Conversion:** `converted_at` is the `TenantConverted` envelope time. With `FEATURE_CONVERSION_RESET=true` (the default), the calendar-month period ends at that moment and moves to `closing` for P5's close job. A `conversion_split` period opens, and exceeded counters become restorable with `window_reset`, sent with `detail: "conversion"`.
  - **Suspension and reactivation:** suspension freezes the tenant's rows; operator reactivation unfreezes them and requests a sync.
  - **Offboarding** stops rendering.
  - **Purge:** one transaction, with a tombstone. Financial records are kept.
- **Schema:** `000003_sync_requests` adds `tenant_metering.sync_requested_at`.
- **Metrics (§11.2):**
  - New: `limit_render_latency_seconds`, `limit_version_drift`, `render_applies_total`, `ceiling_mismatch`, `ceiling_missing_max_age_seconds`, `ceiling_reads_total`, `restores_held` and `api_sample_failures_total`.
  - `ingest_records_total{source="api_sample"}`.
- **Alerts:** the PrometheusRule carries `UsageMeteringTokenCeilingMismatch` (`lower` SEV-2, `higher` SEV-3, after `CEILING_MISMATCH_GRACE`) and `UsageMeteringTokenCeilingMissing` (missing for more than 5 min, or more than 10 tenants). The rest of §11.3 comes with P8.
- **Event contract:** `api/asyncapi.yaml` adds the consumed channels `entitlementUsage`, `tenantUsage` and `membershipUsage`, with open copies of the producers' payloads.
- **Fixed:** late usage in the trial part of a converted month re-evaluated its counter as exceeded and cleared its `window_reset` restore. The restore belongs to the new window and now survives (domain `EvaluateAt`).
- **Tooling:** `make ci` now runs `coverage-gate`, the 95 % gate `validate-test.yml` enforces. It was missing before, so P3 was committed at 89.1 %. P4 adds the missing tests (95.3 %).
- **Departures from the LLD:** listed in `docs/lld/rev-0.6-pending.md`, B-15 to B-27 (revision proposed).

### Added (2026-12-01 — P3 usage-feed ingest, quota events, outbox, #8)

- **Ingest process** (`cmd/ingest`, `make run-ingest`, LLD §8.1): consumes `gateway-usage-q` in batches of up to 10 on the sysPool, one transaction per batch, and deletes messages only after the commit.
  - Dedupes on `(month, call_id)` (UE-1). Counts tokens into `usage_counters` and evaluates §8.3 in the same transaction.
  - Only a `closed` period makes a record late (§8.1 step 3, §9.4). A `closing` period still counts, so records in flight during the close watermark reach `used_tenant`.
  - **DLQ reasons:** `decode`, `content` (USG-INV-10), `future_time_clamp` (timestamp more than `MAX_FUTURE_SKEW` ahead), `payer_missing` (with `INGEST_REQUIRE_PAYER=true`) and `invalid`.
    - `invalid` includes a `call_id` that is not UUID v4, and a token value above 10¹² per call. The cap keeps the counters from overflowing.
    - Content fields are looked for at any depth, wrappers and envelopes included.
  - **Decoder formats:** a single record, `{"records":[…]}`, an array, or a platform-events envelope whose `data` is plain JSON or Glue-framed (HLD §9.3). An envelope's `tenant_id` must match each record's.
  - Refuses to start without a `RedrivePolicy` on the queue. Periods are resolved in tenant order, so concurrent batches lock `usage_periods` in the same order (§9.1).
  - Opens the monthly period on first use. An ended open period moves to `closing`, which P5's close job claims.
  - **Env:** `GATEWAY_USAGE_QUEUE_URL` and `DATABASE_SYSTEM_URL` are required. Optional: `INGEST_WORKERS`, `MAX_FUTURE_SKEW`, `INGEST_REQUIRE_PAYER`, `TASK_CLASS_MAP` and `QUOTA_WARNING_PCT`; a value outside 1..99 falls back to 80, as the evaluation does. Also `FEATURE_QUOTA_EVENTS`.
- **Quota events** `TenantQuotaWarning` and `TenantQuotaExceeded`, enqueued only for rows inserted into `quota_event_log` (USG-EVT-1).
- **Outbox** (`internal/adapter/outbound/eventbus`):
  - Enqueue: `outbox.EnqueueOrdered`, keyed by tenant, with `specversion` `"1"`. Payloads are validated against the schemas before enqueue.
  - Publish: the api process runs the outbox runner on the sysPool. It publishes to SNS `usage-events` with a Glue codec (registry `usage-events`, schema name = event type).
  - Config: `SNS_TOPIC_USAGE_EVENTS_ARN` and `GLUE_REGISTRY` are required outside dev. The chart sets `GLUE_REGISTRY`, and the topic ARN comes from `existingSecret`. The api now needs `DATABASE_SYSTEM_URL` too, which adds a `postgres_system` readiness check.
- **Event contract:** `api/asyncapi.yaml`, with consumers listed as `x-subscribers`, is served at `GET /asyncapi` (§7.5). The schemas in `eventbus/schemas/` are generated by schema-gov (`make extract-schemas`), and floci registers them locally. `TenantQuotaRestored` requires `limit` and `period_start` (HLD §9.4).
- **Departures from the LLD (revision proposed):**
  - **Feed consumer:** the feed has its own SQS batch consumer rather than platform-events' consumer, because its format is open (UM-OQ-12) and §8.1 needs one transaction per batch. The DLQ still goes through platform-events' DLQ publisher. A failed batch is left to the queue's own redrive (`maxReceiveCount`) instead of `SQS_MAX_RECEIVE_COUNT` (§7.4).
  - **Bad records:** one invalid record sends its whole message to the DLQ, not only that record.
  - **sysPool:** the api's outbox runner uses it, which §3.1 doesn't list.
  - **Ingest moves periods:** ingest moves an ended open period to `closing` (UP-1); §8.6 step 1 gives that to the close job.
  - **Env vars:** `INGEST_WORKERS` is new. `TASK_CLASS_MAP` defaults to empty until the AI team publishes its mapping. The outbox env names are the library's (`OUTBOX_POLL_INTERVAL`, not `…_MS`).
  - **Envelope:** `time` is the enqueue time inside the business transaction, not the commit time (§7.2.1). `user_agent` can end in `/api`.
  - **Metrics:** a record for a purged tenant is dropped and counted as `ingest_rejected_total{reason="purged_tenant"}`. A failed batch (left for redelivery) has no metric of its own.
- **Not yet:** Glue registration in CI and the `gateway-usage-q` subscription with raw delivery (`deploy/messaging`) come in P8. Both are needed before a staging deploy of the api and ingest.

### Added (2026-12-01 — P2 domain and Entitlements client, #7)

- **Domain** (`internal/core/domain`, standard library only):
  - UTC calendar-month and conversion-split periods, and the `open → closing → closed` status rules (UP-2, UP-3).
  - **§8.3 quota evaluation:** 80 % and 100 % crossings emit once; raise, lower and unlimited handling; a raised limit restores silently.
  - **§8.5 add-on accounting:** the ceiling `L = V + Sc`, plus `Base`, `C`, `A`, `N` and `addon_consumed`. The UM-D1 base applies at computation, and nothing reported is ever taken back.
  - **Settlement `request_id`:** UUID v5 over `{tenant}|{period_start}|{kind}|{seq}` in the namespace `NS_USAGE` (§8.6 step 4, USG-INV-8).
  - Effective limits read from ENT-I1, with contract validation (CD-2: `api_rate_limit_rps` never null).
- **Entitlements client** (`internal/adapter/outbound/entitlementsclient`, port `EntitlementsClient`): ENT-I1 and ENT-I3, one attempt per call.
  - **Error classes (§8.4, §18.1):** classified by status and `errorCode`. Only ENT-I1 `404 NOT_FOUND` means an unknown tenant. `ROUTE_NOT_FOUND`, `405` and the other 4xx are client defects and are never retried. `409`, `5xx` and timeouts are retryable with the same request id.
  - **Untrustworthy `201`:** an ENT-I3 `201` that can't be trusted is treated as retryable.
  - **Headers:** `x-tenant-id`, `Idempotency-Key` = `request_id`, `x-correlation-id` when set, and `x-service-token` only when configured (dev, D-4).
  - **Tracing:** OTel client spans named by route, never by path, so no tenant id appears in span names.
- **First metric:** `commercial_usage_metering_entitlements_requests_total{route,outcome}` (§11.2), registered by the api process. Its alert arrives with the PrometheusRule (P8).
- **Metric tooling:** `check-metrics.sh` now uses this service's §11.2 label vocabulary. `metrics-inventory.py` now parses the gincommon constructor style; before this, registry lint silently found nothing.
- **Tests:** the §14.1 quota and add-on rows, including the §8.5 worked example row by row, UM-D1, the shortfall ceiling and trial. The request id is cross-checked against `google/uuid` v5. `httptest` covers every status and `errorCode` class, timeouts, transport failures, contract breaches and headers. A live contract test runs against Entitlements (§18.7; see `.claude/CLAUDE.md`).
- **Review fixes before merge:**
  - **§8.3 evaluation:** an upward crossing always offers the table's events (entering exceeded offers Warning then Exceeded), and the `quota_event_log` key drops duplicates. Callers enqueue only inserted rows. A raise that coincides with a crossing now emits. "Never evaluated" is its own flag, separate from "unlimited".
  - **Schema:** `usage_counters.evaluated` (boolean, default false) is added to 000001, which is not yet on `main`, so the domain's "never evaluated" flag is stored. LLD §4.2.4 lacks it; an LLD revision is proposed.
  - **Client:** a missing `value` key is invalid, not unlimited. ENT-I1 follows §8.4 step 2 exactly: only 5xx and timeouts are retried, and every other 4xx, including 409 and 429, is a defect. ENT-I3 statuses outside 400/401/403/404/405 are alerted and retried rather than failed. Redirects are never followed. A `201` must carry `tokens_consumed` and the same `request_id`. Tenant ids must be UUIDs.
  - **Timestamps:** `DBTime` gives microsecond precision for stored moments and request ids, so a conversion-split id is the same before and after storage.
- **The metric outcome `invalid`** (an ENT-I1 `200` breaking the contract, or an untrustworthy ENT-I3 `201`) is not in the LLD §11.2 outcome list; an LLD revision is proposed.
- **LLD gap, resolved 1 Dec 2026** (Entitlements reply, EC-4: their code set is the contract, `read_only` is never emitted, and `grace_period` and `provisioning` keep full access). The mapping below stands, and `read_only` is still accepted while HLD v0.73 names it. Entitlements' as-built ENT-I1 `state` is `active, trial, grace_period, suspended, offboarded, provisioning`; both LLDs say `active | read_only | suspended`. The interim mapping:
  - `trial` and `provisioning` are active;
  - `grace_period` renders normally (past-due tenants keep access, HLD CD-42, CD-53);
  - `suspended` is frozen;
  - `offboarded` is not rendered.
- **Found by the contract test:** internal routes on Entitlements `main` never bind the tenant GUC, so ENT-I3 always fails and ENT-I1 reports every tenant unknown on a Valkey miss. Reported to Entitlements (`docs/contract-findings/2026-11-30-entitlements.md`); this service is not adapted to it. **Fixed in Entitlements PR #28** (open on 1 Dec 2026). Entitlements reports our contract test passing 4 of 4 against it; we re-run it against their `main` once #28 merges. **Re-tested on `e574af6` (1 Dec 2026): 4 of 4 pass**, including with an empty Valkey.

### Added (2026-12-01 — P1 schema, RLS and migrations, #6)

- **Schema (LLD §4):** every table of §4.2 in `000001_initial_schema`, with `usage_events` partitioned by month: the current month and the next three, plus `usage_events_default`. The platform libraries apply their own tables first (`outbox_events`, `outbox_dead_letters`, `processed_events`, `pending_audit_entries`). `000002_platform_tables` adds RLS and the grants on them.
- **RLS:** FORCE on the nine tenant tables and `pending_audit_entries`. `usage_current_tenant()` treats an unset, malformed or nil-UUID tenant as none, so RLS fails closed (HLD §11.4).
- **Grants per role:** `usage_app` never deletes. `period_totals` is insert-only for every role, `usage_corrections` too except that `applied_revision` may be set, and `addon_settlements` is never deleted (its status is updated). The app role may only insert into the outbox (plus the two columns and the sequence an ordered enqueue needs), because the outbox has no RLS; consumers claim the inbox on the sysPool. `.claude/database-schema.md` has the matrix, and `test/postgres` pins it exactly.
- **Invariants enforced by the database:**
  - UP-1: one open period per tenant, and periods never overlap (`btree_gist` exclusion).
  - UE-1: a CHECK requires `month` to equal the month of `occurred_at`.
  - PT-2: the add-on bounds.
  - TM-2: offboarded is terminal.
  - USG-INV-8: unique `request_id` and no zero report.
  - §4.2.7 (ENT-D13): `gateway_tokens` is never rendered; this supports USG-INV-12.
- **Partitions:** `usage_ensure_event_partitions()` is SECURITY DEFINER with `search_path = pg_catalog, pg_temp`, executable by `usage_system` only.
- **Migrate tooling:** `cmd/migrate` and `make migrate` run as `usage_migrate` over `MIGRATION_DATABASE_URL`. The Helm migrate Job is a `post-install,pre-upgrade` hook with no sidecar. It is `post-install` because the ServiceAccount is a normal release resource, which exists only after install; a hook ServiceAccount would be recreated on every upgrade.
- **Pools:** the `usage_app` pool (`DATABASE_URL`, tenant bound per transaction, PgBouncer mode) backs `/readyz`. The `usage_system` pool lives in `postgres/syspool`, which arch-lint forbids to the HTTP adapter. `platform_db_*` pool metrics are exported.
- **Departs from the approved LLD** (revision proposed, not yet made):
  - §4.4 says 000002 creates the platform tables. Here the libraries create them (`ApplySchema`, as Entitlements and IAM do), 000002 adds RLS and grants, and `outbox_dead_letters` (missing from §4.2.12) is included.
  - §4.3 gives the policy as `current_setting('app.tenant_id')::uuid` without WITH CHECK. Here `usage_current_tenant()` fails closed on an unset, malformed or nil-UUID tenant, WITH CHECK is added, and `pending_audit_entries` is covered (platform-audit README §2).
  - §10.1 says every pod runs with an Istio sidecar. The migrate Job runs without one: it talks only to RDS, and a sidecar would keep the Job from completing.
- **Tests:** `test/postgres` runs migrations as `usage_migrate` (never as a superuser) and covers RLS isolation and fail-closed, the grant matrix, insert-only records, partitions, the period, settlement and sync constraints, triggers, down migrations, and pool health.
- **CI:** the test job needs no service containers; the suites use testcontainers. `check-events-platform` allows `migrate.go` to use `inbox.ApplySchema` and nothing else from the inbox package.

### Added (2026-12-01 — P0 scaffold, #5)

- Go module `github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service` (Go 1.26.11) on `platform-gincommon/v2`.
- `cmd/server`: the `api` process with `/livez`, `/readyz` (LLD §11.6), `/metrics` on 9090, Swagger UI (`DOCS_ENABLED`, `DOCS_AUTH_TOKEN`) and graceful shutdown. It exits non-zero before any network call when `DATABASE_URL` is unset. A known route called with the wrong method answers `405`, not `404` (LLD §5.5).
- Clean Architecture layout (`internal/core/{domain,port,service}`, `internal/adapter/inbound/http`) with `go-arch-lint` rules: `domain` may import only the standard library, and vendors are allow-listed per component (LLD §3.2).
- Repository machinery adapted from `iam-org-membership` and `commercial-entitlements-service`: Makefile, golangci-lint and arch-lint config, git hooks, CI workflows (quality, tests with a 95 % coverage gate, image build, Trivy, smoke test, release), Dockerfile with pinned digests, `docker-compose.yml` (Postgres with the `usage_app` / `usage_system` / `usage_migrate` roles, PgBouncer, Valkey, floci with the LLD §7.1 topics and queues).
- Helm chart with the `api` Deployment, Service and ServiceAccount. Every pod runs as ServiceAccount `commercial-usage-metering` with `app.kubernetes.io/name: commercial-usage-metering` and a component label; `test/helm` pins this in every environment overlay (LLD §13.1).
- Invariant gates in CI and `make ci` (`make invariant-checks`):
  - RLS-6: no session-level `app.tenant_id` binding. This catches `SET … =` / `TO`, any case, and `set_config(…, false)`.
  - USG-INV-12: `quota:*` Valkey keys may appear only in the read-only reader files, and those files may call no write or script command.
  - LLD §3.2: no `net/http`, `database/sql`, pgx or go-redis import under `internal/core`, which `go-arch-lint` alone cannot see.
- `helm-check` renders the staging overlay too.
- `.claude/` for this service: CLAUDE.md, the invariant guard hook (adds USG-INV-12: no write to `quota:tenant:*` / `quota:usage:*`), and the `invariant-reviewer`, `docs-consistency-reviewer` and `contract-checker` agents.

### Added (2026-11-30 — LLD 0.2 to 0.5, #1 to #4)

- The design: LLD 0.2 (initial design, ENT-D13 adopted), 0.3 (Finance, Product and Platform edge replies applied; Entitlements reply and EN-4 note), 0.4 (sign-off cleanup) and **0.5, approved** (checked against Entitlements). The approved LLD is not edited during the build; changes go to `docs/lld/rev-0.6-pending.md`.
- Commercial HLD v0.73 is the authority where the LLD and the HLD disagree.
