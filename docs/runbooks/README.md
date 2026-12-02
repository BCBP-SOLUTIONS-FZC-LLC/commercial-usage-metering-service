# Runbooks — Usage & Metering

Operational runbooks for `commercial-usage-metering` (LLD §20). Each alert in `deploy/helm/templates/prometheusrule.yaml` links the runbook that handles it.

| Alert | Severity | Runbook |
|---|---|---|
| `UsageMeteringPeriodOverdue` | SEV-3 | [period-overdue](period-overdue.md) |
| `UsageMeteringLimitPropagationSlow`, `UsageMeteringLimitVersionDrift`, `UsageMeteringLimitRenderFailing`, `UsageMeteringRestoreHeld` | SEV-2 / SEV-3 | [limit-drift](limit-drift.md) |
| `UsageMeteringTokenCeilingMismatch`, `UsageMeteringTokenCeilingMissing` | SEV-2 / SEV-3 | [limit-drift](limit-drift.md#token-ceiling-mismatch-or-missing) |
| `CommercialPurchaseNotActive` (Billing's rule) | SEV-2 | [purchase-not-active](purchase-not-active.md) |
| `UsageMeteringAddonSettlementFailed` | SEV-3 | [addon-settlement-failed](addon-settlement-failed.md) |
| `UsageMeteringFeedSilent`, `UsageMeteringIngestLag`, `UsageMeteringDLQNotEmpty` | SEV-2 / SEV-3 | [feed-silent-or-ingest-lag](feed-silent-or-ingest-lag.md) |
| `UsageMeteringReconciliationDelta` | SEV-3 | [reconciliation-delta](reconciliation-delta.md) |
| `UsageMeteringPartitionMissing` | SEV-3 | [partition-missing](partition-missing.md) |
| `UsageMeteringContentInFeed` | SEV-2 (Security) | [feed-silent-or-ingest-lag](feed-silent-or-ingest-lag.md#content-in-the-feed) |
| `UsageMeteringCronJobFailed`, `UsageMeteringCronJobStale`, `UsageMeteringReplicasUnavailable`, `UsageMeteringWorkerNoLeader` | SEV-3 / SEV-2 | [jobs-and-workers](jobs-and-workers.md) |
| `UsageMeteringEntitlementsClientError`, `UsageMeteringOutboxBacklog` | SEV-3 | below |
| (no alert) Database loss, restore, replay | — | [backup-restore](backup-restore.md) |

## Ground rules

- **This service never enforces** (USG-INV-1), **never computes a limit** (USG-INV-2) and **never writes the token ceiling or the Gateway counters** (USG-INV-12). Never write `quota:tenant:*` or `quota:usage:*` by hand, and never edit an enforcement configuration by hand while `FEATURE_LIMIT_RENDER=true`.
- **Operator routes** need `platform_operator`. Mutations (UM-O2, UM-O4, UM-O5) need a `reason` and an `Idempotency-Key`; they are audited.
- **SQL in these runbooks runs as `usage_system`** (the sysPool DSN, `DATABASE_SYSTEM_URL`; BYPASSRLS), except `partition-missing`, which needs the schema owner. The tenant tables have FORCE ROW LEVEL SECURITY: as `usage_app` or `usage_migrate` with no tenant bound, a SELECT returns nothing and an UPDATE changes 0 rows, without an error.
- **Direct database changes** are a tracked change: a ticket, a second reviewer, and the exact SQL in the ticket.
- **Running a job by hand:** `kubectl -n commercial create job --from=cronjob/commercial-usage-metering-<job> <job>-manual-$(date +%s)`. Jobs are idempotent and resume.

## On-call and escalation (LLD §20.7)

Commercial on-call owns this service. Escalate by the failing component:

| Component | Escalate to |
|---|---|
| Usage feed, Gateway, AI token enforcement policy | AI team (LD-102) |
| Ingress API rate limits, gateway routing integration | Platform edge |
| Shared rate-limit Valkey availability (CD-60) | Platform Infrastructure |
| ENT-I1, ENT-I3, the token ceiling value | Entitlements |

## Short ones

**`UsageMeteringEntitlementsClientError`:** Entitlements answered a 4xx that is not `404 NOT_FOUND`. It's a defect in this service's Entitlements client: wrong path, method or body. Compare the failing call (logs, `route` label) with Entitlements' published contract, then fix and release. Settlements hit by it are `failed` ([addon-settlement-failed](addon-settlement-failed.md)).

**`UsageMeteringOutboxBacklog`:** more than 1,000 events wait in `outbox_events`. Check the api's logs for SNS or Glue errors and the IRSA role. Quota events and `UsagePeriodClosed` are delayed, not lost; they publish once the cause is fixed.
