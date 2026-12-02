# Backup, restore and recovery (LLD §9.5, §19.3, HLD §13.1)

What to restore, in which order, and what can be rebuilt. **Read the status of each statement:** the targets are from the HLD and LLD; the procedure steps are the standard RDS ones adapted to this service; nothing here has been rehearsed against a real environment (the service has never been deployed).

| Statement | Status |
|---|---|
| RTO 30 minutes, RPO 5 minutes | From the LLD (§9.5, HLD §13.1). A target, not a measured result |
| Database unavailable: every process answers `503` or stops consuming, queues hold messages | LLD §9.5 failure table |
| Code rollback is `helm rollback`; settlements already recorded in Entitlements are never reversed | LLD §19.3 |
| RDS automated backups and point-in-time restore, the retention window, the restore procedure below | **Platform's setting; not verified here.** Confirm the instance's backup retention and PITR with Platform Infrastructure before go-live |
| Replay from SQS after a restore | Depends on SQS retention (14 days, `LATE_RECORD_REVISION_WINDOW`'s source) and on the queue still holding the messages; not verified |

## What is authoritative and what is derived

| Data | Authoritative? | After a restore |
|---|---|---|
| `usage_events` | yes, insert-only | A restore to time T loses events after T. Re-ingest them from the feed (below); `(month, call_id)` makes a replay safe |
| `period_totals`, `addon_settlements`, `usage_corrections` | **yes, financial records** (kept indefinitely, CD-14) | Immutable by design. A restore to before a close loses that close; Billing and Entitlements hold the other side (`UsagePeriodClosed`, ENT-I3 drawdowns) and the deterministic `request_id` makes a re-run safe |
| `usage_counters` of an **open** period | derived | Rebuildable from `usage_events` (sum of `tokens_in + tokens_out` per payer for the period); the quota state re-evaluates on the next ingest or sample |
| `usage_counters` of a **closed** period | derived | Equal to the latest `period_totals` revision; never edited |
| `tenant_metering`, `limit_sync_state` | derived from Entitlements | Rebuilt by the worker's ENT-I1 sync (`RESYNC_INTERVAL`, or UM-O5 per tenant). `acked_*` starts empty, so renders and the ceiling read-back run again |
| `quota_event_log` | derived but once-only | A lost row can re-emit a warning or exceeded event for the same limit value: consumers must tolerate a duplicate |
| `outbox_events`, `processed_events` | transient | Unpublished outbox rows republish; a lost inbox row can re-apply an event, which every handler tolerates (the version guard, last-writer-wins on envelope time) |
| `idempotency_records` | transient (24 h) | A lost record lets a retried operator request run again; UM-O4 uses a deterministic `correction_id`, UM-O2 `RUN_EXISTS` |
| The rate-limit Valkey (`quota:*`) | **not ours** | Owned by Entitlements (ceilings) and the Rate Limit Service (counters). Never restore or write them from here (USG-INV-12) |

## Procedure

1. **Declare the incident and stop the writers you do not need.** Scale `ingest` to 0 (`kubectl -n commercial scale deployment/commercial-usage-metering-ingest --replicas=0`) so the queue holds the feed while the database is restored (messages are kept 14 days). Suspend the CronJobs (`kubectl -n commercial patch cronjob <name> -p '{"spec":{"suspend":true}}'` for each) so a close does not run against a half-restored database.
2. **Restore the database** with Platform Infrastructure (RDS point-in-time restore to a new instance, then repoint the DSNs in OpenBao: `DATABASE_URL` (PgBouncer), `DATABASE_SYSTEM_URL`, `MIGRATION_DATABASE_URL`). Pick the time just before the fault; record it (T).
3. **Check the schema version** matches the running image: `SELECT version, dirty FROM pgcommon_migrations;` (and the platform tables' migration tables). A `dirty` row means a migration was interrupted: stop and escalate. Run the migrate job if the image is newer.
4. **Check authoritative data around T:** the latest `period_totals` revision per tenant against Billing's received `UsagePeriodClosed` events, and `addon_settlements` (`pending` or `failed` rows) against Entitlements' ENT-I3 records. A close that happened after T is lost here but known downstream: re-run `period-close-catchup` (the same `request_id` makes the ENT-I3 call a no-op at Entitlements) and, if Billing already received the old revision, hand the discrepancy to Billing.
5. **Bring the processes back in order:** `api` (outbox, consumers), `worker` (resync rebuilds limits), then `ingest` scaled back up. The worker re-reads ENT-I1 for every tenant; watch `limit_version_drift` and `UsageMeteringTokenCeilingMismatch` settle.
6. **Re-ingest the gap (T to now).** If `ingest` stayed down, the queue still holds the feed after the restore point (it was never consumed): scale `ingest` up and it re-counts from where the restored database stands; duplicates are no-ops. If `ingest` ran past T before the restore, the messages were deleted: ask the AI team to replay the records for the window, or accept the loss and record it as a correction (UM-O4) after reconciliation (UM-O2). The DLQ (`gateway-usage-q-dlq`) holds only rejected messages, not the lost window.
7. **Resume the CronJobs** and run `period-close-catchup` once. Reconcile the affected month against the provider export (UM-O2) and record any difference with UM-O4 and a `reason`.
8. **Write it up:** T, what was lost, what was re-ingested, the corrections made, and the people told (Entitlements, Billing, the AI team).

## What not to do

- Do not edit `period_totals` rows to "fix" a restore; append a `usage_corrections` row (UM-O4).
- Do not write the rate-limit Valkey keys, and do not restore them.
- Do not delete `processed_events` to force a re-apply: the handlers are idempotent already, and clearing the inbox invites duplicate side effects.
- Do not run the close jobs until the schema version, the authoritative rows and the ingest watermark have been checked.
