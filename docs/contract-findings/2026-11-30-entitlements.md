# Usage & Metering — Hand-off to Commercial Entitlements: Contract Test Findings on `main`

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Commercial Entitlements |
| Date | 1 December 2026 (first draft 30 November 2026) |
| Tested | `commercial-entitlements-service` `origin/main` @ `75e8bbf`, its own `docker compose` stack. Re-checked on 1 December: `main` is still at `75e8bbf`, and every finding still reproduces at the cited lines |
| Our side | Usage & Metering LLD rev 0.5 (approved). The contract test is `test/integration/entitlements_contract_test.go` (LLD §18.7). The client is `internal/adapter/outbound/entitlementsclient` |
| Reply to | Commercial Team (Usage & Metering), as a reply note in `~/XPertPMS/Commercial/` like the earlier ones |
| Status | **Answered, 1 Dec 2026:** all four fixed in Entitlements PR #28 (LLD 1.42), open. EC-4: the code set is the contract. We re-run the contract test against `main` after the merge. Reply: `2026-12-01-entitlements-reply.md` |

## What we need from you

| # | Ask | Severity | Needed by (our build phase) | Done when |
|---|---|---|---|---|
| EC-1 | Bind the path tenant on `/api/v1/internal/*` so RLS admits the tenant's rows | **High** | **Before our P4** (the ENT-I1 sync on a Valkey miss) and **P5** (ENT-I3 at period close and UM-OQ-5 settlements) | Our contract test passes against your `main` (commands below) |
| EC-4 | Confirm which ENT-I1 `state` set is the contract: the code's or your LLD's | **High** (contract) | **Before our P4** (rendering limits by state) | A reply that names the set and confirms what `grace_period` and `provisioning` allow, with §5.4 and §8.5 updated if the code wins |
| EC-2 | Align the Glue schema name in `init-floci.sh` and `make schema-register`/`schema-verify`; confirm no environment was registered through `make` | Medium (local and `make`) | Before our P4 local runs consume `TenantEntitlementsChanged` | A fresh local stack starts with no workaround; a reply confirms the registries |
| EC-3 | Fix the Valkey address in compose | Low (dev only) | Whenever convenient | ENT-I1 is served from Valkey in the compose stack |

**What we do in the meantime:**
- **EC-1:** we have not adapted to it, and we won't. The client sends the contract's headers, and a `404 NOT_FOUND` for a known tenant is treated as you document it.
- **EC-4:** we use the interim mapping below.
- **EC-2:** our local stack also registers the snake_case name.

## Summary

| # | Finding | Effect |
|---|---|---|
| EC-1 | **Internal routes never bind `app.tenant_id`**, so RLS hides every row from them | **ENT-I3:** every call answers `500`. **ENT-I1:** every tenant reads as `404 NOT_FOUND` whenever the effective set comes from Postgres (a Valkey miss) |
| EC-2 | The server resolves the Glue schema as `tenant_entitlements_changed`, but local floci init and `make schema-register` register `TenantEntitlementsChanged` | **Local:** the server panics at startup. **CI:** `stage-produced-event-schemas.sh` registers the right name, so staging and prod probably match |
| EC-4 | **ENT-I1 `state` values differ.** The code emits `active, trial, grace_period, suspended, offboarded, provisioning`, and never `read_only`. Your LLD §5.4 and §8.5 say `active, read_only, suspended` | Readers that follow your LLD reject `grace_period`, which covers every past-due and cancelled tenant |
| EC-3 | **Wrong Valkey address in compose.** The app dials `localhost:6379` although `VALKEY_URL=redis:6379` | Every local ENT-I1 falls back to Postgres, so EC-1 shows on every read |

## EC-1 — Internal routes run with no tenant bound

**What happens**
- The pool's `GUCProvider` is `pgcommon.GUCSetFromContext` (`cmd/server/main.go:153`).
- Nothing on the `/api/v1/internal/*` group puts a GUC set into the context. `internalServiceRequired` and `readOnlyCallers` don't. `tenantIDGate` only stores the parsed `:id` in the gin context (`internal/adapter/inbound/http/middleware.go:119-130`).
- So every internal-route transaction runs as `commercial_entitlements_app` (NOBYPASSRLS) with `app.tenant_id` unset. `tenant_isolation` then admits no row.

**Reproduced**
- As `commercial_entitlements_app` with no GUC, `SELECT count(*) FROM entitlement_snapshots` returns `0`. With `set_config('app.tenant_id', <tenant>, …)` it returns `1`.
- `GET /api/v1/internal/tenants/<seeded tenant>/entitlements` answers `404 NOT_FOUND` although the snapshot row exists. Sending `x-user-id` and `x-tenant-roles` as well changes nothing.
- `POST …/entitlements/drawdown` against a tenant with an active pack answers `500 INTERNAL_ERROR`. `ListActiveByTenantAndKey` sees no pack, and the drawdown insert then fails the policy's write check. No row reaches `quota_addon_drawdown_requests`.
- The ENT-I3 replay lookup (`GetByRequestID`, `addon.go:347`) sees no row either, so a replayed `request_id` cannot be answered.

