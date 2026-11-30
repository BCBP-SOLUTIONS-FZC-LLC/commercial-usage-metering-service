# Usage & Metering — Note to Commercial Entitlements: Contract Test Findings on `main`

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Commercial Entitlements |
| Date | 30 November 2026 |
| Tested | `commercial-entitlements-service` `origin/main` @ `75e8bbf`, its own `docker compose` stack |
| Our side | Usage & Metering P2 (`entitlementsclient`), contract test `test/integration/entitlements_contract_test.go` (LLD §18.7) |

## Summary

| # | Finding | Severity | Effect |
|---|---|---|---|
| EC-1 | **Internal routes never bind `app.tenant_id`**, so RLS hides every row from them | **High** | ENT-I3 fails with `500` for every call. ENT-I1 answers `404 NOT_FOUND` for every tenant whenever it reads Postgres (a Valkey miss) |
| EC-2 | The server resolves the Glue schema as `tenant_entitlements_changed`; local floci init and `make schema-register` register `TenantEntitlementsChanged` | Medium (local and `make` only) | The server panics at startup locally. CI (`stage-produced-event-schemas.sh`) registers the right name, so staging and prod probably match, unless someone registered through `make` |
| EC-4 | ENT-I1 `state` values: the code emits `active, trial, grace_period, suspended, offboarded, provisioning` and never `read_only`; your LLD §5.4 and §8.5 say `active, read_only, suspended` | High (contract) | Readers that follow your LLD reject `grace_period`, which covers every past-due and cancelled tenant |
| EC-3 | In the compose stack the app dials Valkey at `localhost:6379` although `VALKEY_URL=redis:6379` | Low (dev only) | Every ENT-I1 falls back to Postgres locally, so EC-1 shows on every read |

## EC-1 — Internal routes run with no tenant bound

**What happens.**
- The pool's `GUCProvider` is `pgcommon.GUCSetFromContext` (`cmd/server/main.go:153`).
- Nothing on the `/api/v1/internal/*` group puts a GUC set into the context. `internalServiceRequired`, `readOnlyCallers` and `tenantIDGate` only store `:id` in the gin context (`middleware.go:119`).
- So every internal-route transaction runs as `commercial_entitlements_app` (NOBYPASSRLS) with `app.tenant_id` unset, and `tenant_isolation` admits no row.

**Reproduced.**
- As `commercial_entitlements_app` with no GUC, `SELECT count(*) FROM entitlement_snapshots` returns `0`. With `set_config('app.tenant_id', <tenant>, …)` it returns `1`.
- `GET /api/v1/internal/tenants/<seeded tenant>/entitlements` answers `404 NOT_FOUND` while the snapshot row exists. Sending `x-user-id` and `x-tenant-roles` as well changes nothing.
- `POST …/entitlements/drawdown` against a tenant with an active pack answers `500 INTERNAL_ERROR`. `ListActiveByTenantAndKey` sees no pack, and the drawdown insert then fails the policy's write check. No row reaches `quota_addon_drawdown_requests`.

**Impact.**
- ENT-I3 (UM-OQ-5 settlements, the month close) cannot record any drawdown in any environment.
- ENT-I1 works only while the effective set is in Valkey. After a TTL expiry, an eviction or a Valkey restart, every tenant reads as unknown, and Usage & Metering then renders nothing for it (LLD §8.4 step 2).
- The other ENT-I1 readers (Billing, the AI team, Workflow) see the same `404`.

**Also:** the ENT-I3 replay lookup (`GetByRequestID`, `addon.go:347`) sees no row either, so a replayed `request_id` cannot be answered.

**Why your tests miss it.** `test/postgres/helpers_test.go` builds the app pool with its own `GUCProvider` that always returns the tenant from the test context, so the missing binding on the real route never shows.

**Suggested fix (yours to decide).**
1. In `tenantIDGate`, after parsing `:id`, bind the path tenant for the request:
   `c.Request = c.Request.WithContext(pgcommon.WithGUCSet(ctx, pgdomain.GUCSet{TenantID: id.String()}))`.
   This is the path-tenant pattern IAM uses (`BindPathTenant`, IAPI-6).
2. Add an e2e test that goes through the real router with the production `GUCProvider`, for ENT-I1 on a cache miss and for ENT-I3.

**Done when** both calls in the Usage & Metering contract test pass against `main` (the commands are below).

## EC-2 — Glue schema name at startup

- `GlueCodec` resolves versions with `GetSchemaByDefinition(SchemaName = <event type>)`, and the event type is `tenant_entitlements_changed` (`domain/event.go:15`, `glue_codec.go:113`).
- `scripts/init-floci.sh:175` and `make schema-register` / `schema-verify` use `TenantEntitlementsChanged`.
- The server therefore panics: `resolve glue schema "tenant_entitlements_changed" … EntityNotFoundException`.
- CI's `stage-produced-event-schemas.sh` (from `schema-registry.yml`) registers `tenant_entitlements_changed`, so staging and prod probably match the code. The gap is in `init-floci.sh`, the Makefile and the comments in `schema-registry.yml`.
- Please check that no environment was registered through `make schema-register`.
- We worked around it locally by also registering the snake_case name in floci.

## EC-4 — ENT-I1 `state` values

- **Code** (`domain/entitlement.go:61-66`, migration 000001's enum): `active, trial, grace_period, suspended, offboarded, provisioning`. `mapSubscriptionState` sends `past_due` and `cancelled` to `grace_period`, and `read_only` is never emitted.
- **Your LLD** (§5.4, §8.5 table): `active | read_only | suspended`.
- **Our handling, interim and pending your answer:**
  - `trial` and `provisioning` read as active;
  - `grace_period` renders normally (past-due tenants keep access, CD-42 / CD-53);
  - `suspended` is frozen;
  - `offboarded` is not rendered;
  - any other value is refused.
- **Ask:** which is the contract, the code or the LLD? If it is the code, please document it in §5.4 and confirm that `grace_period` and `provisioning` keep full access.

## EC-3 — Valkey address in compose

The app logs `dial tcp [::1]:6379` with `VALKEY_URL=redis:6379`. It looks as if `valkeyadapter.New` reads `redis:6379` as a URL with scheme `redis` and no host. This is minor, but it is why EC-1 hits every local ENT-I1 read.

## How to run our contract test against your stack

```bash
# from a checkout of commercial-usage-metering-service (P2 branch)
ENTITLEMENTS_CONTRACT_URL=http://localhost:<app port> \
ENTITLEMENTS_CONTRACT_DB="postgres://postgres:devpassword@localhost:<postgres port>/commercial_entitlements?sslmode=disable" \
ENTITLEMENTS_CONTRACT_TOKEN=dev \
go test -tags=integration ./test/integration/... -run Contract -v
```

| Test | Result on `75e8bbf` |
|---|---|
| ENT-I1 unknown tenant → `404 NOT_FOUND` | Pass |
| ENT-I1 seeded effective set, incl. `addon_balance` | **Fails: EC-1** |
| ENT-I3 drawdown, replay and two concurrent replays → one drawdown | **Fails: EC-1** |
| ENT-I3 shortfall → `201` with the covered amount | **Fails: EC-1** |

Our client's handling of your error codes (`NOT_FOUND` against `ROUTE_NOT_FOUND`, `405`, `409` retry) is covered separately by unit tests against your documented responses.
