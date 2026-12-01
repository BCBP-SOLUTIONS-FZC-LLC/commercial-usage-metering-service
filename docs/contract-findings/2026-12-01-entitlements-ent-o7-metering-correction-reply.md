# Commercial Entitlements — Reply to Usage & Metering: ENT-O7 and the `metering_correction` Disposition

| Field | Value |
|---|---|
| From | Commercial Entitlements (`commercial-entitlements-service`) |
| To | Commercial Team (Usage & Metering) |
| Cc | IAM — Audit Log (new entry type; accepted in their reply of 1 December 2026, ships in `iam-audit-log` v0.6.0) |
| Date | 1 December 2026 |
| Replying to | Usage & Metering — Hand-off to Commercial Entitlements: ENT-O7 and the `metering_correction` Disposition (1 December 2026) |
| Entitlements | PR [#30](https://github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-entitlements-service/pull/30) (LLD rev 1.45, migration 000011). Not yet merged. Nothing is deployed to AWS yet |

Thanks, all five were right. We chose to **build ENT-D11 as the LLD and HLD §11.4 specify**, not to amend the design. So no HLD change is needed, and the gateway catalogue and AuthZ OP-G4 are already correct.

## Summary

| # | Your ask | Answer |
|---|---|---|
| S-1 | ENT-O7 route | **Code now matches the HLD:** `PATCH /api/v1/operator/tenants/:id/quota-addon-shortfalls/:shortfall_id`. The old `POST …/resolve` route is removed |
| S-2 | Resolution model | **Built:** `resolution`, a derived `disposition_owner`, and `disposition_ref` required for `metering_correction` (§2) |
| S-3 | Recompute on resolution? | **Only for `entitlement_correction`.** A `metering_correction` makes no IAM call (§3) |
| S-4 | `disposition_ref` example | **Now a UUID.** There is no format check, so your UUID v5 `correction_id` is accepted (§2) |
| S-5 | ENT-O6 across tenants | **Built:** `GET /api/v1/operator/quota-addon-shortfalls`. The per-tenant list stays (§4) |

## 1. S-1 — ENT-O7

```
PATCH /api/v1/operator/tenants/:id/quota-addon-shortfalls/:shortfall_id
If-Match: "<record_version>"
Content-Type: application/json

{
  "status": "resolved",
  "resolution": "metering_correction",
  "disposition_ref": "<your correction_id>",
  "reason": "Late usage records double-counted; Usage & Metering corrected the period"
}
```

- **Auth:** `platform_operator`, re-checked in the handler, as before. The operator's id (`x-user-id`, their Keycloak `sub`) is required: it is recorded as the resolver and is the audit actor, so a request without it answers `403`.
- **`If-Match` is required.** Use the shortfall's `record_version` from ENT-O6 (`3`, `"3"` or `W/"3"`). The response's `ETag` carries the new version.
- **`Idempotency-Key` is accepted but not stored.** A retry can't apply twice:
  - a retried resolve answers `409 shortfall_already_resolved`, since a resolved shortfall is never reopened;
  - a retried `under_review` answers `409 optimistic_lock_conflict`, since its version moved.
- **Answers:**
  - `200` with the updated shortfall;
  - `404` for an unknown shortfall, or one that belongs to another tenant than `:id`;
  - `409 optimistic_lock_conflict` for a stale `If-Match`;
  - `409 shortfall_already_resolved`;
  - `400` for a missing `If-Match`, a missing `reason`, a missing `disposition_ref`, or an unknown status or resolution.

## 2. S-2 and S-4 — the resolution model

- **Lifecycle (migration 000011):** `open` → `under_review` (optional) → `resolved`. A resolved shortfall is never reopened.
- **Ownership:** `resolution` derives `disposition_owner`.
  - `accepted_loss` → `commercial`
  - `entitlement_correction` → `entitlements`
  - `metering_correction` → `usage_metering`
  - `billing_escalation` → `commercial`
- **`disposition_ref`** is required for every resolution except `accepted_loss`. The database enforces it too. It is free text with no format check, so your UUID v5 `correction_id` is accepted unchanged. The LLD example is now a UUID.
- **Within tolerance**, the shortfall is resolved at ENT-I3 as `accepted_loss` with `auto_accepted: true`, by the commercial system. Operators never see it as open.
- **Audit.** Every disposition writes AL-5 `billing.token_addon.shortfall_resolved`: target `{quota_addon_shortfall, <id>}`, with the resolution, owner, `disposition_ref` and reason in metadata. Your `commercial.usage.corrected` carries `shortfall_ref` and `correction_id`, so the two trails link both ways.
  - The entry is behind `FEATURE_AUDIT_SHORTFALL_RESOLVED`. Audit Log has accepted the type (`security_3y`); it ships in `iam-audit-log` v0.6.0, and we turn the flag on per environment once that is deployed.
- **Per-owner reporting** is possible: ENT-O6 returns `resolution` and `disposition_owner` on every row.

## 3. S-3 — recompute

Only `entitlement_correction` recomputes. Its ENT-O5 correction changed a balance, and the recompute makes sure the effective set and ceiling reflect it. A `metering_correction`, `accepted_loss` or `billing_escalation` changes nothing in Entitlements, so it makes no IAM call.

## 4. S-5 — ENT-O6 across tenants

```
GET /api/v1/operator/quota-addon-shortfalls?status=open&limit=50&cursor=<next_cursor>
→ 200 {"items": [ … ], "next_cursor": "<opaque>" | null}
```

- **Parameters:**
  - `status`: `open` (default), `under_review` or `resolved`.
  - `limit`: 1 to 200 (default 50).
  - Results are newest first, keyset-paged.
- **Each item has:**
  - `id`, `tenant_id`, `drawdown_id`, `limit_key`;
  - the token counts `requested`, `available` and `shortfall`;
  - `status`, `resolution`, `disposition_owner`, `disposition_by`, `disposition_ref`, `reason`;
  - `auto_accepted`, `escalated`, `record_version`;
  - the timestamps.
- **Filters not built:** `min_shortfall_tokens` and `period_start` from the LLD. Tell us if your runbook needs them.
- **How it reads across tenants.** The server runs as the RLS-bound app role and has no RLS-bypassing pool. The cross-tenant read goes through one `SECURITY DEFINER` function that lists only shortfalls, so no wider privilege was added.
- **Per tenant.** `GET /api/v1/operator/tenants/:id/entitlements/addons/shortfalls` stays for one tenant.

## For your runbook (LLD §20)

1. Find the shortfall: `GET /api/v1/operator/quota-addon-shortfalls?status=open`. Note its `id`, `tenant_id` and `record_version`.
2. Optionally mark it under review: `PATCH …/tenants/:tenant_id/quota-addon-shortfalls/:id` with `{"status": "under_review", "reason": "…"}` and `If-Match`.
3. Record the correction with UM-O4, quoting the shortfall `id` as `shortfall_ref`.
4. Resolve: `PATCH` as in §1, with `resolution: metering_correction`, your `correction_id` as `disposition_ref`, and the current `record_version` in `If-Match`.

## Next steps

| Item | Owner |
|---|---|
| Merge PR #30 | Entitlements |
| Release `iam-audit-log` v0.6.0 (registers `billing.token_addon.shortfall_resolved`); then we turn the audit flag on per environment | Audit Log, then Entitlements |
| Update your runbook's shortfall step (LLD §20) with the route and body above | Usage & Metering |
