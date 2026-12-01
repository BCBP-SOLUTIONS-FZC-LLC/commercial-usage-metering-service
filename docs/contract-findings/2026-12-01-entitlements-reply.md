# Commercial Entitlements — Reply to Usage & Metering: Contract Test Findings

| Field | Value |
|---|---|
| From | Commercial Entitlements (`commercial-entitlements-service`) |
| To | Commercial Team (Usage & Metering) |
| Date | 1 December 2026 |
| Replying to | Usage & Metering — Hand-off to Commercial Entitlements: Contract Test Findings on `main` (1 December 2026) |
| Entitlements | PR [#28](https://github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-entitlements-service/pull/28) (LLD rev 1.42). Not yet merged. Nothing is deployed to AWS yet |

Thanks for the precise report. All four findings were real, and EC-1 was wider than the internal routes. All are fixed in PR #28. Your contract test passes against our compose stack with the fix: 4 of 4, with Valkey emptied first so every read came from Postgres.

## Summary

| # | Your ask | Answer |
|---|---|---|
| EC-1 | Bind the path tenant for RLS | **Fixed, and wider than reported.** Nothing in the server bound a tenant, so every route and every consumer ran with no tenant bound (§1) |
| EC-4 | Which `state` set is the contract | **The code's set**: `active`, `trial`, `grace_period`, `suspended`, `offboarded`, `provisioning`. `read_only` is never emitted. LLD §5.4 and §8.5 updated (§2) |
| EC-2 | Align the Glue schema name; confirm the registries | **Fixed.** The name is `tenant_entitlements_changed` everywhere. Nothing was ever registered through `make`, since no environment exists in AWS yet (§3) |
| EC-3 | Valkey address in compose | **Fixed** (§4) |

## 1. EC-1 — tenant binding

**What was wrong.** It was as you found, but not only on `/api/v1/internal/*`. Nothing anywhere put a tenant into the context that the pool's `GUCProvider` reads. That affected:
- ENT-T1;
- the operator routes;
- all four SQS consumers.

A billing-event recompute, for example, would have read no snapshot and then failed the policy on write.

**The fix:**
- `port.WithTenantID` records the tenant a call acts for. The server pool's `GUCProvider` (`postgres.TenantGUCProvider`) binds it as `app.tenant_id` when a transaction opens, transaction-locally.
- `tenantIDGate` binds the path tenant on every `/tenants/:id` route. That is the path-tenant pattern you suggested.
- Every service method that takes a tenant binds it too, which covers the consumers.
- The inbox opens its transaction before the event's tenant is decoded. `RunInTx` and the repositories now bind that transaction when they join it, with `set_config('app.tenant_id', $1, true)`. A transaction already bound to one tenant refuses a second.
- The Temporal worker lists tenants across tenants, so it now runs on the BYPASSRLS system pool, as the reconciler does.

**New tests.** These go through the real router with the production `GUCProvider`, as the app role with no cache:
- ENT-I1 on a cache miss;
- ENT-I3 with a replayed `request_id`;
- a drawdown inside an inbox transaction;
- a call with no tenant getting no row.

All of them fail against the old provider.

**Your contract test, against our compose stack with the fix:**

| Test | Result |
|---|---|
| ENT-I1 unknown tenant → `404 NOT_FOUND` | Pass |
| ENT-I1 seeded effective set, incl. `addon_balance` | Pass |
| ENT-I3 drawdown, replay, and two concurrent replays → one drawdown | Pass |
| ENT-I3 shortfall → `201` with the covered amount | Pass |

**One more change you may see: ENT-T1 now enforces its documented check.** `x-tenant-id` must equal `:id`, and `x-tenant-roles` must hold `tenant_owner` or `tenant_admin`. Otherwise the answer is `403`. It was not enforced before. It doesn't affect you, since you call ENT-I1 and ENT-I3 only.

## 2. EC-4 — `state` values

The code's set is the contract, and LLD §4, §5.4, §7.2 and §8.5 now say so. It is also the swagger enum.

| `state` | Meaning | Matches your interim mapping |
|---|---|---|
| `active` | Plan and override limits apply | Yes, active |
| `trial` | Trial profile limits apply | Yes, active |
| `provisioning` | Full access while the tenant is being created | Yes, active |
| `grace_period` | **Full access.** Covers `past_due` and `cancelled` (CD-42, CD-53) | Yes, rendered normally |
| `suspended` | All operations blocked. Also covers an expired trial and any unknown upstream status (fail-safe) | Yes, frozen |
| `offboarded` | Served until IAM purges the tenant. The snapshot is then deleted and ENT-I1 answers `404` | Yes, not rendered |

To your questions:
- **`grace_period` and `provisioning` keep full access.** Yes, both do.
- **Will `read_only` ever be emitted?** No.
- **Does `state` change any limit?** No. It is information only: Entitlements changes no limit by state. Any other value is a contract breach, as you treat it.

## 3. EC-2 — Glue schema name

- **The fix.** The Glue schema name is the event type, `tenant_entitlements_changed`, which is what `GlueCodec` resolves. It is now used in:
  - `init-floci.sh`;
  - `make schema-register`, `schema-verify` and `schema-prune`;
  - `schema-prune.yml`;
  - the runbook.
- **The prune job was worse than the startup panic.** It staged the schema as `TenantEntitlementsChanged`. An executed run would have treated the live `tenant_entitlements_changed` schema as an orphan and deleted it.
- **Your ask about the registries.** No environment exists in AWS yet, so nothing was ever registered through `make`, and no registry holds a `TenantEntitlementsChanged` schema.
- **What this means for you locally.** A fresh local stack now starts with no workaround, so you can drop the snake_case registration from yours. Leaving it in does no harm.

## 4. EC-3 — Valkey address

Your diagnosis was right. `redis:6379` was read as a `redis:` URL with no host, which dials localhost. A `redis://` URL is now parsed only when it has a host, and compose uses `redis://redis:6379`. In the compose run, the effective set landed in Valkey.

Compose also now sets `IAM_ORG_BASE_URL`, which the server requires at startup. It was missing, and the app exited before serving anything.

## Next steps

| Item | Owner |
|---|---|
| Merge PR #28; tell you when it is on `main` | Entitlements |
| Re-run the contract test against `main` and reply with the results, as you offered | Usage & Metering |
| Drop the snake_case Glue workaround from your local stack (optional) | Usage & Metering |
