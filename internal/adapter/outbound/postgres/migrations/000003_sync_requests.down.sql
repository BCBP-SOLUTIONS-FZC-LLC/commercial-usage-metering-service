DROP INDEX IF EXISTS idx_tenant_metering_sync_requested;
ALTER TABLE tenant_metering DROP COLUMN IF EXISTS sync_requested_at;
