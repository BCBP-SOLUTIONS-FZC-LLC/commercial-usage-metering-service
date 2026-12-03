# Operations

Security, observability, configuration, deployment, testing and integration points, as built. Design: LLD §10–§14, §18, §20; the as-built deltas are in `docs/lld/rev-0.6-pending.md`. One runbook per alert is under `docs/runbooks/`.

## 10. Security

### 10.1 Tenant isolation: three layers

1. **Gateway / mesh:** the gateway injects `x-user-id`, `x-tenant-id`, `x-tenant-roles`; Istio `PeerAuthentication STRICT` and an `AuthorizationPolicy` mirroring the §10.2 table (`test/helm/access_matrix_test.go` fails on an extra principal or path).
2. **Handler:** the operator role and tenant checks run before any database access (`operatorTenant`, `operatorPlatform`); UM-I2 and UM-I1 check the mTLS principal from the last `X-Forwarded-Client-Cert` element.
3. **Database:** RLS with `FORCE`, the policy `tenant_isolation USING (tenant_id = usage_current_tenant())`, the GUC bound transaction-locally through pgcommon (`set_config('app.tenant_id', …, true)`). It **fails closed** (no rows) on an unset, malformed or nil-UUID tenant. The app role has no `BYPASSRLS`; `usage_system` is opened only in `syspool`.

### 10.2 Network isolation

Ingress: the Envoy gateway (tenant and operator routes), Entitlements' API and reconciler pods (`/api/v1/internal/*`), Billing (UM-I1), observability (`/metrics`). Egress: Postgres (via PgBouncer), Entitlements, the rate-limit Valkey (read-only user), SNS/SQS/Glue, S3 (reconciliation bucket), Audit Log (AL-5), the configuration APIs. **No egress to IAM** (USG-INV-11). Detail and rationale: LLD §10.2.

### 10.3 Input validation

Bodies ≤ 16 KiB, decoded by `gincommon.ShouldBindJSON`; UUIDs, months, enums and `Idempotency-Key` checked in the handler; feed records validated by `IngestPolicy.Validate` and rejected if they name `prompt`, `completion`, `messages` or `content` at any depth. Errors never echo the rejected value or `err.Error()`.

### 10.4 Authorization matrix

See [`api-events.md`](api-events.md) §5.2. Operator mutations need a non-empty `reason`, are attributed to `x-user-id`, and write an AL-5 entry.

### 10.5 Secrets and audit

OpenBao via ExternalSecrets, **one key set per process** (`secretKeys.api|ingest|worker|jobs`, `optionalSecretKeys.*` for the dev-only Entitlements token); the migrate DSN is its own Secret, read by no app pod. AL-5 (platform-audit outbox mode): `commercial.cross_tenant_job.ran` (system actor, `platform_tenant`) and `commercial.usage.corrected` (the operator as actor); entries are written in the business transaction and drained by the api.

## 11. Observability

### 11.1 SLOs

| SLO | Target |
|---|---|
| Limit change → acknowledged at both enforcement points | ≤ 60 s p99 |
| Ingest lag (oldest unprocessed usage message) | ≤ 60 s p99 in steady state |
| Monthly close: all periods closed and the next opened | ≤ 1 h after 00:00 UTC on the 1st |
| Quota event after the threshold is crossed | ≤ 5 s p99 (outbox) |
| UM-T1 / UM-I1 latency | ≤ 200 ms p99 |
| Availability | 99.9 % monthly |

### 11.2 Prometheus metrics

All created with `gincommon.New*Vec` (Tier 3 `commercial_usage_metering_*`; `domain`, `service`, `environment` injected centrally). Never `tenant_id`, `call_id` or another unbounded label; `outcome` and `route` are reserved by the central vocabulary, so the labels are `result` and `contract`. Inventory: `docs/observability/metric-registry.md` (`make metrics-registry`).

