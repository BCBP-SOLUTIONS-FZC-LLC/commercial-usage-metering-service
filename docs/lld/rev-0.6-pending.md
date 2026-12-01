# LLD rev 0.6 — pending changes

The approved LLD (rev 0.5, 30 Nov 2026) is not edited during the build. Every change found while building P0–P8, and every change asked for by another team, is listed here. They are applied to `commercial-lld-usage-metering-service.md` as rev 0.6, for Commercial TL approval with the P3–P8 PR.

Each row names its source: the CHANGELOG entry, or a reply in `docs/contract-findings/`.

## Asked for by other teams

| # | LLD section | Change | Source |
|---|---|---|---|
| R-1 | §18.6 | Replace "Audit Log on `usage-audit-q` (all four types already filtered, HLD §9.1.1)" with "Audit Log on `usage-audit-q`, filtered to the three quota types (`EventType IN [TenantQuotaWarning, TenantQuotaExceeded, TenantQuotaRestored]`, Audit Log D-33)" | Audit Log reply, 1 Dec 2026 (`2026-12-01-audit-log-reply.md`) |
| R-2 | §13.4 | Add to the `UsagePeriodClosed` gate: "Audit Log has set the `usage-audit-q` filter (D-33) in that environment and confirmed it" | Same |
| R-6 | §7.1, §7.4 | The `entitlement-usage-q` SNS filter must match the wire type: `{"EventType":["tenant_entitlements_changed"]}`. A filter on `TenantEntitlementsChanged` (the LLD's name) would drop every message, leaving only the 15-minute resync | P4 contract check; Entitlements `domain/event.go:15`; confirmed by Entitlements' reply of 1 Dec 2026 (their AsyncAPI 1.7.0 gives the same filter) |
| R-7 | — (HLD) | The HLD may keep `TenantEntitlementsChanged` as the event's name, but should state that the wire type (envelope `type`, SNS `EventType`, Glue schema) is `tenant_entitlements_changed`. For the Commercial TL | Entitlements' reply, 1 Dec 2026 |
| R-8 | §5.4, §18.1.2 | UM-I2 `tokens_settled` is N, the amount reported to ENT-I3 in this call, not the amount covered. `503 SETTLEMENT_DISABLED` (B-33) is accepted by Entitlements. ENT-I3 answers once the drawdown commits; the recompute runs afterwards (Entitlements LLD 1.44) | Entitlements' reply, 1 Dec 2026 (`2026-12-01-entitlements-um-i2-p5-reply.md`) |
| R-9 | §7.2.4, §13.4 | Billing (LLD 0.79) confirms the contract and closes BL-OQ-24. Its upsert orders by `revision`, then envelope `time`. It stores `limits` as sent, `{}` included, and reads no key from it. Its consumer goes on per environment after Glue registration and Audit Log's `usage-audit-q` filter, and after `usage-billing-q` with its SNS filter exists (Commercial IaC) | Billing's reply, 1 Dec 2026 (`2026-12-01-billing-usage-period-closed-reply.md`) |
| R-3 | §7.2.5 or §18.6 | A new `usage-events` type that should be audited is handed off to Audit Log before it is published; they map it and widen the filter in the same release. A type that should not be audited needs nothing | Same |
| R-4 | §5.4, §8.4, §8.5, §18.1.1, §18.8 | ENT-I1 `state` is Entitlements' code set: `active, trial, grace_period, suspended, offboarded, provisioning`; `read_only` is never emitted; `state` changes no limit. Rendering: `active`, `trial`, `provisioning`, `grace_period` render; `suspended` is frozen; `offboarded` is not rendered. Replaces B-6 | Entitlements reply, 1 Dec 2026 (`2026-12-01-entitlements-reply.md`), Entitlements LLD 1.42 |
| R-5 | — (HLD) | **HLD v0.73 §5 still says `active \| read_only \| suspended`** (lines ~164, ~450, enum ~755), and the HLD wins over both LLDs. Needs an HLD revision from the Commercial TL. Until then this service also accepts `read_only` | Same |

## Found while building

| # | LLD section | Change | Phase (CHANGELOG) |
|---|---|---|---|
| B-1 | §4.4 | The platform libraries create their tables (`ApplySchema`); 000002 adds RLS and grants; `outbox_dead_letters` is included (missing from §4.2.12) | P1 |
| B-2 | §4.3 | Policy via `usage_current_tenant()`, which fails closed on an unset, malformed or nil-UUID tenant; `WITH CHECK` added; `pending_audit_entries` covered | P1 |
| B-3 | §10.1 | The migrate Job runs without an Istio sidecar | P1 |
| B-4 | §4.2.4 | `usage_counters.evaluated` (boolean, default false) | P2 |
| B-5 | §11.2 | Metric outcome `invalid` for `entitlements_requests_total` | P2 |
| B-6 | §5.4, §8.4, §8.5 | Superseded by R-4 | P2 |
| B-7 | §8.1, §7.4 | The feed has its own SQS batch consumer; a failed batch is left to the queue's own redrive (`maxReceiveCount`), not `SQS_MAX_RECEIVE_COUNT` | P3 |
| B-8 | §7.3.1 | Envelope forms accepted (plain or Glue-framed `data`; the envelope `tenant_id` must match every record); one invalid record sends its whole message to the DLQ | P3 |
| B-9 | §3.1, §4.3 | The api's outbox runner and its consumers (the inbox claims `processed_events`, which only `usage_system` writes) use the sysPool | P3, P4 |
| B-10 | §8.6 step 1 | Ingest moves an ended open period to `closing` (UP-1) | P3 |
| B-11 | §12 | `INGEST_WORKERS` added; `TASK_CLASS_MAP` defaults to empty; the outbox env names are the library's (`OUTBOX_POLL_INTERVAL`) | P3 |
| B-12 | §7.2.1 | Envelope `time` is the enqueue time inside the business transaction; `user_agent` can end in `/api` | P3 |
| B-13 | §11.2 | `ingest_rejected_total{reason="purged_tenant"}`; a failed batch has no metric of its own | P3 |
| B-14 | §7.5 | Consumers are listed as `x-subscribers`; the consumed channels arrive with P4 | P3 |
| B-15 | §4.2.1, §4.2.7, §7.3.2 | The sync request is `tenant_metering.sync_requested_at` (000003), not a `limit_sync_state` marker: a sync-state row needs a desired value, which exists only after the ENT-I1 read | P4 |
| B-16 | §4.2.8 | A `TenantQuotaRestored` to an unlimited limit is logged with `limit_value` 0 | P4 |
| B-17 | §8.4 step 5, §9.5 | On a leader change, applies left `submitted` are marked `superseded` and their rows sent again (idempotent upsert), instead of re-polling by `remote_revision` | P4 |
| B-18 | §8.4, §11.2 | `limit_render_latency_seconds` runs from `desired_at` (when the desired value last changed), not from the event's `computed_at` | P4 |
| B-19 | §8.4 step 1 | `RESYNC_RPS` spaces every ENT-I1 read of the worker. The resync picks tenants whose `tenant_metering` row hasn't changed in `RESYNC_INTERVAL` | P4 |
| B-20 | §8.3, §8.8 | A `window_reset` restore survives a later "exceeded" evaluation of the ended period (late trial-part usage); a `limit_raised` one does not | P4 |
| B-21 | §15.2 | The purge keeps a rendered target's `limit_sync_state` rows that may have reached an enforcement point, until the worker has removed the tenant there | P4 |
| B-22 | §8.4 step 6, §8.8 | A restore's headroom is judged against the open period's `used`; its `period_start` is the open period's. For the conversion that is the `conversion_split` period | P4 |
| B-23 | §7.3.2, §18.1.3 | `TenantEntitlementsChanged` arrives with type `tenant_entitlements_changed` (Entitlements' as-built name); both spellings are accepted. See R-6 for the filter | P4 |
| B-24 | §12 | `CEILING_UNLIMITED_SENTINEL` defaults to `unlimited`, the value Entitlements writes (`domain.QuotaCeilingUnlimited`, UM-OQ-14) | P4 |
| B-25 | §8.2, §8.8 | The ingress API counter is per calendar month, so after a conversion the paid part's API counter starts at the month's sample, not at zero | P4 |
| B-26 | §12 | The consumer queue URLs are required outside dev; removal from an enforcement point needs `FEATURE_LIMIT_RENDER`; the read-back rows of offboarded tenants are dropped either way | P4 |
| B-27 | §7.3.3 | Every lifecycle event is applied at its envelope `time`: `TenantSuspended.source` and `suspended_at` are not read; `TenantReactivated` without `source` is treated as operator | P4 |
| B-28 | §8.4 step 6, §8.4.1 step 6 | A restore is held while a sync of the tenant is pending; a conversion's `window_reset` restore needs a ceiling read back (tokens), or an ingress ack and an API sample (API requests), taken after `converted_at` | P4 review |
| B-29 | §8.4 step 1 | A sync request keeps the later of its times, so one arriving during a sync is not cleared by it. A failing tenant's request moves to the end of its backoff, and one pass of sync requests is bounded (10 s) | P4 review |
| B-30 | §8.4 step 3 | No `gateway_model_tier` desired value is written when ENT-I1 has no `model_tier` (no default is rendered, USG-INV-6) | P4 review |
| B-31 | §4.2, §4.4, §8.7 step 2 | Ingest lag reaches the api through `ingest_progress` (000004): each feed consumer upserts its lag, throttled to 5 s, and 0 on an empty receive. UM-I2 answers `INGEST_BEHIND` when the largest recent lag exceeds `SETTLEMENT_MAX_INGEST_LAG`, or no consumer polled in 2 min | P5 |
| B-32 | §4.2.1 | `tenant_metering.entitlements_read_at` (000004) dates the last ENT-I1 read, for `CLOSE_ENT_MAX_AGE` and UM-I2's 60 s refresh | P5 |
| B-33 | §5.4, §5.5, §12, §17 | With `FEATURE_ADDON_DRAWDOWN` off, UM-I2 answers `503 SETTLEMENT_DISABLED`, so Entitlements keeps the pack rather than expiring it unsettled. A new `errorCode` (add it to §17, and UM-I2 to §17's `TENANT_NOT_METERED` row) | P5 |
| B-34 | §9.4 | `late-usage-reclose` re-closes a period whose used + late + corrections differs from its latest `tokens_total` (exact, race-free) instead of tracking which records are included. A re-close keeps the `base_token_quota` and `addon_capacity` of the latest revision | P5 |
| B-35 | §8.6 step 1 | New-month periods are opened by the worker's sync, which the close requests for every tenant not offboarded, and by ingest, rather than by the close job | P5 |
| B-36 | §8.6 step 2 | One watermark wait per run, from the end of the closing periods' calendar month. The catch-up checks the queue too and records `ingest_complete` from it | P5 |
| B-37 | §8.6 step 6 | A month rollover's `window_reset` restore needs evidence from after the reset (extends B-28): a ceiling read back after it (tokens), an API sample after it (API requests). An unchanged budget is not re-applied, so no new ingress ack is required; a conversion also needs one | P5, P5 review |
| B-38 | §11.2 | The job counters (`period_close_duration_seconds`, `addon_settlements_total`, `addon_tokens_reported_total`, `late_records_total{beyond_window="true"}`) live in short-lived CronJob processes; P8 decides how they reach Prometheus. `periods_overdue` comes from the worker, which reads `PERIOD_OVERDUE_AFTER` too. Beyond-window late records are counted once: those ingested since the previous daily run | P5 |
| B-39 | §8.7 step 3 | UM-I2 first reports any settlement of the tenant still `pending` (same `request_id`). A drawdown that is rejected (non-retryable) also answers `503 ENTITLEMENTS_UNAVAILABLE`. Only `200` responses are stored for replay | P5 |
| B-40 | §8.6 steps 3 and 5, §9.5, §12 | `CLOSE_ENT_WAIT` (60 s) bounds the close's retries of a stale ENT-I1 read, once per run and shared by every tenant; after it the close uses the read it has. §9.5's "up to 30 min" is not used. The worker's new-month sync does not wait for `TenantEntitlementsChanged`: the sync re-reads ENT-I1 when the close's request is picked up, and the resync and the drawdown's own event re-read it again | P5 review |
| B-41 | §12, §18.1.2 | `ENTITLEMENTS_DRAWDOWN_TIMEOUT` (12 s) for ENT-I3: Entitlements recomputes the tenant (IAM call, 10 s timeout) before answering `201`. `ENTITLEMENTS_TIMEOUT` (2 s) stays for ENT-I1 | P5 contract check |
| B-42 | §8.7 step 2 | UM-I2 answers `503 INGEST_BEHIND` while the tenant has an ended period not yet closed (month boundary, conversion), so Entitlements expires the pack only after that period's close reported its add-on use. The lag check runs before the tenant check, so a tenant whose first usage is queued is never `TENANT_NOT_METERED` | P5 review |
| B-43 | §7.2.4 | With no ENT-I1 read, `limits` is `{}` (keys absent), never `null` values, which read as unlimited | P5 review |
| B-44 | §8.5, §4.2.6 | `S` counts `failed` settlements too: their tokens were reported and wait for the operator's re-drive with the same `request_id` (§20.4), so they are never reported again under a new one | P5 review |
| B-45 | §4.2.5, §9.4 | A re-close reports the `limits` and `entitlement_version` of the latest revision (the period's), not today's ENT-I1 read. It records `ingest_complete = true`. For a conversion's trial part closed after the conversion, the final API sample includes the paid part's requests (extends B-25) | P5 review |

## Known limits (no LLD change proposed)

- Usage that ingest counted between the conversion moment and the processing of `TenantConverted` stays in the trial part's counter. It is seconds of usage, and the paid part's ceiling is Entitlements' (ENT-D13e).
