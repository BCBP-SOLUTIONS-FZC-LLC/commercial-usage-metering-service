# LLD rev 0.6 — pending changes

The approved LLD (rev 0.5, 30 Nov 2026) is not edited during the build. Every change found while building P0–P8, and every change asked for by another team, is listed here. They are applied to `commercial-lld-usage-metering-service.md` as rev 0.6, for Commercial TL approval with the P3–P8 PR.

Each row names its source: the CHANGELOG entry, or a reply in `docs/contract-findings/`.

## Asked for by other teams

| # | LLD section | Change | Source |
|---|---|---|---|
| R-1 | §18.6 | Replace "Audit Log on `usage-audit-q` (all four types already filtered, HLD §9.1.1)" with "Audit Log on `usage-audit-q`, filtered to the three quota types (`EventType IN [TenantQuotaWarning, TenantQuotaExceeded, TenantQuotaRestored]`, Audit Log D-33)" | Audit Log reply, 1 Dec 2026 (`2026-12-01-audit-log-reply.md`) |
| R-2 | §13.4 | Add to the `UsagePeriodClosed` gate: "Audit Log has set the `usage-audit-q` filter (D-33) in that environment and confirmed it" | Same |
| R-4 | §5.4, §8.4, §8.5, §18.1.1, §18.8 | ENT-I1 `state` is Entitlements' code set: `active, trial, grace_period, suspended, offboarded, provisioning`; `read_only` is never emitted; `state` changes no limit. Rendering: `active`, `trial`, `provisioning`, `grace_period` render; `suspended` is frozen; `offboarded` is not rendered. Replaces B-6 | Entitlements reply, 1 Dec 2026 (`2026-12-01-entitlements-reply.md`), Entitlements LLD 1.42 |
| R-5 | — (HLD) | **HLD v0.73 §5 still says `active \| read_only \| suspended`** (lines ~164, ~450, enum ~755), and the HLD wins over both LLDs. Needs an HLD revision from the Commercial TL. Until then this service also accepts `read_only` | Same |
| R-3 | §7.2.5 or §18.6 | A new `usage-events` type that should be audited is handed off to Audit Log before it is published; they map it and widen the filter in the same release. A type that should not be audited needs nothing | Same |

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
| B-9 | §3.1 | The api's outbox runner uses the sysPool | P3 |
| B-10 | §8.6 step 1 | Ingest moves an ended open period to `closing` (UP-1) | P3 |
| B-11 | §12 | `INGEST_WORKERS` added; `TASK_CLASS_MAP` defaults to empty; the outbox env names are the library's (`OUTBOX_POLL_INTERVAL`) | P3 |
| B-12 | §7.2.1 | Envelope `time` is the enqueue time inside the business transaction; `user_agent` can end in `/api` | P3 |
| B-13 | §11.2 | `ingest_rejected_total{reason="purged_tenant"}`; a failed batch has no metric of its own | P3 |
| B-14 | §7.5 | Consumers are listed as `x-subscribers`; the consumed channels arrive with P4 | P3 |
