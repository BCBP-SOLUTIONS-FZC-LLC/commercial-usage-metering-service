# Usage & Metering — Hand-off to Frontend: Screen F2 (Usage) and UM-T1

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Frontend (product design, web engineering) |
| Date | 1 December 2026 |
| Checked | `frontend/frontend-product-screen-spec.md` v0.2 §F2 (lines 622–626); Billing LLD FE-10 ("activating" until the purchase is live) |
| Our side | UM-T1 `GET /api/v1/tenants/:id/usage` is built: phase P6, branch `feat/usage-metering-p3-p8`, commit `6a368e5`. Not deployed yet. Our LLD rev 0.5 §5.4; swagger at `/swagger/index.html` in dev |
| Severity | Low. Nothing is broken, but F2 lists one feature with no API behind it, and the add-on "activating" state isn't specified in the screen spec |
| Status | **Sent 1 Dec 2026, awaiting reply** |

## Summary

| # | Item | Ask |
|---|---|---|
| F-1 | UM-T1 is built; the spec still marks it **Proposed** | Mark it available and use the body below |
| F-2 | F2 asks for "history by period"; UM-T1 returns the current period only | Product and Frontend decide: drop it from Phase 1, or ask us for a tenant history route (needs an LLD and HLD change) |
| F-3 | The token add-on "activating" state (Billing FE-10) is not in F2 or F3 | Add it, using `activation` below |
| F-4 | Error and empty states | Handle the cases below |

## F-1 — UM-T1

**Request:** `GET /api/v1/tenants/:id/usage` through the ingress.
- Roles: `tenant_owner` or `tenant_admin`.
- `x-tenant-id` must equal `:id`.

**Response:**

```json
{
  "tenant_id": "3fa85f64-5717-4562-b3fc-2c963f66afa6",
  "period": {"start": "2026-11-01T00:00:00Z", "end": "2026-12-01T00:00:00Z", "kind": "monthly"},
  "model_tier": "standard",
  "resources": {
    "llm_tokens": {
      "used": 5400000, "limit": 6000000, "remaining": 600000, "unlimited": false, "status": "warning",
      "plan_quota": {"limit": 5000000, "used": 5000000},
      "addon": {"capacity": 1000000, "used": 400000, "balance_remaining": 600000, "settled_this_period": 0},
      "activation": {"entitlement_version": 43, "active_version": 43, "active": true}
    },
    "api_requests": {
      "used": 812004, "limit": 2500000, "remaining": 1687996, "unlimited": false,
      "rate_limit_rps": 50, "status": "ok", "sampled_at": "2026-11-30T09:41:00Z",
      "activation": {"entitlement_version": 43, "active_version": 43, "active": true}
    }
  },
  "freshness": {"as_of": "2026-11-30T09:41:12Z", "ingest_lag_seconds": 14}
}
```

**How each F2 element maps to the body:**

| F2 element | Field |
|---|---|
| Period start and end; reset date | `period.start`, `period.end`. The reset date is `period.end` (exclusive), 00:00 UTC on the 1st |
| 80 % and 100 % markers | `status`: `ok`, `warning` (≥ 80 %), `exceeded` (≥ 100 %), `unlimited`. Or compute from `used` / `limit` |
| Plan versus add-on split | `plan_quota`, `addon` (tokens only; absent when unlimited) |
| "Usage may lag a few minutes" | Show it when `freshness.ingest_lag_seconds` > 300. API requests are sampled; `sampled_at` says when |
| Unlimited | `limit: null`, `unlimited: true`. `null` always means unlimited |

**Mid-month conversion:** a trial that converts mid-month starts a new period at the conversion moment, with `kind: "conversion_split"` and usage from zero (Product's P-6). `period.start` is then not the 1st.

## F-2 — "History by period"

F2 lists "history by period", but no tenant route serves it:
- UM-T1 returns the current period only.
- Past months exist only on the operator route UM-O1, which a tenant token cannot call (`403`).

Adding a tenant history route is a design change: a new route in our LLD, plus the HLD and the gateway catalogue.

**Ask:** please decide with Product, either:
- **(a)** drop history from F2 for Phase 1; or
- **(b)** ask us for a route, saying how many months and which figures you need (closed totals per period, tokens and API requests).

We won't build it without that decision.

## F-3 — Add-on "activating" (Billing FE-10)

**What happens after a purchase:**
- After a tenant buys a token add-on pack, the new limit reaches the Model Gateway within seconds, normally.
- Billing's FE-10, and our LLD §5.4, expect the UI to show the purchase as **activating** until both of these hold:
  - `resources.llm_tokens.activation.active` is `true`;
  - `resources.llm_tokens.limit` has risen.
- Billing alerts if activation takes more than 60 seconds (HLD §8.6.3).

**The gap:** the screen spec has no add-on purchase or activation behaviour in F2 or F3.

**Ask:** add it, polling UM-T1, for example every 5 s for up to 2 minutes after the purchase confirms.

## F-4 — Error and empty states

| Answer | Meaning | Suggested UI |
|---|---|---|
| `404 TENANT_NOT_METERED` | No usage period yet, or limits not read yet (seconds after signup) | Zero usage; take the limits from Entitlements `GET /api/v1/tenants/:id/entitlements` |
| `403 INSUFFICIENT_ROLE` | Not an owner or admin | Hide the screen for other roles |
| `403 TENANT_MISMATCH` | `x-tenant-id` ≠ `:id` | A client defect |
| `503 DB_UNAVAILABLE` | Temporary | "Usage unavailable, retry"; usage enforcement is not affected |

Errors are RFC 9457 problem details with `errorCode`, like Billing and Entitlements.

## What happens next

- **Frontend:**
  - mark UM-T1 available (F-1);
  - decide F-2 with Product and tell us;
  - add the activation state (F-3).
- **Us:** we will tell you when UM-T1 is deployed to each environment. The gateway route for `/api/v1/tenants/:id/usage` is part of our deployment work (P8).
