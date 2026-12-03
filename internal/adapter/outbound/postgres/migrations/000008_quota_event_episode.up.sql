-- quota_event_log was keyed (tenant, period, resource, event_type, limit_value),
-- so a limit that returned to an earlier value in a period (pack added, pack
-- expired, pack added again) found its Exceeded and its Restored already
-- logged: the Exceeded was dropped, and the Restored cleared restore_pending
-- without an event, so the AI team's quota-suspended runs were never resumed.
--
-- An episode ends at each TenantQuotaRestored: `episode` is the number of
-- Restored events already logged for the (tenant, period, resource) when a row
-- is written. USG-EVT-1 (at most one Warning and one Exceeded per limit value)
-- now holds within an episode; a Restored always opens the next one.
--
-- Backward-compatible with the previous release: it inserts without `episode`
-- (default 0) under ON CONFLICT DO NOTHING, which behaves as before.
ALTER TABLE quota_event_log ADD COLUMN episode integer NOT NULL DEFAULT 0 CHECK (episode >= 0);
ALTER TABLE quota_event_log DROP CONSTRAINT quota_event_log_pkey;
ALTER TABLE quota_event_log ADD PRIMARY KEY (tenant_id, period_start, resource, event_type, limit_value, episode);
