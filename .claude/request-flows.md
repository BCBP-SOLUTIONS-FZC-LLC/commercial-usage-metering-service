# Request Flows, Concurrency and Retention

Condensed from LLD §8 and §9; the diagrams are in [`../ARCHITECTURE.md`](../ARCHITECTURE.md). Section numbers are the LLD's.

## 8.1 Usage ingest

1. The AI team's forwarder publishes one `ModelCallCompleted` envelope per Gateway call; `gateway-usage-q` receives it (raw delivery, `EventType` filter).
2. `events.NewSQSBatchConsumer` receives up to 10, decodes Glue framing, parses the envelope (malformed → DLQ), and calls `feed.Handler.HandleBatch`. The poll observer records lag, or lag 0 on a confirmed empty receive (UM-I2's "drained" signal); a failed receive records nothing.
3. `HandleBatch` decodes and validates each envelope's records (`IngestPolicy.Validate`); a reject becomes `BatchDeadLetter(reason)` (`content`, `decode`, `invalid`, `future_time_clamp`, `past_time_clamp`).
4. `port.BatchInbox.ProcessBatchOnce` claims the envelope ids (one statement); in that transaction `IngestService.IngestBatch` inserts `usage_events` (`ON CONFLICT (month, call_id) DO NOTHING RETURNING`), ensures the period, increments `usage_counters` in `(tenant_id, period_start, resource)` order, evaluates thresholds and enqueues events.
5. All accepted items are acknowledged after commit; a failure retries them (a deadlock or serialization failure re-runs the batch up to 3 times first); a non-UUID id is dead-lettered and the rest counted.
6. Rules: a duplicate adds nothing (USG-INV-3); `payer = platform` goes to `used_platform` only (USG-INV-4); a record whose period is `closed` is stored `late` and picked up by `late-usage-reclose`; an `offboarded` tenant's record is stored but raises no event; a purged tenant's record is dropped and counted.

**Ingest and close (USG-INV-3, USG-INV-5).** `PeriodFor` reads the period row `FOR SHARE` (5 s `lock_timeout`), so ingest waits for a close in flight and then sees `closed` (the record is stored late). Batch retries on deadlock, serialization failure and lock timeout use jittered backoff. A failed multi-message batch is applied message by message so one poison message is the only one retried. Records older than the period end plus `LATE_RECORD_REVISION_WINDOW` plus one day are rejected (`past_time_clamp`).

## 8.2 API request sampling

The worker reads `quota:usage:{tenant}:api_request_budget_monthly:{YYYY-MM}` for active tenants with a finite budget every `API_COUNT_SAMPLE_INTERVAL`; `used = max(previous, sample)` (a smaller sample is a reset or a lost key: logged, never applied downward). The close job takes a final sample of the previous month at 00:00:05 UTC.

## 8.3 Quota evaluation

Per touched `(tenant, period, resource)` with a finite limit `L`: `used ≥ L` → exceeded (a warning first if none was logged for `L`); `used ≥ 0.8·L` → warned. A raised limit above `used` after `exceeded` sets `restore_pending` (no new warning); a lowered limit re-evaluates against the new `L`; unlimited clears the state. Events are once-only per limit value within an **episode** (`quota_event_log` PK includes `episode`, the number of `TenantQuotaRestored` already logged; migration `000008`): a restore starts the next episode, so a limit that returns to an earlier value (pack, expiry, pack) is announced and restored again. Nothing blocks.

## 8.4 Limit propagation and the ceiling read-back

1. Trigger: `TenantEntitlementsChanged`, a lifecycle event, UM-O5, the month close, or the periodic resync (`RESYNC_INTERVAL`). Dirty tenants are debounced (`RENDER_DEBOUNCE`) and batched (`RENDER_BATCH_MAX`).
2. The worker (the advisory-lock leader) reads ENT-I1 (2 s). `404 NOT_FOUND` only means unknown/not yet computed; `ROUTE_NOT_FOUND` and `405` are client defects. A version lower than stored is discarded (USG-INV-7).
3. Targets: `gateway_tokens` is **check only**; `gateway_model_tier` and `ingress_api` are rendered (`FEATURE_LIMIT_RENDER`), applied in batches, then `Status(remote_revision)` is polled until active; `acked_*` records the result. A failure keeps the last acknowledged state (USG-INV-6).
4. Ceiling read-back (§8.4.1): `MGET` the published ceilings, compare with the expected `V + Sc`. Equal → acknowledged. Different or missing → telemetry (`ceiling_mismatch{kind}`, `ceiling_missing_max_age_seconds`), `mismatch_since` set, **nothing written** (USG-INV-12). A difference under `CEILING_MISMATCH_GRACE` is propagation. A token restore needs the read-back ceiling above `used`.
5. Restore: `TenantQuotaRestored` only when every target of the resource holds headroom (USG-INV-5).

## 8.5 Add-on accounting

`V` effective quota, `Bal` add-on balance, `Base = V − Bal`, `S` reported, `Sc` covered, `U` used. `L = V + Sc` (the published ceiling), `C = Bal + S`, `A = min(C, max(0, U − Base))`, `N = max(0, A − S)`, `addon_consumed = max(A, S)`. Base is taken at the moment of computation (UM-D1).

## 8.6 Monthly close

`period-close` (`0 0 1 * *` UTC), resumable by `usage_periods.status` and `close_run_id`; `period-close-catchup` (`5 * * * *`). Steps: mark ended `open` periods `closing`; final API sample; wait for the ingest watermark (`QueueInspector.Stats(...).Empty()`, at least `PERIOD_CLOSE_INGEST_GRACE` after the boundary, at most `PERIOD_CLOSE_MAX_WAIT`); per tenant, one transaction under `pg_advisory_xact_lock(hashtext('usage:'||tenant))`: totals, `period_totals` revision, `pending` `addon_settlements` if `N > 0`, `UsagePeriodClosed`, status `closed`; then ENT-I3 with the stored `request_id`; then the new-month render and `window_reset` restores; one AL-5 `commercial.cross_tenant_job.ran` per run in its own transaction. SLO: closed and the next opened within one hour; `UsageMeteringPeriodOverdue` at 65 minutes.

## 8.7 Mid-period settlement (UM-I2)

Entitlements' hourly `addon-expiry` calls UM-I2. `503 INGEST_BEHIND` if lag exceeds `SETTLEMENT_MAX_INGEST_LAG`; otherwise, under the tenant lock, refresh ENT-I1 if older than 60 s, compute `N`, write a deterministic `addon_settlements` row, call ENT-I3, answer `200 {tokens_settled}`. `N = 0` answers `200` without a call. Runs on the app pool with the tenant bound.

## 8.8 Trial to paid conversion

`converted_at` is the `TenantConverted` envelope `time`, the moment Entitlements resets at. With `FEATURE_CONVERSION_RESET=true` (it must equal Entitlements') the period splits there: a period ending at or before it is trial, one starting at or after it is paid; paid-part drawdowns carry `period_start = converted_at`.

## 8.9 Suspension, reactivation, offboarding, purge

Suspended: targets frozen (`limit_sync_state.frozen`), counting continues. Reactivated (`source=operator`): unfreeze, mark dirty; Billing's reactivation arrives as a `TenantEntitlementsChanged`. Offboarded: terminal (DB trigger). Purge (`TenantMembershipsPurged`): delete metering data, keep financial records, write a `purged_tenants` tombstone.

## 8.11 Reconciliation

UM-O2 reads Finance's CUR CSV (`RECON_SOURCE_BUCKET`, layout `RECON_CSV_COLUMNS`), compares per `backend` and day against `usage_events` through `PROVIDER_MODEL_MAP` (suffix `*` wildcards; unmapped models block the run); findings over `RECON_DELTA_PCT` (2 %) or `RECON_DELTA_TOKENS` (1,000,000) raise the alert. Runs in the api on the sysPool, bounded by `RECON_RUN_TIMEOUT`; `202` answers first; a failed or stale run restarts under its `run_id`.

## 8.12–8.13 Corrections and the trial report

UM-O4 appends `usage_corrections`; on a closed period the whole re-close (new revision, an extra settlement for a positive delta, a new `UsagePeriodClosed`) runs in one transaction with its AL-5 entry. `trial-usage-report` (daily) builds UM-O6 once every period of the month is closed.

## 9. Concurrency, idempotency, failure

| Concern | Mechanism |
|---|---|
| Concurrent ingest | row-level `UPDATE … SET used = used + $n` in key order; deadlock/serialization retry |
| Per-tenant add-on state | `pg_advisory_xact_lock(hashtext('usage:'||tenant))`, period and counters `FOR UPDATE` |
| One active worker | transaction-scoped advisory lock held by an open transaction |
| Usage record / consumed event / ENT-I3 / quota event / close / render / operator mutation | `(month, call_id)` · `(envelope id, consumer)` · `request_id` UUIDv5 · `quota_event_log` PK · `(tenant, period_start, revision)` · `desired_hash` vs `acked_hash` · `Idempotency-Key` |
| Ordering | SQS is unordered: ENT events by re-reading ENT-I1 and the version guard; lifecycle events last-writer-wins on envelope `time`; usage records commute |

Failure behaviour (Entitlements down, config API down, ceiling mismatch or missing, Valkey down, feed silent, database down, leader lost, close crash, ENT-I3 `4xx`, poison message, SQS unreachable): `../ARCHITECTURE.md` "Failure domains".

## 15. Data lifecycle

No prompt or response content, no user id, no email, no card data (USG-INV-10). Retention: `usage_events` partitions 13 months (`RAW_USAGE_RETENTION_MONTHS`, minimum 4) via `partition-maintenance`; `outbox_events` published rows 8 days; `processed_events` 14 days per consumer; `idempotency_records` 24 h; `period_totals` and settlements are financial records and are kept. Tenant purge: LLD §15.2.
