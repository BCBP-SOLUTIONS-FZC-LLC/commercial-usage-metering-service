ALTER TABLE usage_counters  RESET (fillfactor, autovacuum_vacuum_scale_factor, autovacuum_vacuum_threshold);
ALTER TABLE usage_periods   RESET (fillfactor, autovacuum_vacuum_scale_factor, autovacuum_vacuum_threshold);
ALTER TABLE tenant_metering RESET (fillfactor, autovacuum_vacuum_scale_factor, autovacuum_vacuum_threshold);
