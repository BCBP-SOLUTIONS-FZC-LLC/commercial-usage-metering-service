-- 000001_initial_schema — LLD §4.1 to §4.3.
--
-- Runs as usage_migrate (DDL only), which owns everything created here.
-- The roles usage_app (RLS) and usage_system (BYPASSRLS) are created by
-- platform IaC (locally by scripts/init-db.sql); this migration only grants.
-- A missing role fails the migration: that is a deployment error, not
-- something to skip.
--
-- Grants follow who writes what (LLD §4.3, §8, §15.2):
--   usage_app    tenant-scoped API work under RLS: UM-T1/UM-I1/UM-O1 reads,
--                UM-I2 settlement, UM-O4 corrections, UM-O5 limit sync. Never DELETE.
--   usage_system ingest, worker, jobs, non-tenant operator routes; deletes only
--                what the purge removes (§15.2) and what retention prunes.
-- Financial records are insert-only for every role (USG-INV-9, PT-1, PT-3):
-- period_totals has no UPDATE or DELETE grant at all; usage_corrections only
-- lets applied_revision be set; addon_settlements is never deleted.

-- btree_gist backs the no-overlap constraint on usage_periods (UP-1). It is a
-- trusted extension; in AWS the IaC creates it with the database, locally
-- scripts/init-db.sql does. IF NOT EXISTS makes this a no-op there.
CREATE EXTENSION IF NOT EXISTS btree_gist;

-- ── Enums (§4.1) ───────────────────────────────────────────────────────────
CREATE TYPE usage_resource AS ENUM ('llm_tokens', 'api_requests');
CREATE TYPE usage_payer    AS ENUM ('tenant', 'platform');
CREATE TYPE period_kind    AS ENUM ('monthly', 'conversion_split');
CREATE TYPE period_status  AS ENUM ('open', 'closing', 'closed');
CREATE TYPE quota_state    AS ENUM ('none', 'warned', 'exceeded');
CREATE TYPE render_target  AS ENUM ('gateway_tokens', 'gateway_model_tier', 'ingress_api'); -- gateway_tokens: read-back check only (§8.4.1)
CREATE TYPE metering_state AS ENUM ('active', 'suspended', 'offboarded');

-- ── RLS helper (§4.3) ──────────────────────────────────────────────────────
-- The tenant bound by pgcommon (set_config('app.tenant_id', …, true)).
-- Unset, empty, malformed or the nil UUID → NULL, so a policy compares with
-- NULL and admits no row: RLS fails closed. The nil UUID is never a tenant
-- (HLD §11.4). No exception block: a regex check keeps this cheap per row.
CREATE FUNCTION usage_current_tenant() RETURNS uuid
    LANGUAGE plpgsql STABLE PARALLEL SAFE
    SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v text := current_setting('app.tenant_id', true);
BEGIN
    IF v IS NULL
       OR v !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
       OR v = '00000000-0000-0000-0000-000000000000' THEN
        RETURN NULL;
    END IF;
    RETURN v::uuid;
END;
$$;
REVOKE ALL ON FUNCTION usage_current_tenant() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION usage_current_tenant() TO usage_app, usage_system;

-- ── Row triggers ───────────────────────────────────────────────────────────
CREATE FUNCTION usage_bump_record_version() RETURNS trigger
    LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    NEW.record_version := OLD.record_version + 1;
    RETURN NEW;
END;
$$;

CREATE FUNCTION usage_set_updated_at() RETURNS trigger
    LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    NEW.updated_at := now();
    RETURN NEW;
END;
$$;

-- TM-2: offboarded is terminal; a later event never moves a tenant back.
CREATE FUNCTION usage_offboarded_is_terminal() RETURNS trigger
    LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF OLD.state = 'offboarded' AND NEW.state <> 'offboarded' THEN
        RAISE EXCEPTION 'tenant_metering %: offboarded is terminal (TM-2)', OLD.tenant_id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;

