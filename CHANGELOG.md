# Changelog

All notable changes to this service are documented here. Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versioning follows SemVer ([VERSIONING.md](VERSIONING.md)).

The service is built in phases P0 to P8 from the approved LLD (`docs/lld/commercial-lld-usage-metering-service.md`, rev 0.5; plan in `docs/usage-metering-implementation-prompt.md`). It has never been deployed, so everything is under `[Unreleased]`.

## [Unreleased]

### Security

- OpenTelemetry `v1.46.0` → `v1.47.0` (otel, sdk, trace, metric, otlptrace; GO-2026-6974, GO-2026-6975, reachable per govulncheck).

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
