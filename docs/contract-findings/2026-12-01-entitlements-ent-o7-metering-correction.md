# Usage & Metering — Hand-off to Commercial Entitlements: ENT-O7 and the `metering_correction` Disposition

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Commercial Entitlements |
| Date | 1 December 2026 |
| Checked | `commercial-entitlements-service` `origin/main` @ `dc1a6d8`: `internal/adapter/inbound/http/router.go`, `internal/adapter/inbound/http/dto.go`, `internal/core/domain/shortfall.go`, `internal/core/service/addon.go`, `internal/adapter/outbound/postgres/migrations/000001_initial_schema.up.sql`, `docs/lld/commercial-lld-entitlements-service.md`. Commercial HLD v0.73 (`d0029eb`) §11.4 |
| Our side | UM-O4 (metering corrections) is built: phase P6, branch `feat/usage-metering-p3-p8`, commit `6a368e5`. Our LLD rev 0.5 §8.12 and the runbook use your ENT-O7 to close a shortfall as `metering_correction` |
| Severity | Low to medium. Nothing breaks on the wire, but a metering correction cannot be recorded the way ENT-D11 and your LLD describe, and the operator route in the HLD and both runbooks is not the one deployed |
| Status | **Answered, 1 Dec 2026:** all five accepted; ENT-D11 built as the LLD and HLD §11.4 specify (`PATCH …/quota-addon-shortfalls/:shortfall_id` with `If-Match`, `resolution` and derived `disposition_owner`; cross-tenant ENT-O6; recompute only for `entitlement_correction`; UUID example). In PR #30 (`feat/ent-d11-shortfall-resolution` @ `b4c6d25`, LLD 1.45, migration 000011), open and not merged; routes and `x-user-id` check verified at that head. Revised reply: ENT-O7 requires `x-user-id`; Audit Log accepted `billing.token_addon.shortfall_resolved` (ships in `iam-audit-log` v0.6.0). Reply: `2026-12-01-entitlements-ent-o7-metering-correction-reply.md` |

## Summary

| # | Item | Ask | Needed by |
|---|---|---|---|
| S-1 | ENT-O7's route in code differs from your LLD and HLD §11.4 | Align the code with the LLD, or amend the LLD and ask the Commercial TL to amend HLD §11.4 | Before the operator runbook for shortfalls is used |
| S-2 | ENT-O7's resolution model in code has no `metering_correction` and no `disposition_owner` | Implement ENT-D11 as your LLD specifies, or record the departure | Same |
| S-3 | Approving a shortfall triggers a recompute | Confirm whether a `metering_correction` should recompute | Same |
| S-4 | Your LLD's `disposition_ref` example is not a UUID | Use a UUID; ours is a UUID v5 | Any time |
| S-5 | ENT-O6 is per tenant in code, cross-tenant in the LLD and HLD | Align, or record the departure | Same as S-1 |

## How the two services meet

Your ENT-D11 (HLD v0.57) gives a shortfall above tolerance one of four dispositions. One of them, `metering_correction`, means Usage & Metering corrected the period. The operator flow:

1. The operator records the correction in Usage & Metering with UM-O4, `POST /api/v1/operator/tenants/:id/usage/corrections`, quoting your shortfall id as `shortfall_ref`.
2. We answer `201 {"correction_id": "<uuid>", "applied_revision": <int|null>}`.
3. The operator resolves the shortfall in Entitlements with ENT-O7, giving our `correction_id` as `disposition_ref`.

Step 3 is where your code and your design differ.

## S-1 — The route

| Source | ENT-O7 |
|---|---|
| Your LLD (lines 1303, 1697) and HLD v0.73 §11.4 (line 1586) | `PATCH /api/v1/operator/tenants/:id/quota-addon-shortfalls/:shortfall_id` |
| Your code (`router.go:187`, `:207`, `:215`) | `POST /api/v1/operator/tenants/:id/entitlements/addons/shortfalls/:shortfallId/resolve` |

**Effects:**
- The IAM gateway route catalogue and AuthZ OP-G4 follow the HLD.
- An operator following the HLD, or our runbook (LLD §20), calls a path that does not exist.

## S-2 — The resolution model

**Your LLD** (lines 988–1001, QAS-6 at line 1048, 1717–1723):
- `resolution` is one of `accepted_loss`, `entitlement_correction`, `metering_correction` or `billing_escalation`.
- `disposition_ref` is required for the last three.
- `disposition_owner` is derived from `resolution` (`usage_metering` for `metering_correction`).
- The AL-5 entry `billing.token_addon.shortfall_resolved` carries resolution, owner and `disposition_ref`.

**Your code:**
- `ResolveShortfallBody` (`dto.go:256`) takes `disposition: approve | reject` and an optional `disposition_ref` (`shortfall.go:25-26`).
- `disposition_ref` is required only on `approve` (`addon.go:538-540`).
- The table has `disposition`, `disposition_by`, `disposition_ref` and `disposition_note`, with no resolution or owner column (`000001_initial_schema.up.sql:237-241`).

**Effect:** a metering correction is recorded as a plain "approve". Nothing records that Usage & Metering owns it, so the per-owner reporting ENT-D11 asked for cannot be produced.

## S-3 — The recompute

Approving a shortfall calls `effectSvc.Recompute(..., CauseShortfallResolution)` (`addon.go:568-569`).

Your LLD says otherwise (line 1723): "No balance or usage change happens here … a usage correction is made in Usage & Metering". A `metering_correction` changes nothing in Entitlements, so the recompute looks unneeded.

**Ask:** please confirm whether a recompute is meant here. It does no harm, but it adds an IAM call to every resolution.

## S-4 — The `disposition_ref` example

Your LLD's example is `"disposition_ref": "um-correction-2026-11-tenant-0001"` (line 1709).

Our `correction_id` is a UUID v5 over the tenant and the operator's `Idempotency-Key` (our pending revision B-46). Your `TEXT` column accepts it, so nothing breaks.

**Ask:** please change the example to a UUID, so nobody adds a format check that refuses ours.

## S-5 — ENT-O6

| Source | ENT-O6 |
|---|---|
| Your LLD (line 1302) and HLD §11.4 (line 1585) | `GET /api/v1/operator/quota-addon-shortfalls`: across tenants |
| Your code (`router.go:214`, under `/tenants/:id/entitlements/addons`) | Per tenant |

**Effect:** your runbook's first step (LLD line 3079, `GET /api/v1/operator/quota-addon-shortfalls?status=open`) cannot find a shortfall without first knowing the tenant.

## What already matches

- **`disposition_ref`:** your `TEXT` column and optional `*string` accept our UUID `correction_id` unchanged.
- **Shortfall id:** your shortfall `id` is a UUID, and UM-O4 takes it as `shortfall_ref`, checking only that it is a UUID.
- **Audit:** our AL-5 entry `commercial.usage.corrected` carries `shortfall_ref` and `correction_id` in its metadata, so the two audit trails link in both directions.

## What happens next

- **On your side:**
  - Choose code or LLD for S-1, S-2 and S-5. If the LLD changes, ask the Commercial TL to update HLD §11.4.
  - Answer S-3.
  - Fix the example (S-4).
- **On our side:** once you reply, we will update our runbook's shortfall step (LLD §20) with the route and body you settle on.
