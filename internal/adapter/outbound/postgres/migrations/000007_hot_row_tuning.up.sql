-- Every ingest batch upserts usage_counters and may update the same rows again
-- (quota state); usage_periods and tenant_metering are read and touched on the
-- same path. The default fillfactor of 100 leaves no room for HOT updates, so
-- each update writes a new tuple and an index entry. Leave 30 % free and
-- vacuum these small, hot tables early.
-- Additive and backward-compatible: only storage parameters change (SHARE UPDATE
-- EXCLUSIVE lock; existing pages are not rewritten).
ALTER TABLE usage_counters  SET (fillfactor = 70, autovacuum_vacuum_scale_factor = 0.01, autovacuum_vacuum_threshold = 100);
ALTER TABLE usage_periods   SET (fillfactor = 80, autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_threshold = 100);
ALTER TABLE tenant_metering SET (fillfactor = 80, autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_threshold = 100);
