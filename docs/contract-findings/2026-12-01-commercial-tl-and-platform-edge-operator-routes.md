# Usage & Metering — Hand-off to the Commercial TL (HLD owner) and Platform Edge: Usage & Metering Operator Routes

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Commercial TL (Commercial HLD owner); Platform edge (gateway route catalogue) |
| Date | 1 December 2026 |
| Checked | Commercial HLD v0.73 (`commercial-hld-docs` @ `d0029eb`) §11.4, lines 1594–1595. `iam-authz-enrichment` `origin/main` @ `b71e3e6` (PR #50, AuthZ LLD 1.55 OP-G4). No Platform edge repository or `HTTPRoute` artifact was available to check |
| Our side | UM-O1, UM-O4, UM-O5 and UM-O7 are built: phase P6, branch `feat/usage-metering-p3-p8`, commit `6a368e5`. UM-O2, UM-O3 and UM-O6 come in phase P7. Our LLD rev 0.5 §5.3, §10.4 |
| Severity | Medium for go-live. Until the gateway routes exist on the `platform` provider, operators cannot reach UM-O3 to UM-O7 (a 404 at the edge) |
| Status | **Sent 1 Dec 2026, awaiting reply** |

## Summary

| # | To | Ask | Needed by |
|---|---|---|---|
| R-1 | Commercial TL | Add UM-O3 to UM-O7 to the HLD §11.4 operator route catalogue | Before Platform edge configures the routes |
| R-2 | Platform edge | Add all seven Usage & Metering operator routes to the gateway on the `platform` provider, and tell us the date per environment | Before Usage & Metering's first deployment with operator access |
| R-3 | Platform edge | Confirm the 30 November acceptance (our LLD rev 0.3) still stands with the paths below | With R-2 |

## The routes

All seven are under `/api/v1/operator/*`, the platform-realm token, and `platform_operator`:

| ID | Method and path | `x-tenant-id` | Built |
|---|---|---|---|
| UM-O1 | `GET /api/v1/operator/tenants/:id/usage?month=YYYY-MM` | `:id` | P6 |
| UM-O2 | `POST /api/v1/operator/usage/reconciliation-runs` | nil UUID | P7 |
| UM-O3 | `GET /api/v1/operator/usage/reconciliation-runs/:run_id` | nil UUID | P7 |
| UM-O4 | `POST /api/v1/operator/tenants/:id/usage/corrections` | `:id` | P6 |
| UM-O5 | `POST /api/v1/operator/tenants/:id/usage/limit-sync` | `:id` | P6 |
| UM-O6 | `GET /api/v1/operator/usage/reports/trial-usage?month=YYYY-MM` | nil UUID | P7 |
| UM-O7 | `GET /api/v1/operator/usage/sync-drift` | nil UUID | P6 |

**What the service checks itself (our LLD §10.4):**
- It re-checks `platform_operator` (membership in the comma-joined `x-tenant-roles`) and `x-user-id` before any database access.
- It requires `x-tenant-id == :id` on tenant routes and the nil UUID on the others.
- It requires `reason` on UM-O2, UM-O4 and UM-O5.

## R-1 — HLD §11.4

HLD v0.73 §11.4 lists only two Usage & Metering routes:
- `GET /api/v1/operator/tenants/:id/usage` (line 1594);
- `POST /api/v1/operator/usage/reconciliation-runs` (line 1595).

Our LLD §5.3 proposed UM-O3 to UM-O7 and said they "must be added to the IAM gateway route catalogue and AuthZ's OP-G4 test (UM-OQ-9)".

**AuthZ's half is done:** `iam-authz-enrichment` `b71e3e6` (PR #50) covers all seven routes, with the method, path and tenant/nil-UUID split above, in its unit and e2e tests.

**Ask:** add the five rows to §11.4 with these purposes:
- **UM-O3:** reconciliation run result and findings.
- **UM-O4:** record a metering correction (ENT-D11 `metering_correction`).
- **UM-O5:** force an ENT-I1 re-read and re-render for one tenant.
- **UM-O6:** trial usage report (UM-4).
- **UM-O7:** tenants whose acknowledged limit version lags.

## R-2 and R-3 — Gateway routes

**What we know:**
- Our LLD rev 0.3 records that Platform edge accepted UM-O3 to UM-O7 into the gateway catalogue on 30 November.
- We have no artifact to check against: no route file, no `HTTPRoute` and no date.

**Ask:**
1. Add the seven routes on the `platform` provider (CD-52), pointing at `http://commercial-usage-metering.commercial.svc:8080`.
2. Tell us per environment when they are live.
3. If the paths or the prefix differ from the table, tell us before you configure them.

## Also for the Commercial TL

While checking, we noticed that HLD §11.4 also differs from what Entitlements built for ENT-O6 and ENT-O7. We have sent Entitlements a separate note (`usage-metering-note-to-entitlements-ent-o7-metering-correction.md`). If they change their LLD instead of their code, §11.4 lines 1585–1586 need the same update.

## What happens next

- **Commercial TL:** update §11.4 (R-1).
- **Platform edge:** configure the routes, then reply with dates (R-2, R-3).
- **Us:** the P8 Helm chart adds the Istio AuthorizationPolicy and NetworkPolicy that admit the gateway on `/api/v1/operator/*` (our LLD §10.2). We will tell you when P7 adds UM-O2, UM-O3 and UM-O6.
