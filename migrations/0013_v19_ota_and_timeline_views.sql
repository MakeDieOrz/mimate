-- MiMate v0.19.0: Software update (OTA) version history, state timeline,
-- unified drive/charge timeline, and time-of-day / day-of-week statistics views.
-- NOTE: mimate_grafana_ro MUST retain zero access to core.* and vault.* schemas.

CREATE TABLE IF NOT EXISTS core.software_updates (
    id            BIGSERIAL PRIMARY KEY,
    vehicle_id    BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    version       TEXT NOT NULL,
    detected_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    odometer_km   DOUBLE PRECISION,
    release_notes TEXT NOT NULL DEFAULT '',
    source        TEXT NOT NULL DEFAULT 'ota_sync',
    UNIQUE (vehicle_id, version)
);

CREATE INDEX IF NOT EXISTS idx_software_updates_vehicle_time
    ON core.software_updates (vehicle_id, detected_at DESC);

-- Idempotent backfill from existing OTA events and current vehicle version.
INSERT INTO core.software_updates (vehicle_id, version, detected_at, release_notes, source)
SELECT
    e.vehicle_id,
    TRIM(REGEXP_REPLACE(e.title, '^OTA\s+', '', 'i')) AS version,
    e.occurred_at,
    COALESCE(e.content, ''),
    'event_backfill'
FROM core.vehicle_events e
WHERE e.vehicle_id IS NOT NULL
  AND e.category = 'ota_update'
  AND TRIM(REGEXP_REPLACE(e.title, '^OTA\s+', '', 'i')) <> ''
ON CONFLICT (vehicle_id, version) DO NOTHING;

INSERT INTO core.software_updates (vehicle_id, version, detected_at, odometer_km, source)
SELECT
    v.id,
    TRIM(v.ota_version),
    COALESCE(v.created_at, now()),
    (SELECT s.odometer_km FROM core.telemetry_samples s WHERE s.vehicle_id = v.id AND s.odometer_km IS NOT NULL ORDER BY s.observed_at DESC LIMIT 1),
    'vehicle_init'
FROM core.vehicles v
WHERE TRIM(COALESCE(v.ota_version, '')) <> ''
ON CONFLICT (vehicle_id, version) DO NOTHING;

-- ============================================================================
-- Read-Only Analytics Views
-- ============================================================================

CREATE OR REPLACE VIEW analytics.v_software_updates AS
WITH windows AS (
    SELECT
        u.id,
        u.vehicle_id,
        u.version,
        u.detected_at,
        LEAD(u.detected_at) OVER (PARTITION BY u.vehicle_id ORDER BY u.detected_at ASC, u.id ASC) AS next_detected_at,
        u.odometer_km,
        u.release_notes
    FROM core.software_updates u
)
SELECT
    w.id,
    w.vehicle_id,
    v.display_name,
    w.version,
    w.detected_at,
    w.next_detected_at,
    ROUND((EXTRACT(EPOCH FROM (COALESCE(w.next_detected_at, now()) - w.detected_at)) / 86400.0)::numeric, 1)::double precision AS days_on_version,
    w.odometer_km,
    w.release_notes,
    COALESCE(st.trip_count, 0) AS trip_count,
    COALESCE(st.distance_km, 0) AS distance_km,
    st.avg_kwh_per_100km,
    COALESCE(st.ad_ratio_pct, 0) AS ad_ratio_pct
FROM windows w
JOIN core.vehicles v ON v.id = w.vehicle_id
LEFT JOIN LATERAL (
    SELECT
        COUNT(*)::int AS trip_count,
        COALESCE(SUM(t.distance_km), 0)::double precision AS distance_km,
        CASE
            WHEN COALESCE(SUM(t.distance_km), 0) > 0 AND COALESCE(SUM(t.energy_used_kwh), 0) > 0
            THEN ROUND(((SUM(t.energy_used_kwh) / SUM(t.distance_km)) * 100.0)::numeric, 1)::double precision
            ELSE NULL
        END AS avg_kwh_per_100km,
        CASE
            WHEN COALESCE(SUM(t.distance_km), 0) > 0
            THEN ROUND(((COALESCE(SUM(t.assisted_drive_km), 0) / SUM(t.distance_km)) * 100.0)::numeric, 1)::double precision
            ELSE 0
        END AS ad_ratio_pct
    FROM core.trips t
    WHERE t.vehicle_id = w.vehicle_id
      AND t.started_at >= w.detected_at
      AND (w.next_detected_at IS NULL OR t.started_at < w.next_detected_at)
) st ON TRUE;

