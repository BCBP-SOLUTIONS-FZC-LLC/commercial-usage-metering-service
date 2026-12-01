# Prompt — Implement the Usage & Metering Service

Paste the block below into a Claude Code session opened in `~/XPertPMS/Commercial/commercial-usage-metering-service`. It builds the service in phases, one pull request per phase.

---

```text
Implement the Usage & Metering service (`commercial-usage-metering`) from its approved LLD.

## Source of truth

- **The design:** `docs/lld/commercial-lld-usage-metering-service.md`, rev 0.5, approved 30 Nov 2026 (in this repository).
  - Read it in full before writing any code.
  - Where the LLD and the HLD disagree, the HLD wins: `~/XPertPMS/Commercial/commercial-hld-docs/hld-commercial-domain-v0.73.md`, especially CD-57 to CD-62 and §17.16 to §17.17.
  - If you find a gap or a contradiction, stop and tell me. Do not invent the missing piece.
  - Every behaviour you build must trace to an LLD section. Cite it (`§8.6`, `USG-INV-8`, `UM-D5`) in code comments only where the reason isn't obvious from the code.
- **Structural template:** `~/XPertPMS/IAM/iam-org-membership`, the most mature service. Copy its conventions, not its domain:
  - `.claude/` (CLAUDE.md, architecture.md, key-files.md, database-schema.md, api-caching-events.md, request-flows.md, operations.md, settings.json, hooks/, agents/);
  - Makefile targets and scripts; `.golangci.yml`; `.go-arch-lint.yml`; `.githooks`;
  - `Dockerfile`; `docker-compose.yml` (Postgres, PgBouncer, Valkey, floci);
  - `deploy/helm` (including the `helm-check` and `helm-access-check` tests); `cmd/{server,reconciler,migrate}`; `pkg/requestctx`;
  - the test layout `test/{unit,postgres,integration,e2e,helm}` and the coverage gate;
  - `metrics-lint`, swag, AsyncAPI with `platform-schemagov`, CHANGELOG and VERSIONING.
- **Nearest sibling:** `~/XPertPMS/Commercial/commercial-entitlements-service`. Use the same library versions and patterns: pgcommon pools and RLS GUC; the platform-events outbox and inbox; the `platform-audit` outbox; the Valkey adapter; reconciler jobs; and its Helm caller-admission style (`usageMeteringCaller`, `readCallers`).
  - It is also the other side of our contracts: ENT-I1, ENT-I3 and UM-I2, `TenantEntitlementsChanged`, and the ceiling key `quota:tenant:{id}:llm_token_quota_monthly`.
  - Read its code for the exact wire shapes; the LLD §18.1 describes them.

## Fixed decisions (do not revisit)

- **Stack:**
  - Go 1.26 with Clean Architecture, ports and adapters, checked by `go-arch-lint` (§3, §3.2).
  - Gin, via `platform-gincommon/v2`.
  - pgx, via `platform-pgcommon/v2`, with two pools: app and sys (§10.3).
  - `platform-events/v2` for the outbox and inbox; `platform-audit` v0.1.2 in outbox mode; go-redis v9.
  - testcontainers and floci for tests. No Temporal (UM-D7).
- **Names:**
  - module `github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service`;
  - service, ServiceAccount and pod label `commercial-usage-metering`;
  - metric prefix `commercial_usage_metering_`; database `usage`;
  - consumed queue `entitlement-usage-q` on topic `entitlement-events` (UM-OQ-4); produced topic `usage.events`.
- **Every pod carries the same `app.kubernetes.io/name: commercial-usage-metering`:** the Deployments, the migrate Job and every CronJob. Tell them apart with `app.kubernetes.io/component` (§13.1).
- **The token ceiling is Entitlements'.** This service only reads it back and never writes either Valkey key (USG-INV-12, §8.4.1, §18.2.1).
- **Feature flags and their defaults (§12):**
  - `FEATURE_LIMIT_RENDER=false`, `FEATURE_ADDON_DRAWDOWN=false`, `INGEST_REQUIRE_PAYER=false`;
  - `FEATURE_CONVERSION_RESET=true` (P-6, Option B).

## Contracts still open with the AI team: build them behind interfaces

- **UM-OQ-12, usage feed (§7.3.1):** build ingest against the LLD's schema. Pin a copy in `api/asyncapi.yaml` with sample payloads, and add a contract test. When the AI team answers, only the schema copy and the decoder should change.
- **UM-OQ-11, Gateway allow-list (§18.2, `gateway` domain):** a `LimitRenderer` port with a stub adapter, plus an httptest stub server in `test/integration`. The ingress adapter is real, because Platform edge agreed its contract.
- **UM-OQ-14 / UM-OQ-16:** nothing to build here beyond reading the `unlimited` sentinel in the ceiling check.

## Phases: one branch and one PR per phase, in this order

Each phase ends with `make ci` green, with the `invariant-reviewer` and `docs-consistency-reviewer` agents run on the diff, and with a CHANGELOG entry.

**P0 — Scaffold.**
- Copy the template's repo machinery, adapted to this service:
  - `go.mod`, the Makefile, lint and arch-lint config, hooks, `.claude/`, `.env-example`, `docker-compose.yml` and the Dockerfile;
  - `cmd/server` (health endpoints §11.6, metrics server, graceful shutdown);
  - an empty Helm chart that passes `helm-check`, and the CI workflows.
- Write `.claude/CLAUDE.md` for *this* service.
- No domain logic in this phase.

**P1 — Schema and RLS.**
- §4: the roles, extensions and enums (§4.1); every table in §4.2; RLS FORCE with a `tenant_isolation` policy (§4.3); the migrations as listed in §4.4.
- Include the library tables `outbox_events`, `processed_events` and `pending_audit_entries`.
- Postgres tests: RLS isolation per table, grants per role, the period-totals insert-only rule (USG-INV-9), and the `addon_settlements` constraints.

**P2 — Domain and the Entitlements client.**
- The pure domain:
  - the add-on formula and expected ceiling `V + Sc` (§8.5, UM-D1, UM-D2);
  - the quota-state evaluation (§8.3);
  - the period state machine (§4.2, §8.6).
- The `entitlementsclient` (§18.1), with:
  - ENT-I1 404 counted as an unknown tenant only for `NOT_FOUND`; `ROUTE_NOT_FOUND`, `405` and any other `4xx` count as client errors;
  - ENT-I3 retries on `409`, `5xx` and timeout with the **same** `request_id`;
  - the `entitlements_requests_total{route,outcome}` metric.
- Unit tests for every row of §14.1 that this phase covers.
- An integration test against a real Entitlements container with its migrated database (§18.7). Create the roles `commercial_entitlements_app` and `entitlements_app` first, as in its `scripts/init-db.sql`.

**P3 — Ingest and quota events.**
- The `gateway-usage-q` consumer (§7.3.1, §8.1):
  - dedupe on `(month, call_id)`; the content-field rejection; `payer` handling; the batch format.
- Counters (§9.1), quota events and the event log (§8.3, §7.2).
- The inbox for consumed events and the outbox for `usage.events`, registered through Glue and the AsyncAPI.

**P4 — Entitlements events and the limit path.**
- The `entitlement-usage-q` consumer (§7.3.2): dirty markers only.
- The worker:
  - the ENT-I1 re-read and the desired state (§8.4);
  - the ingress renderer, real, behind `FEATURE_LIMIT_RENDER`, with the `active_everywhere` acknowledgement;
  - the Gateway allow-list renderer, as a stub.
- The **token ceiling read-back check** (§8.4.1):
  - `limit_sync_state` observed columns; the mismatch kinds `lower`, `higher` and `missing`; `CEILING_CHECK_INTERVAL` and `CEILING_MISMATCH_GRACE`;
  - the metrics and the alerts `UsageMeteringTokenCeilingMismatch` and `…Missing`;
  - a read-only Valkey reader.
- API counter sampling (§8.2, §18.3).
- Lifecycle events: suspension, reactivation, offboarding and purge (§8.9, §15.2), and conversion (§8.8):
  - `converted_at` comes from the `TenantConverted` envelope `time`;
  - the paid part's drawdowns carry `period_start = converted_at`.

**P5 — Period close and settlements.**
- The `period-close`, `period-close-catchup` and `late-usage-reclose` CronJobs (§8.6, §9.4, UM-D5): the watermark wait, the bounded worker pool, and resumption from `closing`.
- `addon_settlements` with the deterministic UUID v5 `request_id` (§8.6 step 4, USG-INV-8).
- UM-I2 (§5.4, §8.7):
  - admission by principal only (`SETTLEMENT_CALLER_PRINCIPAL`);
  - the `Idempotency-Key` with a 24-hour replay (§5.1);
  - `INGEST_BEHIND`.
- `UsagePeriodClosed` to Billing (§7.2.4), checked against Billing's consumer contract.

**P6 — APIs, operator routes and audit.**
- UM-T1, UM-I1, UM-O1, UM-O4, UM-O5 and UM-O7 (§5.3 to §5.5, §17); UM-O2, UM-O3 and UM-O6 go with P7, next to the jobs that produce their data:
  - re-check `platform_operator`, since `x-tenant-roles` is comma-joined;
  - require `reason` on UM-O2, UM-O4 and UM-O5;
  - `405 METHOD_NOT_ALLOWED` and `404 ROUTE_NOT_FOUND`.
- The idempotency records.
- The AL-5 entries (§10.6):
  - `commercial.cross_tenant_job.ran`, with actor `CommercialSystemActor()`;
  - `commercial.usage.corrected`, with actor `{user, x-user-id}` and target `{usage_correction, correction_id}`, enqueued in the correction's own transaction.
- Swagger.

**P7 — Reconciliation and reports.**
- UM-O2 reconciliation and UM-O3 (its run and findings) (§8.11):
  - CUR CSV parsing; `source_kind`; `PROVIDER_MODEL_MAP`;
  - `unmapped_model` findings; FN-1 thresholds of 2 % or 1,000,000 tokens.
- The `trial-usage-report` job and UM-O6 (§8.13), plus partition maintenance and the prune jobs (§13.1).

**P8 — Deploy and observability.**
- The full Helm chart (§13): Deployments, HPA, PDBs, CronJobs, ExternalSecrets (§10.5), and the NetworkPolicy and Istio AuthorizationPolicy from §10.2.
  - The NetworkPolicy must admit the Entitlements API **and** reconciler pod labels.
- `helm-access-check` for the CD-19 matrix.
- The ServiceMonitor and PrometheusRule (§11.2, §11.3); `metrics-lint`; the metric inventory; the §20 runbooks under `docs/`.

## Rules

- **Tests:** follow §14 and §14.1. Every §14.1 case gets a test in the phase that builds its feature, and coverage matches the template's CI gate.
- **Contracts:** never change a contract another team owns. If code on their `main` disagrees with the LLD, report it with the contract-checker agent's verdict format.
- **Migrations:** never edit a migration once it is on `origin/main`; add a new one instead.
- **Git:** before every commit and push, check the current branch and that its PR is still open (`gh pr view`). Never commit on `main`. If a phase's PR has merged, branch from `origin/main`.
- **Commits:** follow the repo's attribution rules. One PR per phase. Its description lists the LLD sections covered and any deviation.
- **Stop and ask** before adding a dependency the template doesn't use, before changing anything in §16.3 (the approved decisions), or if a phase needs a contract that is still open.

Start with P0. Show me the plan for P0 (the files, and what you copy versus adapt from `iam-org-membership`), then build it.
```

---

## Notes for you

- **The phases follow the dependency order.** P2 and P4 together are the read-back check you asked for earlier.
- **Go-live items are not needed for coding.** These are Entitlements' P-6 switch and release tags, the Audit Log tag, and OP-G2. They stay in LLD §16.6.
- **To run phases in parallel,** P3 and P5 can run side by side after P2, each in its own worktree. P4 depends on P3's inbox and outbox.
