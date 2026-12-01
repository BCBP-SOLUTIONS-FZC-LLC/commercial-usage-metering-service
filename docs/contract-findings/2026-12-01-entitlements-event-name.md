# Usage & Metering — Hand-off to Commercial Entitlements: Event Type Name and the Conversion Flag

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Commercial Entitlements |
| Cc | IAM — Audit Log (item E-1b) |
| Date | 1 December 2026 |
| Checked | `commercial-entitlements-service` `origin/main` @ `e574af6` (PR #28 merged); `iam-audit-log` `origin/main` @ `c89e2e5` |
| Our side | Usage & Metering LLD rev 0.5, §7.3.2, §8.8 and §16.6. Built on branch `feat/usage-metering-p3-p8` (phase P4) |
| Status | **Answered, 1 Dec 2026:** E-1, the wire name `tenant_entitlements_changed` is the contract (their AsyncAPI 1.7.0, LLD 1.43). E-2, `FEATURE_CONVERSION_RESET=true` in their chart and code. Their branch `fix/um-event-name-conversion-reset` was not yet committed or merged when checked. Reply: `2026-12-01-entitlements-event-name-reply.md` |

Thank you for PR #28; we saw it merge. We will re-run our contract test against `main` and reply separately with the results, as promised. This note covers two other items.

## Summary

| # | Item | Severity | Needed by |
|---|---|---|---|
| E-1 | The event type on the wire is `tenant_entitlements_changed`, but your AsyncAPI names the message `TenantEntitlementsChanged`. Subscribers that filter or classify by the AsyncAPI name miss every event | **High** for anyone filtering; already visible in Audit Log | Before `entitlement-usage-q` and `entitlement-audit-q` carry traffic in a shared environment |
| E-2 | `FEATURE_CONVERSION_RESET` is `"false"` in your chart; ours is `true` (Product P-6) | **High** once both services are deployed | Before Usage & Metering is deployed to an environment |

## E-1 — One event, two names

**What's on `main`:**
- Your code emits type `tenant_entitlements_changed` (`internal/core/domain/event.go:15`). platform-events copies the type into the SNS `EventType` message attribute.
- Your `api/asyncapi.yaml` says `tenant_entitlements_changed` in the info block (line 7), but names the message `TenantEntitlementsChanged` (lines 163–164).
- Our LLD (§7.1) and the HLD use `TenantEntitlementsChanged` too.

**E-1a — subscription filters.**
- Every Commercial-owned queue gets an SNS filter on `EventType` (our LLD §7.1).
- A filter written from the AsyncAPI or HLD name, `["TenantEntitlementsChanged"]`, drops every message. `entitlement-usage-q` would then learn of changes only through our 15-minute resync, and nothing would raise an error.
- Our code accepts both spellings. We are recording that the filter for our queue must be `{"EventType":["tenant_entitlements_changed"]}` (LLD rev 0.6, R-6).

**E-1b — Audit Log classification (cc Audit Log).**
- `iam-audit-log` `internal/core/domain/taxonomy.go:377` maps `{entitlement.events, "TenantEntitlementsChanged"}` to `entitlement.tenant_changed`.
- `entitlement-audit-q` is a catch-all, so an event typed `tenant_entitlements_changed` matches no mapping. It is stored as `entitlement.unknown` at `security_3y` and raises `IAMAuditLogUnknownEventTypes`.

**Ask (yours to choose).** Which name is the contract?
- **If the wire name stays (our preference, since it is what is deployed):**
  - Set the AsyncAPI message `name` to `tenant_entitlements_changed`.
  - Tell Audit Log to map that name.
  - We will ask the Commercial TL to align the HLD.
- **If you change the wire name to `TenantEntitlementsChanged`:** tell us the release first. Our filter and Audit Log's mapping must change in the same window, and the Glue schema name changes with it (EC-2).

## E-2 — Conversion flag

**What's on `main`:**
- `deploy/helm/values.yaml:126` has `FEATURE_CONVERSION_RESET: "false"`.
- The code default is `false` (`cmd/server/main.go:373`). No environment overlay sets it.

**The rule.** Our LLD §8.8 (P-6 Option B, Product, 30 Nov 2026) says:
- Both services hold the same value.
- Entitlements turns it on first; that is safe alone while Usage & Metering is not deployed.
- Usage & Metering ships with `true`.

**What breaks if the values differ.** On `TenantConverted` we close the trial part at the envelope time and start the paid part at zero used. If you did not reset, the Gateway counter and the ceiling's `S` still carry the trial's usage. Two things follow:
- Our ceiling check reports a mismatch, `lower` or `higher`, for that tenant.
- A tenant who was out of tokens in the trial can receive `TenantQuotaRestored{cause: window_reset, detail: "conversion"}` while the Gateway still refuses it.

**Ask.**
- Turn `FEATURE_CONVERSION_RESET` on in each environment's values before we deploy there, and tell us when it is on per environment. We hold our deployment to match.
- If you prefer to leave it off for a while, say so. We would then deploy with `false` as the joint rollback state, and both services move to `true` together later.

## What we do in the meantime

- Our consumer accepts both spellings of the type.
- We won't deploy Usage & Metering to an environment until E-2 matches there. This is recorded in our repo rules.
- We'll reply with the contract-test results against `e574af6` in a separate note.