-- ── 4.2.1 tenant_metering ──────────────────────────────────────────────────
CREATE TABLE tenant_metering (
  tenant_id              uuid PRIMARY KEY,
  state                  metering_state NOT NULL DEFAULT 'active',
  entitlement_version    bigint NOT NULL DEFAULT 0,      -- last ENT-I1 version read (TM-1)
  plan_code              text,                           -- labels and reports only
  is_trial               boolean NOT NULL DEFAULT false,
  trial_profile          text,
  model_tier             text,
  effective_limits       jsonb,                          -- last ENT-I1 limits object, verbatim
  addon_balance          bigint NOT NULL DEFAULT 0 CHECK (addon_balance >= 0),  -- ENT-I1 addon_balance; 0 when absent
  converted_at           timestamptz,                    -- TenantConverted envelope time (§8.8)
  last_lifecycle_time    timestamptz,
  record_version         bigint NOT NULL DEFAULT 1,
  created_at             timestamptz NOT NULL DEFAULT now(),
  updated_at             timestamptz NOT NULL DEFAULT now(),
  CHECK (entitlement_version >= 0)
);
CREATE TRIGGER tenant_metering_version  BEFORE UPDATE ON tenant_metering FOR EACH ROW EXECUTE FUNCTION usage_bump_record_version();
CREATE TRIGGER tenant_metering_updated  BEFORE UPDATE ON tenant_metering FOR EACH ROW EXECUTE FUNCTION usage_set_updated_at();
CREATE TRIGGER tenant_metering_terminal BEFORE UPDATE ON tenant_metering FOR EACH ROW EXECUTE FUNCTION usage_offboarded_is_terminal();

-- ── 4.2.2 usage_periods ────────────────────────────────────────────────────
CREATE TABLE usage_periods (
  tenant_id        uuid NOT NULL,
  period_start     timestamptz NOT NULL,     -- 1st 00:00 UTC, or the conversion moment
  period_end       timestamptz NOT NULL,     -- exclusive; next 1st 00:00 UTC
  month            date NOT NULL,            -- first day of the calendar month
  kind             period_kind NOT NULL DEFAULT 'monthly',
  status           period_status NOT NULL DEFAULT 'open',
  close_revision   int NOT NULL DEFAULT 0 CHECK (close_revision >= 0),
  closed_at        timestamptz,
  close_run_id     uuid,
  record_version   bigint NOT NULL DEFAULT 1,
  PRIMARY KEY (tenant_id, period_start),
  CHECK (period_end > period_start),
  CHECK (month = date_trunc('month', period_start AT TIME ZONE 'UTC')::date),
  -- UP-1: periods of a tenant never overlap.
  CONSTRAINT usage_periods_no_overlap
    EXCLUDE USING gist (tenant_id WITH =, tstzrange(period_start, period_end) WITH &&)
);
-- UP-1: at most one open period per tenant.
CREATE UNIQUE INDEX uq_usage_periods_one_open ON usage_periods (tenant_id) WHERE status = 'open';
CREATE INDEX idx_periods_open ON usage_periods (period_end) WHERE status <> 'closed';
CREATE TRIGGER usage_periods_version BEFORE UPDATE ON usage_periods FOR EACH ROW EXECUTE FUNCTION usage_bump_record_version();

