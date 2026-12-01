REVOKE ALL ON outbox_events, outbox_dead_letters, processed_events, pending_audit_entries FROM usage_app, usage_system;
REVOKE ALL ON SEQUENCE outbox_events_ordering_seq FROM usage_app, usage_system;
DROP POLICY IF EXISTS tenant_isolation ON pending_audit_entries;
ALTER TABLE pending_audit_entries NO FORCE ROW LEVEL SECURITY;
ALTER TABLE pending_audit_entries DISABLE ROW LEVEL SECURITY;
