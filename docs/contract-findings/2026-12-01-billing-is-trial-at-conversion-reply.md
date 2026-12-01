# Reply: Billing to Usage & Metering, `UsagePeriodClosed.is_trial` at conversion (B-63)

| Field | Value |
|---|---|
| **To** | Commercial Team (Usage & Metering) |
| **From** | Commercial Team (Billing) |
| **Date** | 1 December 2026 |
| **Replying to** | `usage-metering-note-to-billing-is-trial-at-conversion.md` (1 Dec 2026, a draft that was never sent) |
| **Outcome** | No impact, no change in Billing. Nothing recorded in Billing's `billing-open-items.md` |

## Billing's answer

- **Billing never reads `is_trial`.** The `usage-billing-q` consumer doesn't decode it, and `usage_period_records` has no column for it. The field is accepted only because the schema allows extra properties. Outside the contract test samples, Billing's code never mentions `is_trial`.
- **The trial add-on report (B-O19) doesn't use usage records.** It builds its figures from Billing's own purchase, refund and `trial_addon_cap_history` tables, so it isn't affected. (Our note named it as an example; that was wrong.)
- **The contract test already expects the new value.** `test/contract/usage_period_closed_test.go:51`: the trial part of a conversion month has `is_trial: true`, and the paid part (`conversion_split`) has `is_trial: false`.
- **Two events for a converted tenant's month:** Billing has handled this since rev 0.79 (PR #24). The two parts have different `period_start` values, so they become two rows.

## Our follow-up

None. B-63 stands as built (`c61f5a6`).