-- ── 4.2.3 usage_events (partitioned by calendar month) ─────────────────────
CREATE TABLE usage_events (
  month           date NOT NULL,               -- partition key: calendar month of occurred_at (UTC)
  call_id         uuid NOT NULL,
  tenant_id       uuid NOT NULL,
  period_start    timestamptz NOT NULL,
  payer           usage_payer NOT NULL,
  task_class      text NOT NULL,
  model_profile   text NOT NULL,
  backend         text NOT NULL,
  capability      varchar(64),                 -- USG-INV-10: free text, 64 characters at most
  correlation_id  text,
  residency       text,
  tokens_in       bigint NOT NULL CHECK (tokens_in >= 0),
  tokens_out      bigint NOT NULL CHECK (tokens_out >= 0),
  occurred_at     timestamptz NOT NULL,
  ingested_at     timestamptz NOT NULL DEFAULT now(),
  late            boolean NOT NULL DEFAULT false,
  PRIMARY KEY (month, call_id),                -- UE-1: the dedupe key
  -- UE-1: month is derived from occurred_at, so a redelivered record always
  -- lands in the same partition and hits the same key.
  CHECK (month = date_trunc('month', occurred_at AT TIME ZONE 'UTC')::date)
) PARTITION BY RANGE (month);
CREATE INDEX idx_usage_events_tenant ON usage_events (tenant_id, occurred_at);
-- UE-3: a record for a month with no partition lands here and raises
-- UsageMeteringPartitionMissing.
CREATE TABLE usage_events_default PARTITION OF usage_events DEFAULT;
-- The partition-missing check counts rows here (UsageMeteringPartitionMissing).
GRANT SELECT ON usage_events_default TO usage_system;

-- UE-3: monthly partitions. SECURITY DEFINER so the partition-maintenance job
-- (usage_system) can add months without owning the table. Idempotent.
-- search_path is pg_catalog only and every table is schema-qualified: a
-- SECURITY DEFINER function must not resolve a name a caller could plant.
CREATE FUNCTION usage_ensure_event_partitions(p_from date, p_months int) RETURNS int
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    m       date;
    created int := 0;
    name    text;
BEGIN
    IF p_from IS NULL OR p_months IS NULL OR p_months < 1 OR p_months > 24 THEN
        RAISE EXCEPTION 'usage_ensure_event_partitions: months must be 1..24 (got %)', p_months;
    END IF;
    FOR i IN 0 .. p_months - 1 LOOP
        m := (date_trunc('month', p_from) + make_interval(months => i))::date;
        name := format('usage_events_%s', to_char(m, 'YYYY_MM'));
        IF to_regclass(format('public.%I', name)) IS NULL THEN
            EXECUTE format(
                'CREATE TABLE public.%I PARTITION OF public.usage_events FOR VALUES FROM (%L) TO (%L)',
                name, m, (m + interval '1 month')::date);
            created := created + 1;
        END IF;
    END LOOP;
    RETURN created;
END;
$$;
REVOKE ALL ON FUNCTION usage_ensure_event_partitions(date, int) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION usage_ensure_event_partitions(date, int) TO usage_system;

-- §4.4: the current month and the next three.
SELECT public.usage_ensure_event_partitions((now() AT TIME ZONE 'UTC')::date, 4);

-- ── 4.2.4 usage_counters ───────────────────────────────────────────────────
CREATE TABLE usage_counters (
  tenant_id            uuid NOT NULL,
  period_start         timestamptz NOT NULL,
  resource             usage_resource NOT NULL,
  used_tenant          bigint NOT NULL DEFAULT 0 CHECK (used_tenant >= 0),
  used_platform        bigint NOT NULL DEFAULT 0 CHECK (used_platform >= 0),
  calls                bigint NOT NULL DEFAULT 0 CHECK (calls >= 0),
  evaluated            boolean NOT NULL DEFAULT false,          -- false until first evaluated (§8.3); then evaluated_limit NULL = unlimited
  evaluated_limit      bigint,                                  -- NULL = unlimited (when evaluated)
  state                quota_state NOT NULL DEFAULT 'none',
  restore_pending      boolean NOT NULL DEFAULT false,
  restore_cause        text CHECK (restore_cause IN ('window_reset', 'limit_raised')),
  last_sampled_at      timestamptz,
  updated_at           timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, period_start, resource),
  FOREIGN KEY (tenant_id, period_start) REFERENCES usage_periods ON DELETE CASCADE
);
CREATE INDEX idx_counters_restore ON usage_counters (tenant_id) WHERE restore_pending;
CREATE TRIGGER usage_counters_updated BEFORE UPDATE ON usage_counters FOR EACH ROW EXECUTE FUNCTION usage_set_updated_at();

