-- P4: the sync request marker (LLD §7.3.2, §8.4 step 1).
--
-- §7.3.2 has the entitlement consumer "upsert a limit_sync_state dirty
-- marker", but every limit_sync_state row needs a desired value, which exists
-- only after the worker has read ENT-I1. The request therefore lives on the
-- tenant: set by the consumers (TenantEntitlementsChanged, lifecycle events),
-- UM-O5 and the resync; cleared by the worker when a sync that started after
-- it succeeds (LLD rev 0.6, pending B-15).
ALTER TABLE tenant_metering ADD COLUMN sync_requested_at timestamptz;
CREATE INDEX idx_tenant_metering_sync_requested ON tenant_metering (sync_requested_at) WHERE sync_requested_at IS NOT NULL;
