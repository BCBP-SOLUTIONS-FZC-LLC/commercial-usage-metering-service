ALTER TABLE tenant_metering DROP COLUMN IF EXISTS last_trial_profile;
ALTER TABLE period_totals DROP COLUMN IF EXISTS trial_profile;
ALTER TABLE period_totals DROP COLUMN IF EXISTS late_tokens;
ALTER TABLE reconciliation_runs DROP COLUMN IF EXISTS last_error;
DROP FUNCTION IF EXISTS usage_drop_event_partitions(date);