-- ── 4.2.5 period_totals (financial record, insert-only) ────────────────────
CREATE TABLE period_totals (
  tenant_id            uuid NOT NULL,
  period_start         timestamptz NOT NULL,
  revision             int NOT NULL CHECK (revision >= 1),
  period_end           timestamptz NOT NULL,
  kind                 period_kind NOT NULL,
  plan_code            text,
  is_trial             boolean NOT NULL,
  tokens_total         bigint NOT NULL CHECK (tokens_total >= 0),
  tokens_platform      bigint NOT NULL CHECK (tokens_platform >= 0),
  api_requests_total   bigint NOT NULL CHECK (api_requests_total >= 0),
  base_token_quota     bigint,                                  -- NULL = unlimited
  addon_capacity       bigint NOT NULL CHECK (addon_capacity >= 0),
  addon_consumed       bigint NOT NULL,
  addon_settled_mid    bigint NOT NULL CHECK (addon_settled_mid >= 0),
  limits               jsonb NOT NULL,
  entitlement_version  bigint NOT NULL,
  corrections_total    bigint NOT NULL DEFAULT 0,
  ingest_complete      boolean NOT NULL,
  close_run_id         uuid NOT NULL,
  closed_at            timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, period_start, revision),
  -- PT-2
  CONSTRAINT period_totals_addon_within_capacity CHECK (addon_consumed <= addon_capacity),
  CONSTRAINT period_totals_addon_covers_mid      CHECK (addon_consumed >= addon_settled_mid)
);

-- ── 4.2.6 addon_settlements ────────────────────────────────────────────────
CREATE TABLE addon_settlements (
  tenant_id        uuid NOT NULL,
  period_start     timestamptz NOT NULL,
  seq              int NOT NULL CHECK (seq >= 1),
  kind             text NOT NULL CHECK (kind IN ('pack_expiry', 'period_close', 'late_reclose')),
  request_id       uuid NOT NULL UNIQUE,      -- UUID v5; ENT-I3 idempotency key (USG-INV-8)
  tokens_reported  bigint NOT NULL CHECK (tokens_reported > 0),
  tokens_covered   bigint CHECK (tokens_covered >= 0),
  status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'recorded', 'failed')),
  response         jsonb,
  attempts         int NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  last_error       text,
  created_at       timestamptz NOT NULL DEFAULT now(),
  recorded_at      timestamptz,
  PRIMARY KEY (tenant_id, period_start, seq),
  CHECK ((status = 'recorded') = (recorded_at IS NOT NULL))
);
CREATE INDEX idx_settlements_pending ON addon_settlements (created_at) WHERE status = 'pending';

-- ── 4.2.7 limit_sync_state, render_applies ─────────────────────────────────
CREATE TABLE limit_sync_state (
  tenant_id            uuid NOT NULL,
  target               render_target NOT NULL,
  desired_version      bigint NOT NULL,
  desired_value        jsonb NOT NULL,
  desired_hash         bytea NOT NULL,
  desired_at           timestamptz NOT NULL,
  applied_apply_id     uuid,                    -- never set for gateway_tokens (check target)
  acked_version        bigint,
  acked_hash           bytea,
  acked_at             timestamptz,
  observed_value       jsonb,                   -- gateway_tokens only
  observed_at          timestamptz,
  mismatch_since       timestamptz,             -- gateway_tokens only
  frozen               boolean NOT NULL DEFAULT false,
  attempts             int NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  last_error           text,
  PRIMARY KEY (tenant_id, target),
  -- §4.2.7 (ENT-D13): the token ceiling is checked, never rendered (supports USG-INV-12).
  CONSTRAINT limit_sync_gateway_tokens_not_rendered CHECK (target <> 'gateway_tokens' OR applied_apply_id IS NULL),
  CONSTRAINT limit_sync_observed_only_for_tokens CHECK (
    target = 'gateway_tokens' OR (observed_value IS NULL AND observed_at IS NULL AND mismatch_since IS NULL))
);
CREATE INDEX idx_sync_pending ON limit_sync_state (desired_at) WHERE acked_hash IS DISTINCT FROM desired_hash;

