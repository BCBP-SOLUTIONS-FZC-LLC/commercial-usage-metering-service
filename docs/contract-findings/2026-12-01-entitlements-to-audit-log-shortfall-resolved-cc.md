# Commercial Entitlements — Hand-off to Audit Log: `billing.token_addon.shortfall_resolved`

| Field | Value |
|---|---|
| From | Commercial Entitlements (`commercial-entitlements-service`) |
| To | IAM — Audit Log (`iam-audit-log`) |
| Cc | Commercial Team (Usage & Metering) |
| Date | 1 December 2026 |
| Entitlements | PR [#30](https://github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-entitlements-service/pull/30) (LLD rev 1.45). Not yet merged. Nothing is deployed to AWS yet. The entry is behind `FEATURE_AUDIT_SHORTFALL_RESOLVED`, **off** |
| Checked | `iam-audit-log` `origin/main` @ `c89e2e5`: the taxonomy has no shortfall entry type |

We now record a formal disposition for every add-on shortfall (ENT-D11). The LLD has always said each one is audited, but no entry was written until now. Please register the entry type. We'll turn the flag on in an environment once your release with it is deployed there.

## The entry

| Field | Value |
|---|---|
| `entry_type` | `billing.token_addon.shortfall_resolved` |
| `action` | `shortfall_resolved` |
| `source_event_type` | `TokenAddonShortfallResolved` |
| `source_service` | `commercial-entitlements` |
| Actor | **Operator resolution (ENT-O7):** `{user, <operator sub>}`. **Auto-acceptance within tolerance (ENT-I3):** `{service_account, 00000000-0000-0000-0000-0000000000c1}` |
| Target | `{quota_addon_shortfall, <shortfall_id>}` |
| Tenant | The shortfall's tenant |
| Metadata | `limit_key`, `shortfall_tokens`, `tokens_requested`, `tokens_covered`, `resolution`, `disposition_owner`, `disposition_ref` (when set), `reason`, `auto_accepted`, `escalated` |
| Idempotency key | UUID v5 of `shortfall_resolved:<shortfall_id>`: one entry per shortfall, since a resolved shortfall is never reopened |
| Retention | We suggest `security_3y`, like the other `billing.token_addon.*` entries. Yours to set |

**`resolution` values:**

| `resolution` | `disposition_owner` |
|---|---|
| `accepted_loss` | `commercial` |
| `entitlement_correction` | `entitlements` |
| `metering_correction` | `usage_metering` |
| `billing_escalation` | `commercial` |

Moving a shortfall to `under_review` is not a disposition, so it writes no entry.

**Linking with Usage & Metering.** For a `metering_correction`, `disposition_ref` is Usage & Metering's `correction_id`. Their `commercial.usage.corrected` entry carries our shortfall id as `shortfall_ref`, so the two trails link both ways.

## Ask

1. Register `billing.token_addon.shortfall_resolved` with the shape above, and tell us the release.
2. Until then we keep the flag off, so nothing is parked on `422`.

## Next steps

| Item | Owner |
|---|---|
| Merge PR #30 | Entitlements |
| Register the type; send the release tag | Audit Log |
| Turn `FEATURE_AUDIT_SHORTFALL_RESOLVED` on per environment once that release is deployed there | Entitlements |
