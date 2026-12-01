# Changelog

All notable changes to this service are documented here. Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versioning follows SemVer ([VERSIONING.md](VERSIONING.md)).

The service is built in phases P0 to P8 from the approved LLD (`docs/lld/commercial-lld-usage-metering-service.md`, rev 0.5; plan in `docs/usage-metering-implementation-prompt.md`). It has never been deployed, so everything is under `[Unreleased]`.

## [Unreleased]

### Security

- OpenTelemetry `v1.46.0` → `v1.47.0` (otel, sdk, trace, metric, otlptrace; GO-2026-6974, GO-2026-6975, reachable per govulncheck).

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
