# CronJobs and workers (`UsageMeteringCronJobFailed`, `UsageMeteringCronJobStale`, `UsageMeteringReplicasUnavailable`, `UsageMeteringWorkerNoLeader`)

Alerts on the workloads themselves, not on a business metric. They come from kube-state-metrics (CronJob, Job, Deployment) and, for the leader, from this service's own `commercial_usage_metering_worker_leader` gauge (1 on the worker that holds the lock, 0 on the others). Namespace below is `commercial`; adjust if `K8S_NAMESPACE` differs.

## `UsageMeteringCronJobFailed` (SEV-3)

A CronJob pod failed or hit its `activeDeadlineSeconds`. Jobs run with `backoffLimit: 0`, so a failed run is not retried by Kubernetes.

1. Find the failed Job and read why:
   ```bash
   kubectl -n commercial get jobs -l app.kubernetes.io/name=commercial-usage-metering --sort-by=.metadata.creationTimestamp
   kubectl -n commercial logs job/<job-name> --all-containers
   kubectl -n commercial describe job/<job-name>     # DeadlineExceeded, OOMKilled, image pull
   ```
2. What a failure means by job:
   - `period-close`, `period-close-catchup`, `late-usage-reclose`: money-relevant. `period-close-catchup` (hourly) resumes a crashed close, so one failure is usually self-healing; a second means a real fault. See [period-overdue](period-overdue.md).
   - `partition-maintenance`: the next months' partitions are not created. Not urgent for days, but see the stale alert below; the failure shows up later as [partition-missing](partition-missing.md).
   - `outbox-prune`, `processed-events-prune`: tables grow until a run succeeds.
   - `trial-usage-report`: the report for the month is built by a later run.
3. Fix the cause (an expired secret, Postgres unreachable, a bad `PUSHGATEWAY_URL` does not fail a job: it only logs), then run the job by hand. Jobs are idempotent and resume:
   ```bash
   kubectl -n commercial create job --from=cronjob/commercial-usage-metering-<job> <job>-manual-$(date +%s)
   kubectl -n commercial wait --for=condition=complete job/<job>-manual-<id> --timeout=30m
   ```
4. The alert clears when the failed Job ages out (`failedJobsHistoryLimit: 3`) or you delete it: `kubectl -n commercial delete job <failed-job>` once the cause is fixed and a manual run succeeded.

## `UsageMeteringCronJobStale` (SEV-3)

A daily maintenance job (`partition-maintenance`, `outbox-prune`, `processed-events-prune`, `trial-usage-report`) has not succeeded in 48 hours.

```bash
kubectl -n commercial get cronjob commercial-usage-metering-<job> -o wide      # SUSPEND, LAST SCHEDULE
kubectl -n commercial get cronjob commercial-usage-metering-<job> -o jsonpath='{.status.lastSuccessfulTime}{"\n"}{.spec.suspend}{"\n"}'
```

- **Suspended:** someone suspended it. Resume it (`kubectl patch cronjob ... -p '{"spec":{"suspend":false}}'`) or confirm the suspension is intended.
- **Not scheduled** (`LAST SCHEDULE` old, not suspended): the CronJob controller missed it, usually `startingDeadlineSeconds: 300` exceeded during a cluster incident. Run it by hand (above).
- **Failing:** follow the failed-run steps above.

## `UsageMeteringReplicasUnavailable` (SEV-2)

At least one of `commercial-usage-metering-api`, `-ingest` or `-worker` has had an unavailable replica for 10 minutes.

```bash
kubectl -n commercial get deploy,pods -l app.kubernetes.io/name=commercial-usage-metering
kubectl -n commercial rollout status deployment/commercial-usage-metering-<component> --timeout=1m
kubectl -n commercial describe pod <pod>              # probes, OOMKilled, scheduling
kubectl -n commercial logs <pod> -c <component> --previous
```

- **Readiness failing on every replica at once:** Postgres or PgBouncer is unreachable (the api pings both pools; ingest also probes `gateway-usage-q`). Pods are not restarted for that; check the database first.
- **Crash loop or OOMKilled:** read the previous logs; `GOMEMLIMIT` is set to 80 % of the memory limit, so an OOMKill means a genuine spike.
- **A stuck rollout:** `kubectl rollout undo` is safe for the image (migrations are additive and two-release backward-compatible), but check `helm history` first.
- Ingest down means the feed backs up in `gateway-usage-q` (messages are retained 14 days); the api down means UM-T1, the operator routes and the outbox stop. See [feed-silent-or-ingest-lag](feed-silent-or-ingest-lag.md).

## `UsageMeteringWorkerNoLeader` (SEV-2)

No worker has held the leader lock for 5 minutes: limits are not rendered, the token ceiling is not read back, API usage is not sampled and quota restores are not emitted. Counting (ingest) is unaffected.

1. Are the workers up? `kubectl -n commercial get pods -l app.kubernetes.io/component=worker`. If not, treat as the replicas alert above.
2. Is any session holding the lock? The lock is a transaction-scoped advisory lock held by an open transaction (`pg_try_advisory_xact_lock(hashtext('commercial-usage-metering:worker'))`):
   ```sql
   SELECT l.pid, a.state, a.xact_start, a.application_name, a.query
   FROM pg_locks l JOIN pg_stat_activity a USING (pid)
   WHERE l.locktype = 'advisory' AND l.objsubid = 1 AND l.granted;
   ```
   Other advisory locks exist (`usage:{tenant}` during a close), so match the holder to a worker pod: the leader's session runs `SELECT 1` every `LEADER_LEASE_TTL / 3` and its `application_name`/client address is a worker pod. Key check: `SELECT hashtext('commercial-usage-metering:worker');` equals `(classid::bigint << 32) | objid::bigint` read as a signed 64-bit value. A holder with an old `xact_start` whose pod no longer exists is a hung session behind PgBouncer. It is released when its backend ends. **Do not** `pg_terminate_backend` a session you cannot match to a worker pod without a second pair of eyes: terminating the live leader's session makes it lose the lease and a standby take over (safe, but it interrupts an in-flight apply).
3. If the workers are up but cannot reach Postgres, they cannot campaign: fix connectivity (`DATABASE_SYSTEM_URL`, PgBouncer, the network policy).
4. A restart is safe: `kubectl -n commercial rollout restart deployment/commercial-usage-metering-worker`. In-flight applies are re-polled by `remote_revision` (USG-INV-6, -7).

## What not to do

- Do not run a second copy of the worker outside the Deployment, or scale it past its replicas to "help": only the lock holder may render, and the lock is what keeps it single-author.
- Do not write `quota:tenant:*` or `quota:usage:*` to compensate for a missing render (USG-INV-12).
- Do not delete a failed `period-close` Job's data or edit `usage_periods` to make a close "complete"; use `period-close-catchup` and [period-overdue](period-overdue.md).