CREATE TABLE render_applies (                 -- global (no RLS)
  apply_id         uuid PRIMARY KEY,
  target           render_target NOT NULL CHECK (target <> 'gateway_tokens'),
  tenant_count     int NOT NULL CHECK (tenant_count >= 0),
  remote_revision  text,
  status           text NOT NULL CHECK (status IN ('submitted', 'acknowledged', 'failed', 'superseded')),
  submitted_at     timestamptz NOT NULL DEFAULT now(),
  acknowledged_at  timestamptz,
  error            text
);

-- ── 4.2.8 quota_event_log ──────────────────────────────────────────────────
CREATE TABLE quota_event_log (
  tenant_id      uuid NOT NULL,
  period_start   timestamptz NOT NULL,
  resource       usage_resource NOT NULL,
  event_type     text NOT NULL CHECK (event_type IN ('TenantQuotaWarning', 'TenantQuotaExceeded', 'TenantQuotaRestored')),
  limit_value    bigint NOT NULL,
  used           bigint NOT NULL,
  cause          text,
  event_id       uuid NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, period_start, resource, event_type, limit_value),
  CHECK ((event_type = 'TenantQuotaRestored') OR cause IS NULL)
);

-- ── 4.2.9 usage_corrections (append-only) ──────────────────────────────────
CREATE TABLE usage_corrections (
  correction_id    uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL,
  period_start     timestamptz NOT NULL,
  resource         usage_resource NOT NULL,
  delta            bigint NOT NULL CHECK (delta <> 0),
  reason           text NOT NULL CHECK (btrim(reason) <> ''),
  shortfall_ref    uuid,
  reconciliation_finding_id uuid,
  operator_id      uuid NOT NULL,
  applied_revision int CHECK (applied_revision >= 1),
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_corrections_period ON usage_corrections (tenant_id, period_start);

-- ── 4.2.10 reconciliation (global) ─────────────────────────────────────────
CREATE TABLE reconciliation_runs (
  run_id          uuid PRIMARY KEY,
  month           date NOT NULL,
  provider        text NOT NULL,
  source_ref      text NOT NULL,
  source_kind     text NOT NULL CHECK (source_kind IN ('cur', 'manual')),
  status          text NOT NULL CHECK (status IN ('running', 'completed', 'failed')),
  ingested_tokens bigint, provider_tokens bigint, delta_tokens bigint, delta_pct numeric(7,4),
  requested_by    uuid NOT NULL,
  reason          text NOT NULL CHECK (btrim(reason) <> ''),
  started_at      timestamptz NOT NULL DEFAULT now(),
  completed_at    timestamptz,
  UNIQUE (month, provider, source_ref)
);
CREATE TABLE reconciliation_findings (
  finding_id      uuid PRIMARY KEY,
  run_id          uuid NOT NULL REFERENCES reconciliation_runs,
  dimension       text NOT NULL CHECK (dimension IN ('backend', 'backend_day', 'unmapped_model')),
  key             text NOT NULL,
  ingested_tokens bigint NOT NULL, provider_tokens bigint NOT NULL, delta_tokens bigint NOT NULL,
  over_threshold  boolean NOT NULL
);
CREATE INDEX idx_findings_run ON reconciliation_findings (run_id);

-- ── 4.2.11 trial_usage_reports (global) ────────────────────────────────────
CREATE TABLE trial_usage_reports (
  month          date PRIMARY KEY,
  generated_at   timestamptz NOT NULL DEFAULT now(),
  rows           jsonb NOT NULL,
  thresholds     jsonb NOT NULL,
  job_run_id     uuid NOT NULL
);

-- ── 4.2.13 idempotency_records, purged_tenants (global) ────────────────────
CREATE TABLE idempotency_records (
  key            text PRIMARY KEY,            -- "<route id>:<Idempotency-Key>"
  request_hash   bytea NOT NULL,
  status_code    int NOT NULL,
  response       jsonb NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now()   -- pruned after 24 h
);
CREATE INDEX idx_idempotency_created ON idempotency_records (created_at);

CREATE TABLE purged_tenants (
  tenant_id      uuid PRIMARY KEY,
  purged_at      timestamptz NOT NULL DEFAULT now()
);

-- ── 4.3 Row-Level Security ─────────────────────────────────────────────────
DO $$
DECLARE
    t text;
BEGIN
    FOREACH t IN ARRAY ARRAY[
        'tenant_metering', 'usage_periods', 'usage_events', 'usage_counters', 'period_totals',
        'addon_settlements', 'limit_sync_state', 'quota_event_log', 'usage_corrections'
    ] LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (tenant_id = usage_current_tenant()) WITH CHECK (tenant_id = usage_current_tenant())',
            t);
    END LOOP;
