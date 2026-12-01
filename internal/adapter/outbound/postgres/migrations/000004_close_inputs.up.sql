-- P5: inputs of the period close and of UM-I2 that LLD §4.2 lacks
-- (LLD rev 0.6, pending B-31 and B-32).

-- When the last ENT-I1 read was stored: the close refreshes a read older
-- than CLOSE_ENT_MAX_AGE (§8.6 step 3), UM-I2 one older than 60 s (§8.7).
ALTER TABLE tenant_metering ADD COLUMN entitlements_read_at timestamptz;

-- Ingest progress, one row per feed consumer (pod and worker). UM-I2
-- answers 503 INGEST_BEHIND when ingest is behind by more than
-- SETTLEMENT_MAX_INGEST_LAG (§8.7 step 2): the api reads the lag here.
-- Global, no RLS: it holds no tenant data.
CREATE TABLE ingest_progress (
  consumer     text PRIMARY KEY,
  polled_at    timestamptz NOT NULL,
  lag_seconds  double precision NOT NULL CHECK (lag_seconds >= 0)
);
GRANT SELECT                 ON ingest_progress TO usage_app;
GRANT SELECT, INSERT, UPDATE ON ingest_progress TO usage_system;
