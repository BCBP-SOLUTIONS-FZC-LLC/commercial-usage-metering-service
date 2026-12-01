-- P7: raw-usage retention and reconciliation failures (LLD rev 0.6, pending
-- B-56, B-57, B-62 and B-63).

-- §15.3: usage_events partitions older than RAW_USAGE_RETENTION_MONTHS are
-- dropped by partition-maintenance. SECURITY DEFINER so usage_system can drop
-- what it does not own; it drops only monthly partitions named
-- usage_events_YYYY_MM whose whole month lies before p_before, never the
-- default partition, and refuses a cut-off later than three months ago, so a
-- bad setting can never drop the open or the last closed months.
CREATE FUNCTION usage_drop_event_partitions(p_before date) RETURNS int
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    r       record;
    m       date;
    dropped int := 0;
BEGIN
    IF p_before IS NULL
       OR p_before > (date_trunc('month', now() AT TIME ZONE 'UTC') - interval '3 months')::date THEN
        RAISE EXCEPTION 'usage_drop_event_partitions: cut-off % is later than three months ago', p_before;
    END IF;
    FOR r IN
        SELECT c.relname
        FROM pg_inherits i
        JOIN pg_class c ON c.oid = i.inhrelid
        JOIN pg_class p ON p.oid = i.inhparent
        JOIN pg_namespace n ON n.oid = p.relnamespace
        JOIN pg_namespace cn ON cn.oid = c.relnamespace
        WHERE n.nspname = 'public' AND cn.nspname = 'public' AND p.relname = 'usage_events'
          AND c.relname ~ '^usage_events_[0-9]{4}_[0-9]{2}$'
        ORDER BY c.relname
    LOOP
        m := to_date(substr(r.relname, 14), 'YYYY_MM');
        IF (m + interval '1 month')::date <= p_before THEN
            EXECUTE format('DROP TABLE public.%I', r.relname);
            dropped := dropped + 1;
        END IF;
    END LOOP;
    RETURN dropped;
END;
$$;
REVOKE ALL ON FUNCTION usage_drop_event_partitions(date) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION usage_drop_event_partitions(date) TO usage_system;

-- Why a reconciliation run failed (unreadable source, malformed export),
-- for UM-O3. A failed run may be started again with the same source.
ALTER TABLE reconciliation_runs ADD COLUMN last_error text;

-- B-62: a re-close after the month's usage_events partition is dropped
-- (§15.3) cannot re-sum its late records, so every revision keeps the late
-- tokens it included and a re-close carries them forward.
ALTER TABLE period_totals
    ADD COLUMN late_tokens bigint NOT NULL DEFAULT 0 CHECK (late_tokens >= 0);

-- B-63: whether a period was trial is fixed by the conversion moment, not
-- by the tenant's flags at close time (which the post-conversion ENT-I1
-- read clears). period_totals keeps the trial profile it closed with;
-- tenant_metering keeps the last profile ENT-I1 sent, so the trial part
-- of a converted tenant still has it.
ALTER TABLE period_totals ADD COLUMN trial_profile text;
ALTER TABLE tenant_metering ADD COLUMN last_trial_profile text;
