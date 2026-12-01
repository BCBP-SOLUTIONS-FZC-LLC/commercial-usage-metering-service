# Contributing

This is an internal Commercial microservice for the XpertPMS platform. This guide covers development setup, how to extend the service, test requirements, and the PR process for `commercial-usage-metering`.

## Prerequisites

- Go 1.26.11+ (matches `go.mod`)
- Docker (required for PostgreSQL + PgBouncer + Valkey + Floci integration tests via `testcontainers-go`)
- `golangci-lint` is managed as a Go tool (`go tool golangci-lint`) — no separate install needed
- `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` (private module access; also `GONOSUMDB` for the same prefix)
- SSH key registered with the BCBP org so `go mod download` can fetch `platform-events`, `platform-gincommon`, `platform-pgcommon`, `platform-audit`

## Development setup

```bash
git clone git@github.com:BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service.git
cd commercial-usage-metering-service
make setup      # copies .env-example → .env and installs .githooks
make tidy
make docker-up  # PostgreSQL + PgBouncer + Valkey + floci (SNS/SQS)
make lint
make test       # unit + postgres + integration (requires Docker)
make run        # api on :8080
```

Unit tests only (no Docker): `make test-unit`.

## Project layout

The target layout is LLD §3. It is filled phase by phase (`docs/usage-metering-implementation-prompt.md`):

```
cmd/server/        api process: HTTP and health (P0); consumers, outbox and audit runners (P3+)
cmd/ingest/        usage-feed consumer (gateway-usage-q)                               (P3)
cmd/worker/        leader-elected renderer, ceiling read-back, API sampler, resync     (P4)
cmd/jobs/          --job=<name> CronJobs: period close, re-close, reports, pruning     (P5, P7)
cmd/migrate/       golang-migrate Helm hook                                            (P1)
internal/core/     domain (stdlib only) → port → service                               (P2…)
internal/adapter/  inbound http, consumer; outbound postgres, valkey, entitlementsclient,
                   ratelimitconfig, provider, eventbus, auditlog, metrics
test/              unit, postgres, integration, e2e, helm
```

## Extending the service

Every change traces to an LLD section; cite it in the PR. If the code must differ from the LLD, stop and raise it: the LLD is revised first.

### A domain type

1. Add it to `internal/core/domain/`, standard library only (`make arch-lint` enforces it).
2. Unit-test it in `test/unit/` or next to the package.

### A use case

1. Declare what it needs as interfaces in `internal/core/port/`.
2. Implement it in `internal/core/service/`. A business write and its outbox row share one transaction (LLD §7.4).
3. Wire it in the `cmd/*/main.go` that runs it.

### An HTTP route

1. Add the handler under `internal/adapter/inbound/http/` with swag annotations, and register it in `router.go` on the right group: `/api/v1/tenants/*`, `/api/v1/internal/*` (principal-admitted) or `/api/v1/operator/*` (`platform_operator`, `reason` on mutations) (LLD §5.2).
2. Run `make swag` and commit `docs/swagger/`.

### A migration

1. Add `NNNNNN_<name>.{up,down}.sql` under `internal/adapter/outbound/postgres/migrations/`. A migration on `main` is never edited (the guard hook blocks it).
2. A tenant-scoped table gets ENABLE and FORCE RLS, the `tenant_isolation` policy, `REVOKE ALL FROM PUBLIC` and grants to `usage_app` / `usage_system` for exactly the DML used (LLD §4.3). Add RLS tests in `test/postgres/`.
3. Two-release backward-compatible changes only (LLD §19.1).

### A produced event

1. Add it to `api/asyncapi.yaml`, run `make extract-schemas`, commit both.
2. Enqueue it through `eventbus.Publisher` inside the business transaction.

## PR checklist

- [ ] `make ci` passes (tidy, fmt-check, vet, lint, arch-lint, check-metrics, invariant-checks, test-ci, coverage-gate (95 %), build)
- [ ] `make helm-check` and `make test-helm` pass if `deploy/` changed
- [ ] The `invariant-reviewer` and `docs-consistency-reviewer` agents were run on the diff
- [ ] Tests for new behaviour; RLS tests for new tables
- [ ] `CHANGELOG.md` updated under `[Unreleased]`
- [ ] `make swag` run if a handler annotation changed
