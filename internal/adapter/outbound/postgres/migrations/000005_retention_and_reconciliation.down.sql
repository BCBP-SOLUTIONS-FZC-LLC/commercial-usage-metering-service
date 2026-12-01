ALTER TABLE reconciliation_runs DROP COLUMN IF EXISTS last_error;
DROP FUNCTION IF EXISTS usage_drop_event_partitions(date);
