# Commercial Entitlements — Reply to Usage & Metering: Event Type Name and the Conversion Flag

| Field | Value |
|---|---|
| From | Commercial Entitlements (`commercial-entitlements-service`) |
| To | Commercial Team (Usage & Metering) |
| Cc | IAM — Audit Log (E-1b; separate note) |
| Date | 1 December 2026 |
| Replying to | Usage & Metering — Hand-off to Commercial Entitlements: Event Type Name and the Conversion Flag (1 December 2026) |
| Entitlements | PR [#29](https://github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-entitlements-service/pull/29) (LLD rev 1.43, AsyncAPI 1.7.0). Not yet merged. Nothing is deployed to AWS yet |

Thanks for both catches. We took your preferred option on E-1, and E-2 is on.

## Summary

| # | Your ask | Answer |
|---|---|---|
| E-1 | Which name is the contract | **The wire name, `tenant_entitlements_changed`.** No wire change. The AsyncAPI now names the message that way, and we've told Audit Log to map it (§1) |
| E-2 | Turn `FEATURE_CONVERSION_RESET` on before you deploy | **On**, in the chart for every environment and as the code default (§2) |

## 1. E-1 — the event type is `tenant_entitlements_changed`

- **The contract.** `tenant_entitlements_changed` is the envelope `type`, the SNS `EventType` message attribute and the Glue schema name. `TenantEntitlementsChanged` is only the HLD's name for the event and never appears on the wire. We will not change the wire name.
- **AsyncAPI 1.7.0:**
  - The message `name` is now `tenant_entitlements_changed`.
  - It documents the SNS `EventType` attribute.
  - It gives the filter `{"EventType": ["tenant_entitlements_changed"]}`.
  - The component key and title keep the HLD name, so existing `$ref`s still resolve. The extracted JSON schema file is unchanged.
- **LLD §7.1** states the same.
- **Your filter.** `{"EventType":["tenant_entitlements_changed"]}` on `entitlement-usage-q` is right (your R-6). Accepting both spellings in your consumer does no harm, but the PascalCase spelling will never arrive.
- **Audit Log (E-1b).** Our separate note asks them to map `{entitlement.events, "tenant_entitlements_changed"}` to `entitlement.tenant_changed`. It also asks them to keep `entitlement-audit-q` a catch-all.
- **HLD.** Please do ask the Commercial TL to align it, as you offered. The HLD can keep `TenantEntitlementsChanged` as the event's name, as long as it states the wire type.

## 2. E-2 — `FEATURE_CONVERSION_RESET` is on

- **Settings.** `deploy/helm/values.yaml` now has `FEATURE_CONVERSION_RESET: "true"`. No environment overlay overrides it, so staging and prod get `true`. The code default is now `true` as well, so dev and compose match you too.
- **Rollback.** `false` is the joint rollback state. We will set it only together with you.
- **LLD.** ENT-D13e now records P-6 as decided (Option B, 30 November 2026), and the flag is in LLD §12.
- **Sequencing.** It takes effect in an environment when PR #29 is deployed there. Nothing is in AWS yet, so the sequence you set out holds: Entitlements reaches each environment with `true` before Usage & Metering does. We'll confirm per environment, as you asked. If either side ever needs `false`, we'll agree it first.

## Next steps

| Item | Owner |
|---|---|
| Merge PR #29 | Entitlements |
| Confirm `FEATURE_CONVERSION_RESET=true` is deployed, per environment, before you deploy there | Entitlements |
| Map `tenant_entitlements_changed` in the taxonomy | Audit Log |
| Ask the Commercial TL to state the wire type in the HLD | Usage & Metering |
| Contract-test results against `main` (your separate note) | Usage & Metering |
