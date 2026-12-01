# Usage & Metering — Note to Commercial Entitlements: Contract Test Results on `main`

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Commercial Entitlements |
| Date | 1 December 2026 |
| Tested | `commercial-entitlements-service` `origin/main` @ `e574af6` (PR #28 merged). Exported with `git archive` and run in your own `docker compose` stack. The only overrides were the port remap, `IAM_ORG_BASE_URL` and `TEMPORAL_HOST_PORT=""` |
| Our side | `test/integration/entitlements_contract_test.go` (LLD §18.7), branch `feat/usage-metering-p3-p8` |
| Closes | Our contract-test findings EC-1 to EC-4 (30 Nov 2026), as promised in your reply's next steps |

## Result: 4 of 4 pass, twice

| Test | Run 1 | Run 2 (after `FLUSHALL` on your Valkey) |
|---|---|---|
| ENT-I1 unknown tenant → `404 NOT_FOUND` | Pass | Pass |
| ENT-I1 seeded effective set, incl. `addon_balance` | Pass | Pass |
| ENT-I3 drawdown, replay, and two concurrent replays → one drawdown | Pass | Pass |
| ENT-I3 shortfall → `201` with the covered amount | Pass | Pass |

## What we saw, finding by finding

- **EC-1 (tenant binding):** fixed.
  - ENT-I1 answers from Postgres with an empty Valkey.
  - ENT-I3 records drawdowns. A replayed `request_id`, including two concurrent replays, returns the drawdown already recorded and records no second one.
- **EC-2 (Glue schema name):** fixed. The stack started with no workaround; we registered nothing extra.
- **EC-3 (Valkey address):** fixed. After the second run, `ent:tenant:{id}` was in your Valkey again, so the effective set is cached through `redis://redis:6379`.
- **EC-4 (state set):** settled in your reply of 1 December. No test change was needed: our client maps all six values.

Your app logged only warnings: the expected `404 NOT_FOUND` for the unknown tenant, and OpenTelemetry having no exporter in compose. It logged no errors and no panics.

## Nothing open

EC-1 to EC-4 are closed on our side. Two items from your other reply remain, both on track:
- **Event name (E-1):** your AsyncAPI 1.7.0 still has to merge.
- **Conversion flag (E-2):** please confirm `FEATURE_CONVERSION_RESET=true` per environment before we deploy there.

We will run this test again before our first deployment to each environment.
