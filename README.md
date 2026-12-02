# commercial-usage-metering-service

Usage & Metering service for the Commercial domain. It counts each tenant's metered consumption (LLM tokens through the Model Gateway, API requests through the ingress), raises quota warning, exceeded and restored events, propagates Entitlements' limits to the enforcement points and reads the token ceiling back, closes monthly periods and reports add-on consumption to Entitlements. It never enforces: the Gateway and the ingress do.

- **Design:** [`docs/lld/commercial-lld-usage-metering-service.md`](docs/lld/commercial-lld-usage-metering-service.md) (rev 0.5, approved), on Commercial HLD v0.73.
- **Build plan:** [`docs/usage-metering-implementation-prompt.md`](docs/usage-metering-implementation-prompt.md), phases P0 to P8.
- **Status:** P0–P8 built (scaffold, schema, domain and Entitlements client, ingest, limit path and lifecycle, period close, settlements and UM-I2, tenant/internal/operator APIs and AL-5, reconciliation, trial-usage report, partitions and pruning, the full Helm chart with policies, alerts and runbooks). Not deployed yet: see the go-live gates (LLD §13.4). See [CHANGELOG.md](CHANGELOG.md).
- **Architecture:** [`ARCHITECTURE.md`](ARCHITECTURE.md). **Errors:** [`docs/errors.md`](docs/errors.md) (RFC 9457 problems, one catalog). **LLD changes found while building:** [`docs/lld/rev-0.6-pending.md`](docs/lld/rev-0.6-pending.md).
- **Operations:** [`docs/runbooks/`](docs/runbooks/README.md) (one per alert), [`docs/observability/metric-registry.md`](docs/observability/metric-registry.md), [`deploy/iam/`](deploy/iam/README.md) (the IRSA policy).

## Platform libraries

The service owns no plumbing. **platform-gincommon** carries logs, metrics (Tier 3 `commercial_usage_metering_*`), traces and RFC 9457 error bodies; **platform-pgcommon** the database (pools, config, transactions, migrations); **platform-events** events, the outbox, inbox dedup, the usage-feed batch consumer, queue statistics and Glue framing; **platform-audit** the audit outbox. Lint and CI keep it that way ([ARCHITECTURE.md](ARCHITECTURE.md)).

## Quick start

```bash
make setup       # .env from .env-example; git hooks
make docker-up   # Postgres + PgBouncer + Valkey + floci
make migrate     # apply the schema (MIGRATION_DATABASE_URL, usage_migrate)
make run         # api on :8080, metrics on :9090 (needs docker-up)
make run-job JOB=period-close   # a CronJob
make ci          # what CI runs
```

Private modules (`platform-*`) need `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` and an SSH key registered with the org. See [CONTRIBUTING.md](CONTRIBUTING.md).

## Endpoints

| Path | Purpose |
|---|---|
| `GET /livez` | Process liveness |
| `GET /readyz` | Readiness: the pool reaches Postgres (ingest also probes `gateway-usage-q`); a failing check is a `503` problem naming it |
| `GET /metrics` (port 9090) | Prometheus |
| `GET /swagger/index.html` | API docs (dev; token-guarded elsewhere) |
| `GET /asyncapi` | Event contract |
| `POST /api/v1/internal/tenants/:id/usage/addon-settlements` | UM-I2: settle add-on consumption before a pack expires (Entitlements' mTLS principal only, §8.7) |
| `GET /api/v1/tenants/:id/usage` | UM-T1: current period usage, limits and activation (`tenant_owner`/`tenant_admin`) |
| `GET /api/v1/internal/tenants/:id/usage` | UM-I1: the same body for `INTERNAL_READ_PRINCIPALS` |
| `GET /api/v1/operator/tenants/:id/usage?month=` | UM-O1: a tenant's month (`platform_operator`) |
| `POST /api/v1/operator/tenants/:id/usage/corrections` | UM-O4: metering correction (`reason`, `Idempotency-Key`) |
| `POST /api/v1/operator/tenants/:id/usage/limit-sync` | UM-O5: queue a limit re-sync (`reason`, `Idempotency-Key`) |
| `GET /api/v1/operator/usage/sync-drift` | UM-O7: lagging limit acknowledgements, all tenants |
| `POST /api/v1/operator/usage/reconciliation-runs` | UM-O2: reconcile a month against the provider export (`reason`, `Idempotency-Key`; `202 {run_id}`) |
| `GET /api/v1/operator/usage/reconciliation-runs/:run_id` | UM-O3: a run's totals and findings |
| `GET /api/v1/operator/usage/reports/trial-usage?month=` | UM-O6: trial usage report (JSON, or CSV with `Accept: text/csv`) |

## Deployment

`deploy/helm` (LLD §13): the `api`, `ingest` and `worker` Deployments, seven CronJobs and the `migrate` hook, all as ServiceAccount `commercial-usage-metering` with the same name label and told apart by `app.kubernetes.io/component`.
- **Secrets:** ExternalSecrets from OpenBao, one key set per process.
- **Policies:** NetworkPolicies, Istio PeerAuthentication and AuthorizationPolicy (§10.2).
- **Gateway:** HTTPRoutes for UM-T1 and UM-O1 to UM-O7.
- **Monitoring:** a ServiceMonitor and the §11.3 alerts.
- **Scaling:** HPAs and PDBs.

Staging and prod refuse to render without the IRSA role and the Postgres CIDRs, which the release pipeline sets. `make helm-check` (lint, kubeconform, promtool) and `make helm-access-check` (the CD-19 matrix and chart rules) run in CI.
