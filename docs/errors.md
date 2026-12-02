# Error catalog

Every HTTP error from this service is an [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem, `Content-Type: application/problem+json`, written by platform-gincommon (`ObservabilityMiddlewares` is the global error boundary; see its `docs/problem-details/README.md`). Handlers report an error with `gincommon.AbortWithProblem(c, problem.NewError(type, detail))`; nothing in this service writes an error body itself.

Members on every error: `type`, `title`, `status`, `instance`, `traceId`, `errorCode`, `timestamp`; `detail` when the service wrote one (never on a 500); `tenantId` only for a verified platform tenant context (this service reads `x-tenant-id` itself, so it is not set here); `validationErrors` for `VALIDATION_FAILED`. Types are `https://errors.company.com/usage/<name>` for the service's own, `…/platform/<name>` for the platform's.

Defined in one file: `internal/adapter/inbound/http/problems.go`. The codes are client-facing and stable (LLD §5.5).

## Service codes

| `errorCode` | Status | Type | Meaning |
|---|---|---|---|
| `REASON_REQUIRED` | 400 | `usage/reason-required` | An operator mutation without a `reason` |
| `CORRECTION_BELOW_ZERO` | 400 | `usage/correction-below-zero` | The correction would take the total below zero |
| `INVALID_MONTH` | 400 | `usage/invalid-month` | Month not `YYYY-MM`, in the future, or not yet ended (UM-O2) |
| `INSUFFICIENT_ROLE` | 403 | `usage/insufficient-role` | Not a `platform_operator` |
| `TENANT_MISMATCH` | 403 | `usage/tenant-mismatch` | `x-tenant-id` is not the path tenant (or not the nil UUID on a non-tenant route) |
| `CALLER_NOT_ADMITTED` | 403 | `usage/caller-not-admitted` | UM-I2 called by anything but Entitlements |
| `TENANT_NOT_METERED` | 404 | `usage/tenant-not-metered` | No ENT-I1 read yet for the tenant |
| `PERIOD_NOT_FOUND` | 404 | `usage/period-not-found` | The tenant has no such period |
| `RUN_NOT_FOUND` | 404 | `usage/run-not-found` | No such reconciliation run |
| `REPORT_NOT_FOUND` | 404 | `usage/report-not-found` | No trial-usage report for the month |
| `RUN_EXISTS` | 409 | `usage/run-exists` | A run for this month and source exists |
| `IDEMPOTENCY_KEY_REUSED` | 409 | `usage/idempotency-key-reused` | The key was used for a different request |
| `INGEST_BEHIND` | 503 | `usage/ingest-behind` | UM-I2 while the feed is not caught up |
| `ENTITLEMENTS_UNAVAILABLE` | 503 | `usage/entitlements-unavailable` | ENT-I1 could not be read |
| `SETTLEMENT_DISABLED` | 503 | `usage/settlement-disabled` | UM-I2 is off in this environment |
| `DB_UNAVAILABLE` | 503 | `usage/db-unavailable` | The database connection is lost; retry |

## Platform codes (from gincommon)

| `errorCode` | Status | When |
|---|---|---|
| `VALIDATION_FAILED` | 400 | A malformed body, a bad path, header or query value; `validationErrors[]` lists `{field, message}` |
| (payload too large) | 413 | A request body over 16 KiB |
| `UNAUTHORIZED` | 401 | A missing or wrong docs token on `/swagger` |
| `ROUTE_NOT_FOUND` | 404 | No route matches the path |
| `METHOD_NOT_ALLOWED` | 405 | A known route, an unsupported method |
| `SERVICE_UNAVAILABLE` | 503 | `/readyz` when a dependency check fails (the body names the check, never the error) |
| `REQUEST_TIMEOUT` | 503 | The request timed out |
| `INTERNAL_ERROR` | 500 | An unexpected error or a panic; no detail |

`OPTIMISTIC_LOCK_CONFLICT` (LLD §5.5) is not returned by any route today.
