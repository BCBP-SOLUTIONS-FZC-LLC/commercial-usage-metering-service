-- Rows of a later episode would collide with the old key: keep the first
-- episode's rows (the history the previous release wrote).
DELETE FROM quota_event_log WHERE episode > 0;
ALTER TABLE quota_event_log DROP CONSTRAINT quota_event_log_pkey;
ALTER TABLE quota_event_log DROP COLUMN episode;
ALTER TABLE quota_event_log ADD PRIMARY KEY (tenant_id, period_start, resource, event_type, limit_value);
