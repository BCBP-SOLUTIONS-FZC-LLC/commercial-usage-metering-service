# Database schema (P1, P4, P5, P6)

Database `usage`. Design: LLD §4. Migrations: `internal/adapter/outbound/postgres/migrations/`, applied by `postgres.MigrateSchema` (the `cmd/migrate` Helm hook, `make migrate` locally) as **usage_migrate**, which owns every domain object.

## Order of application (departs from LLD §4.4; LLD revision proposed)

1. `outbox.ApplySchema` → `outbox_events`, `outbox_dead_letters` (table `outbox_migrations`)
2. `inbox.ApplySchema` → `processed_events` (table `inbox_migrations`); one ledger per consumer name: the envelope queues and, since B-73, `gateway-usage-q` (claimed with `inbox.Store.ProcessBatch`, one statement per receive)
3. `auditoutbox.ApplySchema` → `pending_audit_entries` (its own migrations table)
4. Domain migrations (table `pgcommon_migrations`):
   - `000001_initial_schema`: enums, all §4.2 tables, RLS, grants, the `usage_events` partitions for the current month and the next three plus `usage_events_default`
   - `000002_platform_tables`: RLS on `pending_audit_entries` and the grants on the library tables
   - `000003_sync_requests` (P4): `tenant_metering.sync_requested_at`, the worker's ENT-I1 sync request (LLD rev 0.6 B-15)
   - `000004_close_inputs` (P5): `tenant_metering.entitlements_read_at`, and `ingest_progress`, global: `usage_app` S, `usage_system` S I U (B-31, B-32)
   - `000005_retention_and_reconciliation`: `usage_drop_event_partitions`, `reconciliation_runs.last_error`, `period_totals.late_tokens` and `trial_profile` (B-56, B-57, B-62, B-63)
   - `000006_render_applies_retention`: `GRANT DELETE ON render_applies TO usage_system` (the prune job)
   - `000007_hot_row_tuning`: `fillfactor` 70/80 and early autovacuum on `usage_counters`, `usage_periods`, `tenant_metering` (HOT updates on the ingest path; storage parameters only, B-81)
   - `000008_quota_event_episode`: `quota_event_log.episode` and the primary key `(…, limit_value, episode)` (B-82)

A migration on `origin/main` is never edited (the guard hook blocks it). Add `NNNNNN_<name>.{up,down}.sql`.

## Roles (LLD §4.1)

| Role | Created by | Use |
|---|---|---|
| `usage_app` | IaC (`scripts/init-db.sql` locally) | App pool, RLS enforced, tenant bound per transaction |
| `usage_system` | IaC | sysPool (BYPASSRLS): ingest, worker, jobs, the api's outbox runner, consumers and audit drainer, non-tenant operator routes (UM-O2, UM-O3, UM-O6, UM-O7). Only `internal/adapter/outbound/postgres/syspool` opens it; arch-lint keeps it out of `adapters_inbound` |
| `usage_migrate` | IaC | DDL. Owns the schema. Needs `CREATE` on schema `public` |

`btree_gist` is created by IaC (`init-db.sql` locally); 000001 re-declares it `IF NOT EXISTS`.

## RLS (extends LLD §4.3; LLD revision proposed)

`tenant_metering`, `usage_periods`, `usage_events`, `usage_counters`, `period_totals`, `addon_settlements`, `limit_sync_state`, `quota_event_log`, `usage_corrections` and `pending_audit_entries`: ENABLE and FORCE, policy `tenant_isolation` with `USING` and `WITH CHECK` `tenant_id = usage_current_tenant()`.

`usage_current_tenant()` returns `app.tenant_id` as a uuid, or NULL when it is unset, empty, malformed or the nil UUID. RLS therefore **fails closed**, and the nil UUID is never a tenant (HLD §11.4). `pending_audit_entries` also admits `platform_tenant` (`…00b1`) on write only (platform-audit README §2).

