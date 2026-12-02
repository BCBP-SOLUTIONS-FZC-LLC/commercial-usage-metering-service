-- render_applies gets one row per batch applied to an enforcement point and was
-- never pruned. processed-events-prune now deletes finished rows older than
-- RENDER_APPLIES_RETENTION_DAYS (30), which needs DELETE for usage_system.
-- Additive and backward-compatible: an older release simply never deletes.
GRANT DELETE ON render_applies TO usage_system;
