-- 000002_platform_tables — LLD §4.2.12, §4.4.
--
-- The platform libraries create their own tables before the domain migrations
-- run (postgres.MigrateSchema → outbox/inbox/auditoutbox ApplySchema, each with
-- its own migrations table): outbox_events, outbox_dead_letters,
-- processed_events, pending_audit_entries. What the libraries leave to the
-- adopter is here: RLS on pending_audit_entries and the grants.

DO $$
BEGIN
    IF to_regclass('public.outbox_events') IS NULL
       OR to_regclass('public.outbox_dead_letters') IS NULL
       OR to_regclass('public.processed_events') IS NULL
       OR to_regclass('public.pending_audit_entries') IS NULL THEN
        RAISE EXCEPTION '000002: a platform table is missing; run postgres.MigrateSchema (it applies the library schemas first)';
    END IF;
END
$$;

-- pending_audit_entries (platform-audit README §2). Tenant rows under RLS for
-- the app pool; rows for platform_tenant (…00b1) are admitted on write only.
-- The drainer runs on the sysPool (usage_system, BYPASSRLS).
ALTER TABLE pending_audit_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE pending_audit_entries FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON pending_audit_entries
    USING      (tenant_id = usage_current_tenant())
    WITH CHECK (CASE WHEN tenant_id = '00000000-0000-0000-0000-0000000000b1' THEN true
                     ELSE tenant_id = usage_current_tenant() END);   -- CASE, not OR

REVOKE ALL ON outbox_events, outbox_dead_letters, processed_events, pending_audit_entries FROM PUBLIC;

-- usage_app: enqueue events and audit entries in its business transaction,
-- nothing more. outbox_events has no RLS, so the app may not read it (another
-- tenant's payloads); the runner and every consumer's inbox claim run on the
-- sysPool. An ordered enqueue draws from outbox_events_ordering_seq and checks
-- for an unpublished event with the same key, which reads ordering_key and
-- published_at only: column grants, so no payload is readable.
GRANT INSERT                 ON outbox_events         TO usage_app;
GRANT SELECT (ordering_key, published_at) ON outbox_events TO usage_app;
GRANT USAGE ON SEQUENCE outbox_events_ordering_seq    TO usage_app;
GRANT SELECT, INSERT         ON pending_audit_entries TO usage_app;

-- usage_system: the outbox runner and prune, the inbox claim and prune, the
-- audit drainer (SELECT, INSERT, UPDATE, DELETE per platform-audit §4.3 rule 3).
GRANT SELECT, INSERT, UPDATE, DELETE ON outbox_events         TO usage_system;
GRANT SELECT, INSERT, UPDATE, DELETE ON outbox_dead_letters   TO usage_system;
GRANT SELECT, INSERT,         DELETE ON processed_events      TO usage_system;
GRANT SELECT, INSERT, UPDATE, DELETE ON pending_audit_entries TO usage_system;
GRANT USAGE ON SEQUENCE outbox_events_ordering_seq           TO usage_system;
