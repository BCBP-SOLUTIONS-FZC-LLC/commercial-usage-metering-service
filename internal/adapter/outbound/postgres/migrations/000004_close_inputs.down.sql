DROP TABLE IF EXISTS ingest_progress;
ALTER TABLE tenant_metering DROP COLUMN IF EXISTS entitlements_read_at;