END
$$;

-- ── Grants ─────────────────────────────────────────────────────────────────
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM PUBLIC;

-- usage_app: tenant-scoped, under RLS, never DELETE.
GRANT SELECT, INSERT, UPDATE ON tenant_metering    TO usage_app;
GRANT SELECT, INSERT, UPDATE ON usage_periods      TO usage_app;
GRANT SELECT                 ON usage_events       TO usage_app;
GRANT SELECT, INSERT, UPDATE ON usage_counters     TO usage_app;
GRANT SELECT, INSERT         ON period_totals      TO usage_app;
GRANT SELECT, INSERT, UPDATE ON addon_settlements  TO usage_app;
GRANT SELECT, INSERT, UPDATE ON limit_sync_state   TO usage_app;
GRANT SELECT, INSERT         ON quota_event_log    TO usage_app;
GRANT SELECT, INSERT         ON usage_corrections  TO usage_app;
GRANT UPDATE (applied_revision) ON usage_corrections TO usage_app;
GRANT SELECT, INSERT         ON idempotency_records TO usage_app;
GRANT SELECT                 ON purged_tenants     TO usage_app;

-- usage_system: cross-tenant (BYPASSRLS). DELETE only where the purge or
-- retention removes rows; never on the financial records.
GRANT SELECT, INSERT, UPDATE, DELETE ON tenant_metering     TO usage_system;
GRANT SELECT, INSERT, UPDATE, DELETE ON usage_periods       TO usage_system;
GRANT SELECT, INSERT,         DELETE ON usage_events        TO usage_system;
GRANT SELECT, INSERT, UPDATE, DELETE ON usage_counters      TO usage_system;
GRANT SELECT, INSERT                 ON period_totals       TO usage_system;
GRANT SELECT, INSERT, UPDATE         ON addon_settlements   TO usage_system;
GRANT SELECT, INSERT, UPDATE, DELETE ON limit_sync_state    TO usage_system;
GRANT SELECT, INSERT,         DELETE ON quota_event_log     TO usage_system;
GRANT SELECT, INSERT                 ON usage_corrections   TO usage_system;
GRANT UPDATE (applied_revision)      ON usage_corrections   TO usage_system;
GRANT SELECT, INSERT, UPDATE         ON render_applies      TO usage_system;
GRANT SELECT, INSERT, UPDATE         ON reconciliation_runs TO usage_system;
GRANT SELECT, INSERT                 ON reconciliation_findings TO usage_system;
GRANT SELECT, INSERT                 ON trial_usage_reports TO usage_system;  -- a re-run for a month is a no-op (§8.13)
GRANT SELECT, INSERT,         DELETE ON idempotency_records TO usage_system;
GRANT SELECT, INSERT                 ON purged_tenants      TO usage_system;
