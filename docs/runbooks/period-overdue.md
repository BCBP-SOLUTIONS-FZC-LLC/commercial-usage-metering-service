# Period overdue (`UsageMeteringPeriodOverdue`, SEV-3)

A usage period has not closed `PERIOD_OVERDUE_AFTER` (65 min) after its end. The SLO is that every period is closed and the next one opened within 1 h of 00:00 UTC on the 1st (LLD §11.1). LLD §20.1.

1. **Look at the jobs.** Check the logs of the latest `period-close` (on the 1st) and `period-close-catchup` (hourly at :05) runs:
   ```bash
   kubectl -n commercial get jobs -l usage.commercial/job=period-close-catchup --sort-by=.metadata.creationTimestamp
   kubectl -n commercial logs job/<job-name> -c job
   ```
   Then find the periods still not closed (as `usage_system`):
   ```sql
   SELECT tenant_id, period_start, period_end, status, close_run_id
   FROM usage_periods WHERE status <> 'closed' AND period_end < now() ORDER BY period_end;
   ```
   **Held on purpose?** In staging and prod `cronjobs.holdPeriodClose: true` suspends `period-close`, `period-close-catchup` and `late-usage-reclose` until Audit Log confirms the `usage-audit-q` filter (D-33), so this alert is expected after a month ends. Once Audit Log confirms, set it `false` and run the catch-up by hand (step 4). The hold is chart-only: do not run those jobs by hand, and do not apply a UM-O4 correction to a closed period, while it is on.
2. **Ingest lag high** (`UsageMeteringIngestLag` also firing): wait or scale `ingest` ([feed-silent-or-ingest-lag](feed-silent-or-ingest-lag.md)). The close waits for the feed to drain for at most `PERIOD_CLOSE_MAX_WAIT` (30 min), then closes with `ingest_complete=false`; late records re-close the period later (§9.4).
3. **Entitlements unreachable:** settlements stay `pending` and are retried by the catch-up with the same `request_id`. Periods still close (§9.5). If settlements stay pending, see [addon-settlement-failed](addon-settlement-failed.md).
4. **Database errors:** resolve them, then run the catch-up by hand. It resumes from `closing`:
   ```bash
   kubectl -n commercial create job --from=cronjob/commercial-usage-metering-period-close-catchup catchup-manual-$(date +%s)
   ```
5. The trial usage report for the month waits until every period is closed (B-61). It builds on the next daily run.
