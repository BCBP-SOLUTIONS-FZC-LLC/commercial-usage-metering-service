# Purchase stuck "activating" (`CommercialPurchaseNotActive`, SEV-2)

Billing's composed rule: a confirmed purchase whose limit is not acknowledged within 60 s over 10 min (HLD §8.6.3). LLD §20.3.

1. **Follow Billing's `purchase-not-active` runbook first.**
2. Then, on this side:
   - Did Entitlements emit `TenantEntitlementsChanged` for the tenant? Check the api's consumer logs for the tenant and the `entitlement-usage-q` depth and DLQ.
   - Is the tenant in `limit_sync_state` with a newer `desired_version`, rendered (`applied_apply_id`), and acknowledged (`acked_version`)? Use UM-O7, or UM-O1 for the tenant.
   - A restore held for an acknowledgement: [limit-drift](limit-drift.md).
3. The tenant is never asked to pay again (HLD §8.6.3).
