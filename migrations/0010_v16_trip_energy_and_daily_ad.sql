-- MiMate v0.16.0: Per-trip energy breakdown, driving scores, idle energy,
-- monthly energy breakdown, and daily assisted-driving mileage statistics.
-- NOTE: mimate_grafana_ro MUST retain zero access to core.* and vault.* schemas.

ALTER TABLE core.trips
    ADD COLUMN IF NOT EXISTS idle_energy_kwh      DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS driving_energy_pct   DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS temp_ctrl_energy_pct DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS device_energy_pct    DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS other_energy_pct     DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS driving_scores       JSONB,
    ADD COLUMN IF NOT EXISTS energy_breakdown     JSONB;

ALTER TABLE core.monthly_vehicle_stats
    ADD COLUMN IF NOT EXISTS driving_energy_pct   DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS temp_ctrl_energy_pct DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS device_energy_pct    DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS other_energy_pct     DOUBLE PRECISION;

CREATE TABLE IF NOT EXISTS core.daily_ad_stats (
    vehicle_id       BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    stat_date        DATE NOT NULL,
    human_mileage_km DOUBLE PRECISION NOT NULL DEFAULT 0,
    ad_mileage_km    DOUBLE PRECISION NOT NULL DEFAULT 0,
    total_mileage_km DOUBLE PRECISION NOT NULL DEFAULT 0,
    ad_mileage_pct   DOUBLE PRECISION NOT NULL DEFAULT 0,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (vehicle_id, stat_date)
);

CREATE INDEX IF NOT EXISTS idx_daily_ad_stats_vehicle_date
    ON core.daily_ad_stats (vehicle_id, stat_date DESC);

-- Preserve exact existing column order (1..32) from 0008 and append 33..39 at the end.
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
    t.end_address,
    t.idle_energy_kwh,
    t.driving_energy_pct,
    t.temp_ctrl_energy_pct,
    t.device_energy_pct,
    t.other_energy_pct,
    t.driving_scores,
    t.energy_breakdown
FROM core.trips t
JOIN core.vehicles v ON v.id = t.vehicle_id
LEFT JOIN core.geofences sg ON sg.id = t.start_geofence_id
LEFT JOIN core.geofences eg ON eg.id = t.end_geofence_id;

-- Preserve exact existing column order (1..10) from 0009 and append 11..14 at the end.
CREATE OR REPLACE VIEW analytics.v_efficiency AS
WITH trip_agg AS (
    SELECT
        t.vehicle_id,
        to_char(t.started_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') AS month_label,
        (date_trunc('month', t.started_at AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai') AS month,
        COUNT(*) AS trip_count,
        COALESCE(SUM(t.distance_km), 0) AS total_distance_km,
        COALESCE(SUM(t.energy_used_kwh), 0) AS total_energy_used_kwh,
        COALESCE(SUM(t.energy_regen_kwh), 0) AS total_energy_regen_kwh,
        COALESCE(SUM(t.assisted_drive_km), 0) AS total_assisted_km,
        AVG(t.driving_energy_pct) AS avg_driving_energy_pct,
        AVG(t.temp_ctrl_energy_pct) AS avg_temp_ctrl_energy_pct,
        AVG(t.device_energy_pct) AS avg_device_energy_pct,
        AVG(t.other_energy_pct) AS avg_other_energy_pct
    FROM core.trips t
    GROUP BY t.vehicle_id, 2, 3
),
joined AS (
    SELECT
        COALESCE(ta.vehicle_id, ms.vehicle_id) AS vehicle_id,
        COALESCE(ta.month, ms.month) AS month,
        COALESCE(ta.month_label, ms.month_label) AS month_label,
        COALESCE(ta.trip_count, 0) AS trip_count,
        GREATEST(COALESCE(ta.total_distance_km, 0), COALESCE(ms.official_mileage_km, 0)) AS total_distance_km,
        GREATEST(COALESCE(ta.total_energy_used_kwh, 0), COALESCE(ms.total_energy_kwh, 0)) AS total_energy_used_kwh,
        COALESCE(ta.total_energy_regen_kwh, 0) AS total_energy_regen_kwh,
        GREATEST(COALESCE(ta.total_assisted_km, 0), COALESCE(ms.official_ad_mileage_km, 0)) AS total_assisted_km,
        CASE
            WHEN COALESCE(ta.total_distance_km, 0) > 0 AND COALESCE(ta.total_energy_used_kwh, 0) > 0
            THEN (ta.total_energy_used_kwh / ta.total_distance_km) * 100.0
            ELSE ms.avg_consumption
        END AS avg_kwh_per_100km,
        COALESCE(ms.driving_energy_pct, ta.avg_driving_energy_pct) AS driving_energy_pct,
        COALESCE(ms.temp_ctrl_energy_pct, ta.avg_temp_ctrl_energy_pct) AS temp_ctrl_energy_pct,
        COALESCE(ms.device_energy_pct, ta.avg_device_energy_pct) AS device_energy_pct,
        COALESCE(ms.other_energy_pct, ta.avg_other_energy_pct) AS other_energy_pct
    FROM trip_agg ta
    FULL OUTER JOIN core.monthly_vehicle_stats ms
      ON ms.vehicle_id = ta.vehicle_id AND ms.month_label = ta.month_label
)
SELECT
    j.vehicle_id,
    v.display_name,
    j.month,
    j.trip_count,
    j.total_distance_km,
    j.total_energy_used_kwh,
    j.total_energy_regen_kwh,
    j.total_assisted_km,
    j.avg_kwh_per_100km,
    j.month_label,
    j.driving_energy_pct,
    j.temp_ctrl_energy_pct,
    j.device_energy_pct,
    j.other_energy_pct
FROM joined j
JOIN core.vehicles v ON v.id = j.vehicle_id;

CREATE OR REPLACE VIEW analytics.v_daily_ad AS
SELECT
    d.vehicle_id,
    v.display_name,
    d.stat_date,
    to_char(d.stat_date, 'MM-DD') AS day_label,
    (d.stat_date::timestamp AT TIME ZONE 'Asia/Shanghai') AS day_ts,
    d.human_mileage_km,
    d.ad_mileage_km,
    d.total_mileage_km,
    d.ad_mileage_pct,
    d.updated_at
FROM core.daily_ad_stats d
JOIN core.vehicles v ON v.id = d.vehicle_id;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