| Area | Metrics |
|---|---|
| Ingest | `ingest_records_total{source,payer}`, `ingest_duplicates_total`, `ingest_payer_missing_total`, `ingest_rejected_total{reason}`, `ingest_lag_seconds`, `late_records_total{beyond_window}`, `tokens_ingested_total{payer,task_class,plan}` |
| Quota | `quota_events_total{type,resource}` |
| Limit path | `limit_render_latency_seconds{target}`, `limit_version_drift{target}`, `render_applies_total{target,result}`, `restores_held{resource}` |
| Ceiling and sampling | `ceiling_mismatch{kind}`, `ceiling_missing_max_age_seconds`, `ceiling_reads_total{result}`, `api_sample_failures_total` |
| Entitlements | `entitlements_requests_total{contract,result}` |
| Close and settlement | `periods_overdue`, `period_close_duration_seconds`, `addon_settlements_total{kind,result}`, `addon_tokens_reported_total{kind}`, `addon_settlements_failed`, `addon_settlement_pending_max_age_seconds` |
| Worker | `worker_leader` (1 on the active worker, 0 elsewhere) |
| Reconciliation, partitions | `reconciliation_delta_tokens{provider}`, `reconciliation_over_threshold_findings{provider}`, `partition_default_rows` |

Tier 1 `platform_*` come from the libraries (HTTP, `platform_db_*`, messages, outbox, queue and DLQ depth, audit). Checks: `check-metric-naming.sh`, `scripts/check-metrics.sh`, `TestScrapeComplies` (a live scrape through `obsregistry.Validate`), `metricslint refs -deny-deprecated` over `deploy/` and the runbooks.

### 11.3 Alerts and runbooks

`deploy/helm/templates/prometheusrule.yaml`; each names a runbook and a test checks the file exists.

| Alert | Condition (short) | Severity | Runbook |
|---|---|---|---|
| `UsageMeteringLimitPropagationSlow`, `…LimitVersionDrift`, `…LimitRenderFailing`, `…RestoreHeld` | render latency p99 > 60 s; drift > 0 for 5 min; 5 failed applies; restores held 10 min | SEV-2 / SEV-3 | `limit-drift.md` |
| `UsageMeteringTokenCeilingMismatch`, `…TokenCeilingMissing` | published ceiling ≠ expected after the grace; missing key | SEV-2 (SEV-3 for `higher`) | `limit-drift.md` (Entitlements on-call) |
| `UsageMeteringIngestLag`, `…FeedSilent`, `…ContentInFeed` | lag > 300 s for 10 min; no records for 15 min while Gateway traffic > 0 (needs `prometheusRule.gatewayTrafficExpr`); a record rejected for content | SEV-2 | `feed-silent-or-ingest-lag.md` (`#content-in-the-feed`) |
| `UsageMeteringPeriodOverdue` | `periods_overdue > 0` after 65 min | SEV-3 | `period-overdue.md` |
| `UsageMeteringAddonSettlementFailed` | a settlement `failed`, or `pending` > 30 min | SEV-3 | `addon-settlement-failed.md` |
| `UsageMeteringEntitlementsClientError` | `result="client_error"` (a defect in our client) | SEV-3 | `docs/runbooks/README.md` ("Short ones") |
| `UsageMeteringReconciliationDelta` | an `over_threshold` finding | SEV-3 | `reconciliation-delta.md` |
| `UsageMeteringPartitionMissing` | rows in `usage_events_default` | SEV-3 | `partition-missing.md` |
| `UsageMeteringDLQNotEmpty` | a DLQ depth > 0 | SEV-3 | `feed-silent-or-ingest-lag.md` |
| `UsageMeteringCronJobFailed`, `…CronJobStale` | a CronJob run failed; no success within its expected interval (does not fire for a job that never succeeded) | SEV-3 | `jobs-and-workers.md` |
| `UsageMeteringReplicasUnavailable`, `UsageMeteringWorkerNoLeader` | a workload below its available replicas; no pod reports `worker_leader = 1` | SEV-2 | `jobs-and-workers.md` |
| `UsageMeteringOutboxBacklog` | outbox pending > 1,000 for 10 min | SEV-3 | `docs/runbooks/README.md` ("Short ones") |
| `UsageMeteringOutboxStale` | oldest pending outbox event > 300 s for 5 min (one stuck event never reaches the backlog threshold) | SEV-3 | `docs/runbooks/README.md` |
| `UsageMeteringFeedRejects` | any feed reject reason other than `content` and `purged_tenant` in 15 min (lost usage until redriven) | SEV-3 | `docs/runbooks/feed-silent-or-ingest-lag.md` |
| `CommercialPurchaseNotActive` (composed with Billing) | purchase confirmed → limit acknowledged > 60 s | SEV-2 | `purchase-not-active.md` |

