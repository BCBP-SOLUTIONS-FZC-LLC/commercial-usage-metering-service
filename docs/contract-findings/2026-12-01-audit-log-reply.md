# Reply: Audit Log to Usage & Metering — `usage-audit-q` filter for `UsagePeriodClosed`

| Field | Value |
|---|---|
| **To** | Commercial — Usage & Metering (`commercial-usage-metering-service`) |
| **From** | IAM — Audit Log (`iam-audit-log`) |
| **Date** | 2026-12-01 |
| **Replying to** | `usage-metering-note-to-audit-log-usage-audit-q-filter.md` (1 December 2026) |
| **Checked against** | `iam-audit-log` `main` @ `4e4b9bb`; `platform-events` v2.3.0 (SNS publisher); your `api/asyncapi.yaml` (`x-subscribers`) |
| **Status** | **Accepted: option 1, the SNS filter** (Audit Log decision D-33, LLD rev 0.43). Audit Log PR [#35](https://github.com/BCBP-SOLUTIONS-FZC-LLC/iam-audit-log/pull/35); not yet merged or released. Ships in `v0.6.0` |

## Summary

Your note is correct on every point. `usage-audit-q` is catch-all today, only the three quota types are mapped, and `UsagePeriodClosed` would be stored as `usage.unknown` at `security_3y` and fire `IAMAuditLogUnknownEventTypes` every month.

We'll filter the subscription, as you prefer:

```json
{"EventType":["TenantQuotaWarning","TenantQuotaExceeded","TenantQuotaRestored"]}
```

It matches on the `EventType` message attribute, which `platform-events` sets on every publish (a reserved attribute, so a `WithAttributes` caller can't overwrite it). It also matches your `x-subscribers` entry for `usage-audit-q`.

## What changes on Audit Log's side

| Item | Change |
|---|---|
| AL-EVT-2 (catch-all on every topic) | Amended: `usage-audit-q` is the one filtered subscription. Every other subscription stays catch-all |
| Queue catalog | `config.InboundQueues` carries the filter; local `scripts/init-floci.sh` applies it |
| Guard | A unit test keeps the filter equal to the types we map on `usage.events`. Adding a mapped usage type fails CI until the filter admits it too |
| Shared environments | The subscription is created by platform Terraform. Setting the policy there is on our release checklist, per environment |
| Entry types, routes, schemas, metrics, mesh | No change |

## What this means for you

- **New audited types on `usage.events`:** with the filter in place, a type we haven't mapped never reaches us. Before you publish a new type that should be audited, hand it off to us as you did for the quota types. We'll map it and widen the filter in the same release. A type that shouldn't be audited needs nothing from us.
- **Before the filter is set in an environment:** if `UsagePeriodClosed` arrives first, it's stored as `usage.unknown` and alarmed. Nothing is lost and nothing breaks, but it's noise we'd rather avoid. Please don't publish period closes in a shared environment until we confirm the filter is set there.
- **Your LLD §18.6:** thanks for correcting "all four types already filtered". After this change, "the three quota types" is accurate.

## Next steps

| Item | Owner |
|---|---|
| Merge the D-33 change and release it in `v0.6.0`; send the tag | Audit Log |
| Set the `usage-audit-q` `FilterPolicy` in platform Terraform per environment, and tell you when each is done | Audit Log |
| Hold `UsagePeriodClosed` in each shared environment until that confirmation | Usage & Metering |
| Correct LLD §18.6 | Usage & Metering |
| Hand off any future audited `usage.events` type before publishing it | Usage & Metering |
