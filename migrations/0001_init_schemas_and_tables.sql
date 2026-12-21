-- MiMate v0.1 Initial Schema Migration
-- Clean-room 3-schema separation:
--   vault     : encrypted account credentials & scoped API tokens
--   core      : operational vehicle telemetry, trips, charges, geofences, tariffs, sync state
--   analytics : versioned read-only views (created in 0002_analytics_views.sql)

CREATE SCHEMA IF NOT EXISTS vault;
CREATE SCHEMA IF NOT EXISTS core;
CREATE SCHEMA IF NOT EXISTS analytics;

-- ============================================================================
-- VAULT SCHEMA (Never exposed to Grafana or read-only API/MCP roles)
-- ============================================================================

CREATE TABLE IF NOT EXISTS vault.accounts (
    id              BIGSERIAL PRIMARY KEY,
    label           TEXT NOT NULL,
    login_mode      TEXT NOT NULL CHECK (login_mode IN ('shared', 'master')),
    device_id       TEXT NOT NULL,
    xiaomi_user_ref TEXT, -- non-secret lookup hash (SHA-256 hex) for consistency checks
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'auth_expired', 'disabled')),
    last_error_code TEXT,
    last_renewed_at TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS vault.account_credentials (
    id          BIGSERIAL PRIMARY KEY,
    account_id  BIGINT NOT NULL REFERENCES vault.accounts(id) ON DELETE CASCADE,
    field_name  TEXT NOT NULL CHECK (field_name IN ('pass_token', 'service_token', 'xiaomi_user_id', 'c_user_id', 'mobile_id', 'ph', 'slh')),
    key_id      TEXT NOT NULL,
    alg         TEXT NOT NULL DEFAULT 'AES-256-GCM',
    nonce       BYTEA NOT NULL,
    ciphertext  BYTEA NOT NULL,
    rotated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (account_id, field_name)
);