### 11.4 Tracing and logs

`InitTracingWithConfig` in every process (each CronJob flushes at exit); `NewSpanTracer` gives pgcommon's query spans the same provider; the Entitlements client starts a span per call. Logs are gincommon's logger; one `problem response` line per HTTP error (type, status, `errorCode`, `traceId`), never the detail. No content, user id or email in logs.

### 11.5 Health

`/livez` (process) and `/readyz` (the pool reaches Postgres; ingest also probes `gateway-usage-q` through `QueueInspector.Health`). A failing check is a `503` problem that names the check, never its error.

## 12. Configuration

Names, defaults and the full list: `.env-example`, the README table, LLD §12. Groups: identity and ports (`SERVICE_NAME`, `APP_ENV`, `HTTP_PORT`, `METRICS_PORT`, `DOCS_*`); database (`DATABASE_URL`, `DATABASE_SYSTEM_URL`, `MIGRATION_DATABASE_URL`, `PG_STATEMENT_TIMEOUT`, `PG_JOB_STATEMENT_TIMEOUT`, `PG_*` from pgcommon); events (`SNS_TOPIC_USAGE_EVENTS_ARN`, `GLUE_REGISTRY`, the four queue URLs, `SQS_*`, `OUTBOX_*`); feed (`INGEST_WORKERS`, `MAX_FUTURE_SKEW`, `INGEST_REQUIRE_PAYER`, `TASK_CLASS_MAP`, `QUOTA_WARNING_PCT`, `FEATURE_QUOTA_EVENTS`); Entitlements (`ENTITLEMENTS_*`, `FEATURE_CONVERSION_RESET`, `FEATURE_ADDON_DRAWDOWN`); the rate-limit Valkey (`APICOUNT_*`, `CEILING_*`); the limit path (`RATELIMIT_CONFIG_BASE_URL`, `GATEWAY_CONFIG_BASE_URL`, `FEATURE_LIMIT_RENDER`, `RENDER_*`, `RESYNC_*`, `LEADER_LEASE_TTL`); close and settlement (`PERIOD_*`, `CLOSE_*`, `LATE_RECORD_REVISION_WINDOW`, `SETTLEMENT_*`, `INTERNAL_READ_PRINCIPALS`); reconciliation and retention (`RECON_*`, `PROVIDER_MODEL_MAP`, `RAW_USAGE_RETENTION_MONTHS`); audit (`AUDIT_*`); `PUSHGATEWAY_URL`. A process refuses to start without its required variables (a clear list, exit 1). **`FEATURE_CONVERSION_RESET` must equal Entitlements'.** The Gateway allow-list stays off while `GATEWAY_CONFIG_BASE_URL` is unset (UM-OQ-11).

## 13. Deployment

One image, five commands. `deploy/helm`: `api`, `ingest`, `worker` Deployments, 7 CronJobs (`period-close` `0 0 1 * *`, `period-close-catchup` `5 * * * *`, `late-usage-reclose` `20 3 * * *`, `partition-maintenance` `0 1 * * *`, `trial-usage-report` `0 5 * * *`, `outbox-prune` `0 2 * * *`, `processed-events-prune` `30 2 * * *`), the `migrate` hook (`post-install,pre-upgrade`), ExternalSecrets, NetworkPolicies, Istio policies, HTTPRoutes, ServiceMonitor, PrometheusRule. Every pod runs as ServiceAccount `commercial-usage-metering` with `app.kubernetes.io/name: commercial-usage-metering` plus a component label (`api`, `ingest`, `worker`, `jobs`, `migrate`). Staging and prod renders need the pipeline's IRSA role and Postgres CIDRs. Migrations are additive and two-release backward-compatible. Releases: `VERSIONING.md` (a stable tag deploys to production by digest; pre-release tags are built and published, not deployed).

**Before the first deployment to an environment:** Entitlements confirms `FEATURE_CONVERSION_RESET=true` is deployed there; Audit Log confirms the `usage-audit-q` filter before period closes are enabled (staging and prod render `cronjobs.holdPeriodClose: true`; set it `false` then); the AWS topology and Glue schemas exist (`make schema-verify`; B-70); the AI team says the feed is live (then `INGEST_REQUIRE_PAYER=true`); the Entitlements contract test passes against it.

