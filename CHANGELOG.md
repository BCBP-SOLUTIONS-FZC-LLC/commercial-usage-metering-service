# Changelog

All notable changes to this service are documented here. Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versioning follows SemVer ([VERSIONING.md](VERSIONING.md)).

The service is built in phases P0 to P8 from the approved LLD (`docs/lld/commercial-lld-usage-metering-service.md`, rev 0.5; plan in `docs/usage-metering-implementation-prompt.md`). It has never been deployed, so everything is under `[Unreleased]`.

## [Unreleased]

### Security

- OpenTelemetry `v1.46.0` → `v1.47.0` (otel, sdk, trace, metric, otlptrace; GO-2026-6974, GO-2026-6975, reachable per govulncheck).

### Added — P2 domain and Entitlements client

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
- **LLD gap, decision needed:** Entitlements' as-built ENT-I1 `state` is `active, trial, grace_period, suspended, offboarded, provisioning`; both LLDs say `active | read_only | suspended`. The interim mapping:
  - `trial` and `provisioning` are active;
  - `grace_period` renders normally (past-due tenants keep access, HLD CD-42, CD-53);
  - `suspended` is frozen;
  - `offboarded` is not rendered.
- **Found by the contract test:** internal routes on Entitlements `main` never bind the tenant GUC, so ENT-I3 always fails and ENT-I1 reports every tenant unknown on a Valkey miss. Reported to Entitlements (`docs/contract-findings/2026-11-30-entitlements.md`); this service is not adapted to it.

### Added — P1 schema, RLS and migrations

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
- **Migrate tooling:** `cmd/migrate` and `make migrate` run as `usage_migrate` over `DATABASE_MIGRATE_URL`. The Helm migrate Job is a `post-install,pre-upgrade` hook with no sidecar. It is `post-install` because the ServiceAccount is a normal release resource, which exists only after install; a hook ServiceAccount would be recreated on every upgrade.
- **Pools:** the `usage_app` pool (`DATABASE_URL`, tenant bound per transaction, PgBouncer mode) backs `/readyz`. The `usage_system` pool lives in `postgres/syspool`, which arch-lint forbids to the HTTP adapter. `platform_db_*` pool metrics are exported.
- **Departs from the approved LLD** (revision proposed, not yet made):
  - §4.4 says 000002 creates the platform tables. Here the libraries create them (`ApplySchema`, as Entitlements and IAM do), 000002 adds RLS and grants, and `outbox_dead_letters` (missing from §4.2.12) is included.
  - §4.3 gives the policy as `current_setting('app.tenant_id')::uuid` without WITH CHECK. Here `usage_current_tenant()` fails closed on an unset, malformed or nil-UUID tenant, WITH CHECK is added, and `pending_audit_entries` is covered (platform-audit README §2).
  - §10.1 says every pod runs with an Istio sidecar. The migrate Job runs without one: it talks only to RDS, and a sidecar would keep the Job from completing.
- **Tests:** `test/postgres` runs migrations as `usage_migrate` (never as a superuser) and covers RLS isolation and fail-closed, the grant matrix, insert-only records, partitions, the period, settlement and sync constraints, triggers, down migrations, and pool health.
- **CI:** the test job needs no service containers; the suites use testcontainers. `check-events-platform` allows `migrate.go` to use `inbox.ApplySchema` and nothing else from the inbox package.

### Added — P0 scaffold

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