CREATE TABLE IF NOT EXISTS vault.api_tokens (
    id           BIGSERIAL PRIMARY KEY,
    name         TEXT NOT NULL,
    scope        TEXT NOT NULL CHECK (scope IN ('readonly', 'wake_hint')),
    token_hash   TEXT NOT NULL UNIQUE, -- SHA-256 hex of bearer token
    expires_at   TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS vault.admin_users (
    id            BIGSERIAL PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ============================================================================
-- CORE SCHEMA (Operational & Historical Vehicle Data)
-- ============================================================================

CREATE TABLE IF NOT EXISTS core.vehicles (
    id                   BIGSERIAL PRIMARY KEY,
    account_id           BIGINT REFERENCES vault.accounts(id) ON DELETE SET NULL,
    vid                  TEXT NOT NULL UNIQUE,
    display_name         TEXT NOT NULL DEFAULT '',
    model                TEXT NOT NULL DEFAULT '',
    plate                TEXT NOT NULL DEFAULT '',
    vin_masked           TEXT NOT NULL DEFAULT '',
    battery_capacity_kwh DOUBLE PRECISION,
    range_mode           TEXT NOT NULL DEFAULT 'estimated' CHECK (range_mode IN ('estimated', 'dynamic', 'cltc', 'wltc')),
    ownership_source     TEXT NOT NULL DEFAULT 'unknown' CHECK (ownership_source IN ('own', 'authorized', 'unknown')),
    collector_state      TEXT NOT NULL DEFAULT 'Unknown' CHECK (collector_state IN ('Unknown', 'Idle', 'Driving', 'Charging', 'SleepPending', 'Suspended', 'Offline', 'AuthExpired', 'RateLimited')),
    vehicle_activity     TEXT NOT NULL DEFAULT 'Unknown' CHECK (vehicle_activity IN ('Unknown', 'Parked', 'Driving', 'Charging')),
    enabled              BOOLEAN NOT NULL DEFAULT TRUE,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS core.vehicle_capabilities (
    vehicle_id   BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    capability   TEXT NOT NULL,
    supported    BOOLEAN NOT NULL DEFAULT TRUE,
    metadata     JSONB NOT NULL DEFAULT '{}'::jsonb,
    verified_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (vehicle_id, capability)
);

CREATE TABLE IF NOT EXISTS core.tariff_plans (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    currency    TEXT NOT NULL DEFAULT 'CNY',
    description TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS core.tariff_periods (
    id             BIGSERIAL PRIMARY KEY,
    plan_id        BIGINT NOT NULL REFERENCES core.tariff_plans(id) ON DELETE CASCADE,
    label          TEXT NOT NULL, -- e.g. valley, flat, peak, sharp
    day_mask       SMALLINT NOT NULL DEFAULT 127, -- bitmask Mon(1)..Sun(64)
    start_minute   SMALLINT NOT NULL CHECK (start_minute >= 0 AND start_minute < 1440),
    end_minute     SMALLINT NOT NULL CHECK (end_minute > 0 AND end_minute <= 1440),
    price_per_kwh  NUMERIC(10, 4) NOT NULL CHECK (price_per_kwh >= 0),
    effective_from DATE,
    effective_to   DATE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS core.geofences (
    id             BIGSERIAL PRIMARY KEY,
    name           TEXT NOT NULL,
    kind           TEXT NOT NULL DEFAULT 'circle' CHECK (kind IN ('circle', 'polygon')),
    center_lat     DOUBLE PRECISION,
    center_lon     DOUBLE PRECISION,
    radius_meters  DOUBLE PRECISION,
    polygon_wgs84  JSONB, -- array of [lon, lat] rings when kind = 'polygon'
    tariff_plan_id BIGINT REFERENCES core.tariff_plans(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS core.telemetry_samples (
    id                  BIGSERIAL PRIMARY KEY,
    vehicle_id          BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    source              TEXT NOT NULL DEFAULT 'telemetry' CHECK (source IN ('telemetry', 'cloud_history', 'manual')),
    quality             TEXT NOT NULL DEFAULT 'live' CHECK (quality IN ('live', 'cached', 'estimated', 'backfilled')),
    observed_at         TIMESTAMPTZ NOT NULL,
    received_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    soc_percent         DOUBLE PRECISION,
    range_km            DOUBLE PRECISION,
    odometer_km         DOUBLE PRECISION,
    gear                TEXT,
    locked              BOOLEAN,
    ac_on               BOOLEAN,
    inside_temp_c       DOUBLE PRECISION,
    target_temp_c       DOUBLE PRECISION,
    tire_fl_bar         DOUBLE PRECISION,
    tire_fr_bar         DOUBLE PRECISION,
    tire_rl_bar         DOUBLE PRECISION,
    tire_rr_bar         DOUBLE PRECISION,
    window_fl_pct       DOUBLE PRECISION,
    window_fr_pct       DOUBLE PRECISION,
    window_rl_pct       DOUBLE PRECISION,
    window_rr_pct       DOUBLE PRECISION,
    trunk_state         SMALLINT,
    remote_boot_active  BOOLEAN,
    parking_spot        TEXT,
    raw_lat             DOUBLE PRECISION,
    raw_lon             DOUBLE PRECISION,
    raw_coord_type      SMALLINT,
    wgs84_lat           DOUBLE PRECISION,
    wgs84_lon           DOUBLE PRECISION,
    raw_extra           JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX IF NOT EXISTS idx_telemetry_samples_vehicle_time
    ON core.telemetry_samples (vehicle_id, observed_at DESC);

CREATE TABLE IF NOT EXISTS core.vehicle_state_intervals (
    id               BIGSERIAL PRIMARY KEY,
    vehicle_id       BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    collector_state  TEXT NOT NULL,
    vehicle_activity TEXT NOT NULL,
    started_at       TIMESTAMPTZ NOT NULL,
    ended_at         TIMESTAMPTZ,
    start_soc        DOUBLE PRECISION,
    end_soc          DOUBLE PRECISION,
    start_range_km   DOUBLE PRECISION,
    end_range_km     DOUBLE PRECISION,
    start_odometer   DOUBLE PRECISION,
    end_odometer     DOUBLE PRECISION,
    reason           TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_state_intervals_vehicle_time
    ON core.vehicle_state_intervals (vehicle_id, started_at DESC);

CREATE TABLE IF NOT EXISTS core.trips (
    id                 BIGSERIAL PRIMARY KEY,
    vehicle_id         BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    source             TEXT NOT NULL CHECK (source IN ('telemetry', 'cloud_history', 'manual')),
    external_id        TEXT,
    quality            TEXT NOT NULL DEFAULT 'live' CHECK (quality IN ('live', 'official', 'reconciled', 'estimated')),
    started_at         TIMESTAMPTZ NOT NULL,
    ended_at           TIMESTAMPTZ,
    duration_sec       INTEGER,
    distance_km        DOUBLE PRECISION,
    energy_used_kwh    DOUBLE PRECISION,
    energy_regen_kwh   DOUBLE PRECISION,
    avg_consumption    DOUBLE PRECISION, -- kWh / 100km
    avg_speed_kmh      DOUBLE PRECISION,
    max_speed_kmh      DOUBLE PRECISION,
    assisted_drive_km  DOUBLE PRECISION,
    start_soc          DOUBLE PRECISION,
    end_soc            DOUBLE PRECISION,
    start_range_km     DOUBLE PRECISION,
    end_range_km       DOUBLE PRECISION,
    start_geofence_id  BIGINT REFERENCES core.geofences(id) ON DELETE SET NULL,
    end_geofence_id    BIGINT REFERENCES core.geofences(id) ON DELETE SET NULL,
    start_adcode       TEXT,
    end_adcode         TEXT,
    start_city         TEXT,
    end_city           TEXT,
    start_province     TEXT,
    end_province       TEXT,
    observed_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    received_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    reconciled_at      TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_trips_vehicle_external_id
    ON core.trips (vehicle_id, external_id)
    WHERE external_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_trips_vehicle_started
    ON core.trips (vehicle_id, started_at DESC);

CREATE TABLE IF NOT EXISTS core.trip_positions (
    id          BIGSERIAL PRIMARY KEY,
    trip_id     BIGINT NOT NULL REFERENCES core.trips(id) ON DELETE CASCADE,
    vehicle_id  BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    observed_at TIMESTAMPTZ NOT NULL,
    wgs84_lat   DOUBLE PRECISION NOT NULL,
    wgs84_lon   DOUBLE PRECISION NOT NULL,
    speed_kmh   DOUBLE PRECISION,
    soc_percent DOUBLE PRECISION,
    range_km    DOUBLE PRECISION,
    elevation_m DOUBLE PRECISION,
    source      TEXT NOT NULL DEFAULT 'telemetry'
);

CREATE INDEX IF NOT EXISTS idx_trip_positions_trip_time
    ON core.trip_positions (trip_id, observed_at);

CREATE TABLE IF NOT EXISTS core.charging_sessions (
    id                     BIGSERIAL PRIMARY KEY,
    vehicle_id             BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    source                 TEXT NOT NULL CHECK (source IN ('telemetry', 'cloud_history', 'manual')),
    external_id            TEXT,
    quality                TEXT NOT NULL DEFAULT 'live' CHECK (quality IN ('live', 'official', 'reconciled', 'estimated')),
    started_at             TIMESTAMPTZ NOT NULL,
    ended_at               TIMESTAMPTZ,
    duration_sec           INTEGER,
    start_soc              DOUBLE PRECISION,
    end_soc                DOUBLE PRECISION,
    start_range_km         DOUBLE PRECISION,
    end_range_km           DOUBLE PRECISION,
    energy_added_kwh       DOUBLE PRECISION,
    energy_meter_kwh       DOUBLE PRECISION,
    energy_source_priority TEXT NOT NULL DEFAULT 'soc_delta'
        CHECK (energy_source_priority IN ('meter', 'cloud_bill', 'vehicle_counter', 'power_integral', 'soc_delta')),
    max_power_kw           DOUBLE PRECISION,
    geofence_id            BIGINT REFERENCES core.geofences(id) ON DELETE SET NULL,
    location_name          TEXT,
    wgs84_lat              DOUBLE PRECISION,
    wgs84_lon              DOUBLE PRECISION,
    estimated_cost         NUMERIC(10, 4),
    manual_cost            NUMERIC(10, 4),
    points_used            BOOLEAN NOT NULL DEFAULT FALSE,
    cost_currency          TEXT NOT NULL DEFAULT 'CNY',
    cost_breakdown         JSONB NOT NULL DEFAULT '[]'::jsonb,
    observed_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    received_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    reconciled_at          TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_charging_sessions_vehicle_external_id
    ON core.charging_sessions (vehicle_id, external_id)
    WHERE external_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_charging_sessions_vehicle_started
    ON core.charging_sessions (vehicle_id, started_at DESC);

CREATE TABLE IF NOT EXISTS core.charging_samples (
    id          BIGSERIAL PRIMARY KEY,
    session_id  BIGINT NOT NULL REFERENCES core.charging_sessions(id) ON DELETE CASCADE,
    vehicle_id  BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    observed_at TIMESTAMPTZ NOT NULL,
    soc_percent DOUBLE PRECISION,
    range_km    DOUBLE PRECISION,
    power_kw    DOUBLE PRECISION,
    voltage_v   DOUBLE PRECISION,
    current_a   DOUBLE PRECISION,
    temp_c      DOUBLE PRECISION,
    source      TEXT NOT NULL DEFAULT 'telemetry'
);

CREATE INDEX IF NOT EXISTS idx_charging_samples_session_time
    ON core.charging_samples (session_id, observed_at);

CREATE TABLE IF NOT EXISTS core.parking_sessions (
    id              BIGSERIAL PRIMARY KEY,
    vehicle_id      BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    started_at      TIMESTAMPTZ NOT NULL,
    ended_at        TIMESTAMPTZ,
    duration_sec    INTEGER,
    start_soc       DOUBLE PRECISION,
    end_soc         DOUBLE PRECISION,
    start_range_km  DOUBLE PRECISION,
    end_range_km    DOUBLE PRECISION,
    energy_lost_kwh DOUBLE PRECISION,
    sleep_ratio     DOUBLE PRECISION, -- fraction of time spent in Suspended state
    geofence_id     BIGINT REFERENCES core.geofences(id) ON DELETE SET NULL,
    parking_spot    TEXT,
    wgs84_lat       DOUBLE PRECISION,
    wgs84_lon       DOUBLE PRECISION,
    source          TEXT NOT NULL DEFAULT 'telemetry'
);

CREATE INDEX IF NOT EXISTS idx_parking_sessions_vehicle_started
    ON core.parking_sessions (vehicle_id, started_at DESC);

CREATE TABLE IF NOT EXISTS core.sync_cursors (
    vehicle_id  BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    stream      TEXT NOT NULL, -- e.g. trips_history, charge_history, telemetry
    cursor_val  TEXT NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (vehicle_id, stream)
);

CREATE TABLE IF NOT EXISTS core.sync_runs (
    id            BIGSERIAL PRIMARY KEY,
    vehicle_id    BIGINT REFERENCES core.vehicles(id) ON DELETE CASCADE,
    stream        TEXT NOT NULL,
    status        TEXT NOT NULL CHECK (status IN ('ok', 'error', 'rate_limited', 'auth_expired', 'skipped_sleep')),
    http_status   INTEGER,
    latency_ms    INTEGER,
    items_synced  INTEGER NOT NULL DEFAULT 0,
    error_message TEXT,
    started_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_sync_runs_time
    ON core.sync_runs (started_at DESC);
