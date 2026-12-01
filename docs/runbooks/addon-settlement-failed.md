# Add-on settlement failed (`UsageMeteringAddonSettlementFailed`, SEV-3)

Fires when an `addon_settlements` row is `failed`, or one has been `pending` for more than 30 minutes (gauges `addon_settlements_failed` and `addon_settlement_pending_max_age_seconds`). LLD §20.4, §18.1.2.

1. **Find the rows** (as `usage_system`; under RLS another role sees none). `last_error` and `response` hold the ENT-I3 problem body.
   ```sql
   SELECT tenant_id, period_start, seq, kind, request_id, tokens_reported, status, attempts, last_error, response, created_at
   FROM addon_settlements WHERE status <> 'recorded' ORDER BY created_at;
   ```
2. **`pending` for a long time:** Entitlements is unreachable or answering `409`, `5xx` or timeouts. The catch-up retries every hour with the **same** `request_id` (USG-INV-8). Check Entitlements' health; nothing to change here.
3. **`failed` with `400` (validation), `401`, `403`, `404` or `405`** (wrong path or method): a defect. Fix it and release, then reset the row to `pending` as a tracked change. Keep the same `request_id`; never edit `tokens_reported`.
   ```sql
   UPDATE addon_settlements SET status = 'pending', last_error = NULL
   WHERE tenant_id = $1 AND period_start = $2 AND seq = $3 AND status = 'failed';
   ```
   The next `period-close-catchup` sends it. The alert stays on until then (the reset row's age counts from `created_at`); to clear it sooner, run the catch-up by hand:
   ```bash
   kubectl -n commercial create job --from=cronjob/commercial-usage-metering-period-close-catchup catchup-manual-$(date +%s)
   ```
4. **A shortfall is not a failure.** Entitlements handles it in its runbook (ENT-D9/D11). If metering caused it, record a correction with UM-O4 and give its `correction_id` to the Entitlements operator as `disposition_ref` (B-54):
   - find the shortfall: `GET /api/v1/operator/quota-addon-shortfalls?status=open`;
   - record the correction: `POST /api/v1/operator/tenants/:id/usage/corrections` with `shortfall_ref`;
   - resolve it: `PATCH /api/v1/operator/tenants/:tenant_id/quota-addon-shortfalls/:shortfall_id` with `{"status": "resolved", "resolution": "metering_correction", "disposition_ref": "<correction_id>", "reason"}` and the current `If-Match`.
