-- MiMate v0.2 Cloud Extras, Telemetry Extensions & Reconciliation Tables
-- Extends vault/core/analytics strictly in an additive, backward-compatible way.

ALTER TABLE vault.account_credentials
    DROP CONSTRAINT IF EXISTS account_credentials_field_name_check;
ALTER TABLE vault.account_credentials
    ADD CONSTRAINT account_credentials_field_name_check
    CHECK (field_name IN ('pass_token', 'service_token', 'xiaomi_user_id', 'c_user_id', 'mobile_id', 'ssecurity', 'ph', 'slh'));

ALTER TABLE core.vehicles
    ADD COLUMN IF NOT EXISTS ota_version TEXT NOT NULL DEFAULT '';

ALTER TABLE core.telemetry_samples
    ADD COLUMN IF NOT EXISTS outside_temp_c DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS standard_range_km DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS speed_kmh DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS sentry_mode_on BOOLEAN;

ALTER TABLE core.parking_sessions
    ADD COLUMN IF NOT EXISTS sentry_active_sec INTEGER NOT NULL DEFAULT 0;

-- ============================================================================
-- New v0.2 Operational Tables (Cloud History, Wallbox, Public Orders, Care)
-- ============================================================================

CREATE TABLE IF NOT EXISTS core.home_chargers (
    id                  BIGSERIAL PRIMARY KEY,
    account_id          BIGINT REFERENCES vault.accounts(id) ON DELETE SET NULL,
    equipment_id        TEXT NOT NULL UNIQUE,
    name                TEXT NOT NULL DEFAULT '',
    model               TEXT NOT NULL DEFAULT '',
    firmware_version    TEXT NOT NULL DEFAULT '',
    online_status       SMALLINT NOT NULL DEFAULT 0,
    signal_level        SMALLINT NOT NULL DEFAULT 0,
    clock_charge_status SMALLINT,
    month_kwh           DOUBLE PRECISION,
    year_kwh            DOUBLE PRECISION,
    bound_vid           TEXT NOT NULL DEFAULT '',
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS core.home_charger_sessions (
    id                   BIGSERIAL PRIMARY KEY,
    charger_id           BIGINT NOT NULL REFERENCES core.home_chargers(id) ON DELETE CASCADE,
    trade_id             TEXT NOT NULL UNIQUE,
    plug_start_at        TIMESTAMPTZ NOT NULL,
    plug_end_at          TIMESTAMPTZ NOT NULL,
    active_minutes       INTEGER NOT NULL DEFAULT 0,
    meter_energy_kwh     DOUBLE PRECISION NOT NULL,
    error_code           TEXT NOT NULL DEFAULT '',
    reconciled_charge_id BIGINT REFERENCES core.charging_sessions(id) ON DELETE SET NULL,
    received_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS core.public_charge_orders (
    id                   BIGSERIAL PRIMARY KEY,
    account_id           BIGINT REFERENCES vault.accounts(id) ON DELETE SET NULL,
    order_id             TEXT NOT NULL UNIQUE,
    station_name         TEXT NOT NULL DEFAULT '',
    created_at           TIMESTAMPTZ NOT NULL,
    energy_kwh           DOUBLE PRECISION,
    fee_rmb              NUMERIC(10, 4) NOT NULL DEFAULT 0,
    order_status         INTEGER NOT NULL,
    completed            BOOLEAN NOT NULL DEFAULT FALSE,
    points_count         INTEGER NOT NULL DEFAULT 0,
    card_deduct_rmb      NUMERIC(10, 4) NOT NULL DEFAULT 0,
    reconciled_charge_id BIGINT REFERENCES core.charging_sessions(id) ON DELETE SET NULL,
    received_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS core.maintenance_items (
    vehicle_id       BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    code             TEXT NOT NULL,
    name             TEXT NOT NULL,
    remaining_pct    DOUBLE PRECISION NOT NULL,
    need_maintenance BOOLEAN NOT NULL DEFAULT FALSE,
    warning_tip      TEXT NOT NULL DEFAULT '',
    reset_mode       TEXT NOT NULL DEFAULT '',
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (vehicle_id, code)
);

CREATE TABLE IF NOT EXISTS core.ad_snapshots (
    vehicle_id       BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    snapshot_date    DATE NOT NULL,
    active_days      INTEGER NOT NULL DEFAULT 0,
    total_mileage_km DOUBLE PRECISION NOT NULL DEFAULT 0,
    hnoa_mileage_km  DOUBLE PRECISION NOT NULL DEFAULT 0,
    cnoa_mileage_km  DOUBLE PRECISION NOT NULL DEFAULT 0,
    noa_mileage_km   DOUBLE PRECISION NOT NULL DEFAULT 0,
    lcc_mileage_km   DOUBLE PRECISION NOT NULL DEFAULT 0,
    acc_mileage_km   DOUBLE PRECISION NOT NULL DEFAULT 0,
    parking_count    INTEGER NOT NULL DEFAULT 0,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (vehicle_id, snapshot_date)
);

CREATE TABLE IF NOT EXISTS core.vehicle_events (
    id          BIGSERIAL PRIMARY KEY,
    vehicle_id  BIGINT REFERENCES core.vehicles(id) ON DELETE CASCADE,
    source      TEXT NOT NULL,
    external_id TEXT NOT NULL,
    category    TEXT NOT NULL DEFAULT '',
    title       TEXT NOT NULL DEFAULT '',
    content     TEXT NOT NULL DEFAULT '',
    occurred_at TIMESTAMPTZ NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);

CREATE INDEX IF NOT EXISTS idx_vehicle_events_time
    ON core.vehicle_events (occurred_at DESC);

CREATE TABLE IF NOT EXISTS core.parking_photos (
    id                  BIGSERIAL PRIMARY KEY,
    vehicle_id          BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    picture_type        TEXT NOT NULL,
    object_name         TEXT NOT NULL,
    captured_at         TIMESTAMPTZ NOT NULL,
    origin_file_size    BIGINT NOT NULL DEFAULT 0,
    origin_hash         TEXT NOT NULL DEFAULT '',
    encrypted_file_size BIGINT NOT NULL DEFAULT 0,
    encrypted_hash      TEXT NOT NULL DEFAULT '',
    received_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (vehicle_id, object_name)
);

-- ============================================================================
-- Updated & New Analytics Views (Columns appended at end for compatibility)
-- ============================================================================

CREATE OR REPLACE VIEW analytics.v_latest_states AS
SELECT DISTINCT ON (s.vehicle_id)
    s.vehicle_id,
    v.display_name,
    v.model,
    v.plate,
    v.collector_state,
    v.vehicle_activity,
    s.observed_at,
    s.received_at,
    s.source,
    s.quality,
    s.soc_percent,
    s.range_km,
    s.odometer_km,
    s.gear,
    s.locked,
    s.ac_on,
    s.inside_temp_c,
    s.target_temp_c,
    s.tire_fl_bar,
    s.tire_fr_bar,
    s.tire_rl_bar,
    s.tire_rr_bar,
    s.window_fl_pct,
    s.window_fr_pct,
    s.window_rl_pct,
    s.window_rr_pct,
    s.trunk_state,
    s.remote_boot_active,
    s.parking_spot,
    s.wgs84_lat,
    s.wgs84_lon,
    s.outside_temp_c,
    s.standard_range_km,
    s.speed_kmh,
    s.sentry_mode_on
FROM core.telemetry_samples s
JOIN core.vehicles v ON v.id = s.vehicle_id
ORDER BY s.vehicle_id, s.observed_at DESC, s.id DESC;

CREATE OR REPLACE VIEW analytics.v_states AS
SELECT
    s.id,
    s.vehicle_id,
    s.observed_at,
    s.received_at,
    s.source,
    s.quality,
    s.soc_percent,
    s.range_km,
    s.odometer_km,
    s.gear,
    s.locked,
    s.ac_on,
    s.inside_temp_c,
    s.tire_fl_bar,
    s.tire_fr_bar,
    s.tire_rl_bar,
    s.tire_rr_bar,
    s.parking_spot,
    s.wgs84_lat,
    s.wgs84_lon,
    s.outside_temp_c,
    s.standard_range_km,
    s.speed_kmh,
    s.sentry_mode_on
FROM core.telemetry_samples s;

CREATE OR REPLACE VIEW analytics.v_vampire_drain AS
SELECT
    p.id,
    p.vehicle_id,
    v.display_name,
    p.started_at,
    p.ended_at,
    p.duration_sec,
    p.start_soc,
    p.end_soc,
    (COALESCE(p.start_soc, 0) - COALESCE(p.end_soc, 0)) AS soc_lost_pct,
    p.start_range_km,
    p.end_range_km,
    (COALESCE(p.start_range_km, 0) - COALESCE(p.end_range_km, 0)) AS range_lost_km,
    p.energy_lost_kwh,
    p.sleep_ratio,
    g.name AS geofence_name,
    p.parking_spot,
    p.sentry_active_sec,
    (p.sentry_active_sec > 0) AS sentry_enabled
FROM core.parking_sessions p
JOIN core.vehicles v ON v.id = p.vehicle_id
LEFT JOIN core.geofences g ON g.id = p.geofence_id;

CREATE OR REPLACE VIEW analytics.v_maintenance AS
SELECT
    m.vehicle_id,
    v.display_name,
    m.code,
    m.name,
    m.remaining_pct,
    m.need_maintenance,
    m.warning_tip,
    m.reset_mode,
    m.updated_at
FROM core.maintenance_items m
JOIN core.vehicles v ON v.id = m.vehicle_id;

CREATE OR REPLACE VIEW analytics.v_home_chargers AS
SELECT
    h.id,
    h.name,
    h.model,
    h.firmware_version,
    h.online_status,
    h.signal_level,
    h.clock_charge_status,
    h.month_kwh,
    h.year_kwh,
    h.bound_vid,
    h.updated_at
FROM core.home_chargers h;

CREATE OR REPLACE VIEW analytics.v_ad_progress AS
SELECT
    a.vehicle_id,
    v.display_name,
    a.snapshot_date,
    a.active_days,
    a.total_mileage_km,
    a.hnoa_mileage_km,
    a.cnoa_mileage_km,
    a.noa_mileage_km,
    a.lcc_mileage_km,
    a.acc_mileage_km,
    a.parking_count,
    a.updated_at
FROM core.ad_snapshots a
JOIN core.vehicles v ON v.id = a.vehicle_id;

CREATE OR REPLACE VIEW analytics.v_vehicle_events AS
SELECT
    e.id,
    e.vehicle_id,
    e.source,
    e.category,
    e.title,
    e.content,
    e.occurred_at,
    e.received_at
FROM core.vehicle_events e;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
