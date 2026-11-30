-- Reverses 000001. Drops every domain object; the partitions go with usage_events.
DROP TABLE IF EXISTS purged_tenants, idempotency_records, trial_usage_reports,
    reconciliation_findings, reconciliation_runs, usage_corrections, quota_event_log,
    render_applies, limit_sync_state, addon_settlements, period_totals, usage_counters,
    usage_events, usage_periods, tenant_metering CASCADE;
DROP FUNCTION IF EXISTS usage_ensure_event_partitions(date, int);
DROP FUNCTION IF EXISTS usage_offboarded_is_terminal();
DROP FUNCTION IF EXISTS usage_set_updated_at();
DROP FUNCTION IF EXISTS usage_bump_record_version();
DROP FUNCTION IF EXISTS usage_current_tenant();
DROP TYPE IF EXISTS metering_state, render_target, quota_state, period_status, period_kind, usage_payer, usage_resource;