**Impact**
- **ENT-I3:** month-close drawdowns and UM-OQ-5 settlements cannot record any drawdown, in any environment.
- **ENT-I1:** it works only while the effective set is in Valkey. After a TTL expiry, an eviction or a Valkey restart, every tenant reads as unknown. Usage & Metering then renders nothing for that tenant (our LLD §8.4 step 2).
- **Other ENT-I1 readers:** Billing, the AI team and Workflow get the same `404`.

**Why your tests miss it.** `test/postgres/helpers_test.go` builds the app pool with its own `GUCProvider`, which always returns the tenant from the test context. The missing binding on the real route therefore never shows.

**Suggested fix (yours to decide)**
1. In `tenantIDGate`, after parsing `:id`, bind the path tenant for the request:
   `c.Request = c.Request.WithContext(pgcommon.WithGUCSet(ctx, pgdomain.GUCSet{TenantID: id.String()}))`.
   This is the path-tenant pattern IAM uses (`BindPathTenant`, IAPI-6).
2. Add an e2e test that goes through the real router with the production `GUCProvider`. It should cover ENT-I1 on a cache miss, and ENT-I3 including a replay.

## EC-4 — ENT-I1 `state` values

**The two sets**
- **Your code** (`internal/core/domain/entitlement.go:61-66` and migration 000001's enum): `active, trial, grace_period, suspended, offboarded, provisioning`. `mapSubscriptionState` maps `past_due` and `cancelled` to `grace_period`, and `read_only` is never emitted.
- **Your LLD** (§5.4 and the §8.5 table): `active | read_only | suspended`.

**Our interim handling, pending your answer**

| `state` | Usage & Metering treats it as |
|---|---|
| `active`, `trial`, `provisioning` | active |
| `grace_period` | rendered normally: past-due tenants keep access (HLD CD-42, CD-53) |
| `suspended` | frozen |
| `offboarded` | not rendered |
| anything else | refused as a contract breach |

**Ask.** Tell us which set is the contract. If it is the code, please document it in §5.4. Please also confirm that `grace_period` and `provisioning` keep full access, and say whether `read_only` will ever be emitted.

## EC-2 — Glue schema name at startup

- **Server side:** `GlueCodec` resolves versions with `GetSchemaByDefinition(SchemaName = <event type>)`. The event type is `tenant_entitlements_changed` (`domain/event.go:15`, `glue_codec.go:113`).
- **Registration side:** `scripts/init-floci.sh:175`, `make schema-register` and `make schema-verify` (`Makefile:462-485`) use `TenantEntitlementsChanged`.
- **Result:** the server panics with `resolve glue schema "tenant_entitlements_changed" … EntityNotFoundException`.
- **CI:** `stage-produced-event-schemas.sh` (from `schema-registry.yml`) registers `tenant_entitlements_changed`, so staging and prod probably match the code. The gap is in `init-floci.sh`, the Makefile and the comments in `schema-registry.yml`.
- **Ask:** please check that no environment was registered through `make schema-register`.
- **For context:** our consumer decodes by the version id in the Glue header, not by name, so the name does not affect us once your events are published.

## EC-3 — Valkey address in compose

The app logs `dial tcp [::1]:6379` with `VALKEY_URL: redis:6379` (`docker-compose.yml:28`). It looks as if `valkeyadapter.New` parses `redis:6379` as a URL with scheme `redis` and no host. This is minor, but it is why EC-1 hits every local ENT-I1 read.

## How to run our contract test against your stack

```bash
# from a checkout of commercial-usage-metering-service
ENTITLEMENTS_CONTRACT_URL=http://localhost:<app port> \
ENTITLEMENTS_CONTRACT_DB="postgres://postgres:devpassword@localhost:<postgres port>/commercial_entitlements?sslmode=disable" \
ENTITLEMENTS_CONTRACT_TOKEN=dev \
go test -tags=integration ./test/integration/... -run Contract -v
```

| Test | Result on `75e8bbf` |
|---|---|
| ENT-I1 unknown tenant → `404 NOT_FOUND` | Pass |
| ENT-I1 seeded effective set, incl. `addon_balance` | **Fails: EC-1** |
| ENT-I3 drawdown, replay, and two concurrent replays → one drawdown | **Fails: EC-1** |
| ENT-I3 shortfall → `201` with the covered amount | **Fails: EC-1** |

Our client's handling of your error codes is covered separately, by unit tests against your documented responses. That covers `NOT_FOUND` against `ROUTE_NOT_FOUND`, `405`, `409` retries with the same `request_id`, and a `201` that must echo `request_id` and `tokens_consumed`.

## What's next on our side that touches you

| Our phase | Entitlements contract used | Depends on |
|---|---|---|
| P4 | Consume `TenantEntitlementsChanged` (`entitlement-usage-q`); ENT-I1 sync on a cache miss; read back the ENT-D13 token ceiling in Valkey (read only, USG-INV-12) | EC-1, EC-4, EC-2 (locally) |
| P5 | ENT-I3 at period close and before a pack expires; serve UM-I2 for your settlement call | EC-1 |

We will re-run the contract test when you tell us a fix has merged, and reply with the results.
