# commercial-usage-metering-service

Usage & Metering service for the Commercial domain. It counts each tenant's metered consumption (LLM tokens through the Model Gateway, API requests through the ingress), raises quota warning, exceeded and restored events, propagates Entitlements' limits to the enforcement points and reads the token ceiling back, closes monthly periods and reports add-on consumption to Entitlements. It never enforces: the Gateway and the ingress do.

- **Design:** [`docs/lld/commercial-lld-usage-metering-service.md`](docs/lld/commercial-lld-usage-metering-service.md) (rev 0.5, approved), on Commercial HLD v0.73.
- **Build plan:** [`docs/usage-metering-implementation-prompt.md`](docs/usage-metering-implementation-prompt.md), phases P0 to P8.
- **Status:** P0–P5 built (scaffold, schema, domain and Entitlements client, ingest, limit path and lifecycle, period close, settlements and UM-I2). See [CHANGELOG.md](CHANGELOG.md).

## Quick start

```bash
make setup       # .env from .env-example; git hooks
make docker-up   # Postgres + PgBouncer + Valkey + floci
make migrate     # apply the schema (usage_migrate)
make run         # api on :8080, metrics on :9090 (needs docker-up)
make run-job JOB=period-close   # a CronJob
make ci          # what CI runs
```

Private modules (`platform-*`) need `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` and an SSH key registered with the org. See [CONTRIBUTING.md](CONTRIBUTING.md).

## Endpoints

| Path | Purpose |
|---|---|
| `GET /livez` | Process liveness |
| `GET /readyz` | Readiness: the `usage_app` pool reaches Postgres |
| `GET /metrics` (port 9090) | Prometheus |
| `GET /swagger/index.html` | API docs (dev; token-guarded elsewhere) |
| `GET /asyncapi` | Event contract |
| `POST /api/v1/internal/tenants/:id/usage/addon-settlements` | UM-I2: settle add-on consumption before a pack expires (Entitlements' mTLS principal only, §8.7) |

UM-T1, UM-I1 and UM-O1 to UM-O7 (LLD §5) arrive in P6.