**Known limit:** RLS fails closed by returning no rows, not by raising an error. A repository that forgets to bind a tenant therefore reads empty data (a route answers `404`, never another tenant's rows). The repositories do not check for a bound tenant themselves; every app-pool route binds `:id` with `port.WithTenant`, and `test/postgres` runs them through the app pool.

The app pool binds the tenant through pgcommon (`set_config('app.tenant_id', …, true)`, PgBouncer mode). `postgres.AppPoolConfig` binds nothing for a context without a tenant or with the nil UUID.

## Grant matrix

`test/postgres` `TestGrants_MatchTheMatrix` pins this exactly; a missing **or extra** privilege fails.

| Table | usage_app | usage_system |
|---|---|---|
| `tenant_metering`, `usage_periods`, `usage_counters`, `limit_sync_state` | S I U | S I U D |
| `usage_events` | S | S I D (UE-2: never U) |
| `usage_events_default` | — | S (partition-missing check) |
| `period_totals` | S I | S I (USG-INV-9: never U, D) |
| `addon_settlements` | S I U | S I U (never D) |
| `quota_event_log` | S I | S I D |
| `usage_corrections` | S I, U(`applied_revision`) | S I, U(`applied_revision`) |
| `idempotency_records` | S I | S I D |
| `purged_tenants` | S | S I |
| `render_applies` | — | S I U D (000006: `processed-events-prune` deletes finished rows past 30 days) |
| `reconciliation_runs` | — | S I U |
| `reconciliation_findings`, `trial_usage_reports` | — | S I |
| `outbox_events` | I, S(`ordering_key`, `published_at`), USAGE on `outbox_events_ordering_seq` | S I U D, USAGE on the sequence |
| `outbox_dead_letters` | — | S I U D |
| `processed_events` | — (consumers claim on the sysPool) | S I D |
| `pending_audit_entries` | S I | S I U D (drainer) |

Functions: `usage_current_tenant()` EXECUTE to both roles; `usage_ensure_event_partitions(date, int)` and `usage_drop_event_partitions(date)` (000005), both SECURITY DEFINER, EXECUTE to `usage_system` only.

## Invariants enforced by the database

| Invariant | How |
|---|---|
| UP-1 one open period, no overlap | `uq_usage_periods_one_open` partial unique index; `usage_periods_no_overlap` EXCLUDE (gist) |
| `month` = month of `period_start` | CHECK |
| UE-1 dedupe key, stable partition | PK `(month, call_id)`; CHECK `month` = month of `occurred_at` |
| UE-2 insert-only events | no UPDATE grant |
| UE-3 missing partition | `usage_events_default` |
| TM-2 offboarded terminal | trigger `usage_offboarded_is_terminal` |
| `record_version`, `updated_at` | triggers `usage_bump_record_version`, `usage_set_updated_at` |
| PT-1, PT-3, USG-INV-9 | grants |
| PT-2 | CHECKs `addon_consumed ≤ addon_capacity`, `≥ addon_settled_mid` |
| USG-INV-8 | `addon_settlements.request_id` UNIQUE; `tokens_reported > 0`; `recorded` ⇔ `recorded_at` |
| §4.2.7 (ENT-D13), supports USG-INV-12 | `gateway_tokens` never has `applied_apply_id`; `render_applies.target <> 'gateway_tokens'`; `observed_*` only for `gateway_tokens` |

`usage_counters.evaluated` (P2) separates "never evaluated" from "evaluated as unlimited" (`evaluated_limit` NULL), which the §8.3 evaluation needs; LLD §4.2.4 lacks it (revision proposed).

Not in the database: TM-1 (`entitlement_version` only increases: a lower version is discarded, not an error) is enforced by the worker's ENT-I1 sync (P4); the UP-2/UP-3 transitions by the close job (P5).

## Periods opened by ingest (P3)

`PeriodFor` (sysPool) opens the tenant's calendar-month period on the first record, bounded by any adjacent period. When the month has already ended, the new period is created as `closing`. An ended `open` period is moved to `closing` before the next one is opened (UP-1). This departs from §8.6 step 1, where the close job does that move (LLD revision proposed).

A `closing` period still counts: ingest marks a record late only when its period is `closed` (§8.1 step 3, §9.4), so records in flight during the close watermark reach `used_tenant`.

The close job claims `closing` rows with `close_run_id IS NULL` as well as `open` rows past their end, and locks the counters `FOR UPDATE` in the close transaction (built in P5, see below).

## Limit path (P4)

- **Sync request:** `tenant_metering.sync_requested_at` is set by the consumers, by lifecycle events and by the resync, which picks tenants whose row hasn't changed in `RESYNC_INTERVAL`. The worker clears it when a sync that started after the request succeeds.
- **`limit_sync_state`:** one row per tenant and target. An unchanged desired value keeps its `desired_at` and attempts, and a target already holding it is acknowledged at the new version. A lower version never overwrites (USG-INV-7).
- **`frozen`:** the row is frozen while the tenant is not `active`, or while ENT-I1 says `suspended`.
- **`gateway_tokens`:** `acked_*` means the read-back equalled `desired_value`. `observed_value` and `mismatch_since` hold the last difference. The CHECKs of §4.2.7 keep it from ever being rendered.
- **Restores** are logged in `quota_event_log` with `limit_value` = the restore limit, or 0 for unlimited. A restore's limit is always above `used ≥ 0`, so 0 is unambiguous (B-16). `episode` (000008) is the number of restores logged for the (tenant, period, resource) when a row is written: the key is `(…, limit_value, episode)`, so Warning/Exceeded stay once per limit value within an episode and each restore opens the next (B-82).
- **Purge** keeps a rendered target's rows that may have reached an enforcement point, until the worker has removed the tenant there (B-21).

## Period close (P5)

- **Close transaction:** one per tenant period, under `pg_advisory_xact_lock(hashtext('usage:' || tenant))`, with the period and its counters locked `FOR UPDATE`. It inserts `period_totals`, inserts a pending `addon_settlements` row, enqueues `UsagePeriodClosed` and sets `closed`, all together.
- **`closed_at`** comes from the database clock (like `usage_events.ingested_at`).
- **Re-close detection is exact:** a closed period is re-closed when used + late + corrections differs from its latest `tokens_total` (B-34).
- **UM-I2** runs on the app pool with the tenant bound. It uses `usage_app` grants under RLS: S I U on `tenant_metering` (ENT-I1 refresh) and `usage_periods` (open period), S I U on `addon_settlements`, S I on `idempotency_records`, S on `ingest_progress`. The advisory lock needs no grant.

## Tenant and operator routes (P6)

- **App pool, path tenant bound** (UM-T1, UM-I1, UM-O1, UM-O4, UM-O5). Reads: `tenant_metering`, `usage_periods`, `usage_events` (late tokens, for a re-close), `usage_counters`, `period_totals`, `addon_settlements`, `limit_sync_state`, `usage_corrections`, `ingest_progress`. No migration was needed: the P1 grants cover every write.
- **UM-O4 on a closed period** runs the whole re-close on the app pool, in one transaction under the tenant advisory lock: `usage_corrections` I and U(`applied_revision`), `period_totals` I, `usage_periods` U, `addon_settlements` I, `outbox_events` I (`UsagePeriodClosed`), `pending_audit_entries` I (`commercial.usage.corrected`), `idempotency_records` S I; after commit, `addon_settlements` U when the `late_reclose` settlement is reported. A snapshot counts only late records ingested before `period_end + LATE_RECORD_REVISION_WINDOW` (B-46). `correction_id` is deterministic (B-46), and the insert is `ON CONFLICT (correction_id) DO NOTHING`.
- **UM-O5** sets `tenant_metering.sync_requested_at` under the sync lock; the worker does the rest.
- **UM-O7** is P6's one cross-tenant read: sysPool, `limit_sync_state` only. P7 adds UM-O2 and `trial-usage-report` (below).
- **`idempotency_records`** is global (no RLS): UM-O4 and UM-O5 put the tenant in the key (`<route>:<tenant_id>:<key>`, B-51); the non-tenant UM-O2 keys on `UM-O2:<key>` on the app pool with no tenant bound (no RLS on the table).
- **AL-5 (`pending_audit_entries`):** tenant entries from the app pool (RLS `WITH CHECK`); `platform_tenant` entries from the jobs, the worker and the api (UM-O2's run) on the sysPool. The api's drainer reads every row on the sysPool. `CheckEnqueueAccess` runs at startup in api, worker and jobs.

## Partitions

`usage_ensure_event_partitions(p_from, p_months)` creates `usage_events_YYYY_MM` for 1..24 months from `p_from`, idempotently. Creating a month whose rows already sit in `usage_events_default` fails.

**P7 (`000005`):** `usage_drop_event_partitions(p_before)` (SECURITY DEFINER, `search_path = pg_catalog, pg_temp`, EXECUTE to `usage_system` only) drops `usage_events_YYYY_MM` partitions whose whole month is before the cut-off, never the default partition, and refuses a cut-off later than three months ago. `partition-maintenance` ensures this month and the next three, drops past `RAW_USAGE_RETENTION_MONTHS` (13, minimum 4) with `lock_timeout` 5 s (the drop locks `usage_events` ACCESS EXCLUSIVE; a timeout fails the job and the next day retries), and counts `usage_events_default` (the worker exports the count as `partition_default_rows`). Moving rows out of the default partition is not automated (B-56).

## Reconciliation, trial report, pruning (P7)

- **All sysPool** (global tables, no RLS): UM-O2 and UM-O3 use `reconciliation_runs` S I U and `reconciliation_findings` S I, and read every tenant's `usage_events`; `trial-usage-report` reads `usage_periods`, `period_totals`, `tenant_metering`, `usage_events` (tokens by backend) and writes `trial_usage_reports` (S I; unique month, so a second run is a no-op).
- **`reconciliation_runs.last_error`** (new): why a run failed. A failed run, or one still `running` after twice `RECON_RUN_TIMEOUT`, restarts under its `run_id` via `ON CONFLICT (month, provider, source_ref) DO UPDATE … WHERE status = 'failed' OR (status = 'running' AND started_at < …)` (B-57). The month's `usage_events` sum runs with `statement_timeout` raised to `RECON_RUN_TIMEOUT` (`set_config(…, true)`); the api pool's default is 5 s.
- **AL-5:** both writers enqueue `commercial.cross_tenant_job.ran` (`platform_tenant`) in the result's transaction.
- **Prunes:** `outbox-prune` deletes published `outbox_events` past 8 days; `processed-events-prune` deletes `processed_events` past 14 days per consumer queue and `idempotency_records` past 24 h (B-60).
- **`period_totals.late_tokens`** (B-62): the late tokens each revision included; a re-close uses the larger of the window's sum and the latest revision's, so a dropped partition never lowers `tokens_total`.
- **Trial-ness** (B-63): the close derives `is_trial` from `tenant_metering.converted_at` (ends at or before it: trial; starts at or after: paid) and writes `period_totals.trial_profile` from `trial_profile`, or `last_trial_profile` (kept by `SaveEffectiveLimits` after conversion clears `trial_profile`).