## 14. Testing

| Layer | Location | Docker |
|---|---|---|
| Unit | `test/unit/`, in-package `_test.go` | no |
| Postgres / RLS / invariants | `test/postgres/` (`-tags=integration`, testcontainers) | yes |
| Integration | `test/integration/` (the Entitlements contract test is opt-in) | yes |
| e2e | `test/e2e/` (`-tags=e2e`) | yes |
| Helm | `test/helm/` (`-tags=helm`) | no |

CI gates (`make ci`): tidy, fmt-check, vet, lint (with the platform-library `forbidigo` rules), arch-lint, check-metrics, invariant-checks, test-ci with `-race` and merged coverage, the **95 %** coverage gate, build. Plus `make metrics-lint`, `make helm-check`, `make test-helm`, Swagger drift. Canonical tests: `TestGrants_MatchTheMatrix`, the RLS and invariant tests, `TestInbox_*`, `TestForwarderMessage_IsAccepted`, `problem_test.go`, `TestScrapeComplies`, the Helm access matrix.

## 18. Integration points

| Counterpart | Contract | Notes |
|---|---|---|
| Entitlements | ENT-I1 (read), ENT-I3 (drawdown), UM-I2 (they call us), `TenantEntitlementsChanged`, the ENT-D13 Valkey keys | contract test last run against `e574af6` (PR #28); `FEATURE_CONVERSION_RESET` must match; the reconciler pod needs a native sidecar under STRICT mTLS |
| AI team | the usage feed (an envelope with a UUID `id`), the Gateway allow-list (UM-OQ-11, unagreed) | hand-off `docs/contract-findings/2026-12-02-handoff-to-ai-team-usage-feed-envelope.md`; feed off until they say it is live |
| Retrieval & Generation (AI team) | consumes `TenantQuotaRestored` on `usage-rag-q` (Glue); its runs reach us only through the usage feed | checked 3 Dec at R&G `99db4f5`: compatible; the `usage-rag-q` subscription and raw delivery on `gateway-usage-q` are Platform's to provision (B-70); `docs/contract-findings/2026-12-03-retrieval-generation-compat-check.md` |
| Platform edge | gateway routes (UM-T1, UM-O1…O7), the ingress configuration API, the rate-limit Valkey read-only ACL | a new caller, path or egress peer changes the LLD table, the policy and `access_matrix_test.go` together |
| IAM | lifecycle events (`iam-tenant-events`, `iam-membership-events`) | never called (USG-INV-11) |
| Billing | `UsagePeriodClosed` (revisioned), UM-I1 | no UM-I1 caller yet |
| Audit Log | AL-5 (`commercial.cross_tenant_job.ran`, `commercial.usage.corrected`), the `usage-audit-q` filter | do not enable period closes in a shared environment until the filter is confirmed (D-33) |
| Finance | the Bedrock CUR export, `PROVIDER_MODEL_MAP`, thresholds | read-only; unmapped models block a run |

## 20. Operational considerations

- **Outbox health:** `platform_outbox_pending_events` and `…_oldest_pending_age_seconds` (the api's runner); a backlog over 1,000 for 10 minutes alerts. Dead-lettered rows are in `outbox_dead_letters`.
- **Feed:** a silent feed or lag is the AI team's pipeline until proven otherwise (`feed-silent-or-ingest-lag.md`); the DLQ holds rejected records with their reason; `gateway-usage-q-dlq` is the first place to look.
- **Period close:** `period-close-catchup` resumes a crashed close; `periods_overdue` and `UsageMeteringPeriodOverdue`; a settlement `pending` is retried with the same `request_id`.
- **Limit drift:** UM-O7 lists lagging targets, UM-O5 forces a re-sync; a persistent token-ceiling mismatch is an Entitlements incident (this service never repairs it).
- **Partitions:** rows in `usage_events_default` mean a partition is missing; the runbook moves them as the schema owner (not automated).
- **Go-live gates:** LLD §13.4 and the CHANGELOG "Known go-live dependencies".
