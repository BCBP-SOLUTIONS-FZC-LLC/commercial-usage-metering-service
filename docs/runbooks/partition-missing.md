# Partition missing (`UsageMeteringPartitionMissing`, SEV-3)

Usage records fell into `usage_events_default`: their month had no partition (UE-3). `partition-maintenance` (01:00 UTC) normally creates this month and the next three, so this means the job has been failing, or records arrived with a timestamp far outside the expected months. B-56.

1. **Find out why.** Check the latest `partition-maintenance` logs, and which months the rows belong to:
   ```sql
   SELECT month, count(*) FROM usage_events_default GROUP BY month ORDER BY month;
   ```
   A month far in the past or future points to bad timestamps in the feed (compare with `MAX_FUTURE_SKEW`). Raise it with the AI team.
2. **Run `partition-maintenance` by hand** for the months it can create:
   ```bash
   kubectl -n commercial create job --from=cronjob/commercial-usage-metering-partition-maintenance pm-manual-$(date +%s)
   ```
   A month whose rows already sit in the default partition **cannot** be created (Postgres refuses), so its rows must move first.
3. **Move the rows** as a tracked change, as the schema owner (`usage_migrate`, the migrate DSN), in one transaction. Ingest blocks on the lock for its duration, so pick a quiet moment. Insert into the new **partition**, not into `usage_events`: the parent has FORCE ROW LEVEL SECURITY, so with no tenant bound an insert through it is refused even for the owner. The partitions and the detached default carry no RLS. `test/postgres` runs this block as `usage_migrate`.
   ```sql
   BEGIN;
   SET LOCAL lock_timeout = '5s';
   ALTER TABLE usage_events DETACH PARTITION usage_events_default;
   SELECT usage_ensure_event_partitions('<YYYY-MM-01>'::date, 1);
   INSERT INTO usage_events_<YYYY_MM> SELECT * FROM usage_events_default WHERE month = '<YYYY-MM-01>';
   DELETE FROM usage_events_default WHERE month = '<YYYY-MM-01>';
   ALTER TABLE usage_events ATTACH PARTITION usage_events_default DEFAULT;
   COMMIT;
   ```
4. The alert clears at the worker's next gauge refresh, once `usage_events_default` is empty.