CREATE OR REPLACE VIEW analytics.v_state_timeline AS
SELECT
    i.id,
    i.vehicle_id,
    v.display_name,
    i.collector_state,
    i.vehicle_activity,
    i.started_at,
    COALESCE(i.ended_at, now()) AS ended_at,
    GREATEST(EXTRACT(EPOCH FROM (COALESCE(i.ended_at, now()) - i.started_at))::int, 0) AS duration_sec
FROM core.vehicle_state_intervals i
JOIN core.vehicles v ON v.id = i.vehicle_id;

CREATE OR REPLACE VIEW analytics.v_timeline AS
SELECT
    t.vehicle_id,
    v.display_name,
    'drive'::text AS event_type,
    t.id AS detail_id,
    t.started_at,
    t.ended_at,
    t.duration_sec,
    t.distance_km,
    t.energy_used_kwh AS energy_kwh,
    NULL::double precision AS cost_rmb,
    (COALESCE(NULLIF(sg.name, ''), NULLIF(t.start_address, ''), NULLIF(t.start_city, ''), '-')
     || ' → ' ||
     COALESCE(NULLIF(eg.name, ''), NULLIF(t.end_address, ''), NULLIF(t.end_city, ''), '-')) AS summary
FROM core.trips t
JOIN core.vehicles v ON v.id = t.vehicle_id
LEFT JOIN core.geofences sg ON sg.id = t.start_geofence_id
LEFT JOIN core.geofences eg ON eg.id = t.end_geofence_id
UNION ALL
SELECT
    c.vehicle_id,
    c.display_name,
    'charge'::text AS event_type,
    c.id AS detail_id,
    c.started_at,
    c.ended_at,
    c.duration_sec,
    NULL::double precision AS distance_km,
    c.effective_energy_kwh AS energy_kwh,
    c.effective_cost AS cost_rmb,
    COALESCE(NULLIF(c.geofence_name, ''), NULLIF(c.location_name, ''), c.energy_source_priority) AS summary
FROM analytics.v_charges c;

CREATE OR REPLACE VIEW analytics.v_drive_time_stats AS
SELECT
    t.id,
    t.vehicle_id,
    v.display_name,
    t.started_at,
    to_char(t.started_at AT TIME ZONE 'Asia/Shanghai', 'HH24') AS hour_label,
    EXTRACT(HOUR FROM (t.started_at AT TIME ZONE 'Asia/Shanghai'))::int AS hour_num,
    EXTRACT(ISODOW FROM (t.started_at AT TIME ZONE 'Asia/Shanghai'))::int AS dow_num,
    t.distance_km,
    t.energy_used_kwh,
    t.avg_consumption,
    t.assisted_drive_km
FROM core.trips t
JOIN core.vehicles v ON v.id = t.vehicle_id;

CREATE OR REPLACE VIEW analytics.v_charge_time_stats AS
SELECT
    c.id,
    c.vehicle_id,
    c.display_name,
    c.started_at,
    to_char(c.started_at AT TIME ZONE 'Asia/Shanghai', 'HH24') AS hour_label,
    EXTRACT(HOUR FROM (c.started_at AT TIME ZONE 'Asia/Shanghai'))::int AS hour_num,
    EXTRACT(ISODOW FROM (c.started_at AT TIME ZONE 'Asia/Shanghai'))::int AS dow_num,
    c.effective_energy_kwh,
    c.effective_cost,
    COALESCE(NULLIF(c.geofence_name, ''), NULLIF(c.location_name, ''), '-') AS place_name
FROM analytics.v_charges c;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
