-- MiMate v0.15.0: Cached OpenStreetMap Nominatim addresses, fine-grained trip
-- districts/addresses, and analytics views for visited places & districts.
-- NOTE: mimate_grafana_ro MUST retain zero access to core.* and vault.* schemas.

CREATE TABLE IF NOT EXISTS core.addresses (
    grid_key     TEXT PRIMARY KEY,
    wgs84_lat    DOUBLE PRECISION NOT NULL,
    wgs84_lon    DOUBLE PRECISION NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    short_name   TEXT NOT NULL DEFAULT '',
    province     TEXT NOT NULL DEFAULT '',
    city         TEXT NOT NULL DEFAULT '',
    district     TEXT NOT NULL DEFAULT '',
    road         TEXT NOT NULL DEFAULT '',
    poi_name     TEXT NOT NULL DEFAULT '',
    source       TEXT NOT NULL DEFAULT 'nominatim',
    resolved_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE core.trips
    ADD COLUMN IF NOT EXISTS start_district TEXT,
    ADD COLUMN IF NOT EXISTS end_district   TEXT,
    ADD COLUMN IF NOT EXISTS start_address  TEXT,
    ADD COLUMN IF NOT EXISTS end_address    TEXT;

-- Preserve all existing column names/positions in analytics.v_drives and append new columns at the end.
CREATE OR REPLACE VIEW analytics.v_drives AS
SELECT
    t.id,
    t.vehicle_id,
    v.display_name,
    t.source,
    t.quality,
    t.started_at,
    t.ended_at,
    t.duration_sec,
    t.distance_km,
    t.energy_used_kwh,
    t.energy_regen_kwh,
    t.avg_consumption,
    t.avg_speed_kmh,
    t.max_speed_kmh,
    t.assisted_drive_km,
    t.start_soc,
    t.end_soc,
    t.start_range_km,
    t.end_range_km,
    sg.name AS start_geofence,
    eg.name AS end_geofence,
    t.start_province,
    t.start_city,
    t.end_province,
    t.end_city,
    t.start_adcode,
    t.end_adcode,
    t.reconciled_at,
    t.start_district,
    t.end_district,
    t.start_address,
    t.end_address
FROM core.trips t
JOIN core.vehicles v ON v.id = t.vehicle_id
LEFT JOIN core.geofences sg ON sg.id = t.start_geofence_id
LEFT JOIN core.geofences eg ON eg.id = t.end_geofence_id;

CREATE OR REPLACE VIEW analytics.v_visited_places AS
SELECT
    t.vehicle_id,
    COALESCE(NULLIF(eg.name, ''), NULLIF(t.end_address, ''), NULLIF(t.end_district, ''), NULLIF(t.end_city, '')) AS place_name,
    t.end_province AS province,
    t.end_city AS city,
    t.end_district AS district,
    COUNT(*) AS visit_count,
    MIN(t.started_at) AS first_visited_at,
    MAX(COALESCE(t.ended_at, t.started_at)) AS last_visited_at
FROM core.trips t
LEFT JOIN core.geofences eg ON eg.id = t.end_geofence_id
WHERE COALESCE(NULLIF(eg.name, ''), NULLIF(t.end_address, ''), NULLIF(t.end_district, ''), NULLIF(t.end_city, '')) IS NOT NULL
GROUP BY
    t.vehicle_id,
    COALESCE(NULLIF(eg.name, ''), NULLIF(t.end_address, ''), NULLIF(t.end_district, ''), NULLIF(t.end_city, '')),
    t.end_province,
    t.end_city,
    t.end_district;

CREATE OR REPLACE VIEW analytics.v_visited_districts AS
SELECT
    t.vehicle_id,
    t.end_province AS province,
    t.end_city AS city,
    t.end_district AS district,
    COUNT(*) AS visit_count,
    MIN(t.started_at) AS first_visited_at,
    MAX(COALESCE(t.ended_at, t.started_at)) AS last_visited_at
FROM core.trips t
WHERE t.end_district IS NOT NULL AND t.end_district <> ''
GROUP BY t.vehicle_id, t.end_province, t.end_city, t.end_district;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
