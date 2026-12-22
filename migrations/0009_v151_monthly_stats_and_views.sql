-- MiMate v0.15.1: Official monthly mileage & assisted-driving statistics table
-- and CST-aligned analytics.v_efficiency view (preserving all existing columns).
-- NOTE: mimate_grafana_ro MUST retain zero access to core.* and vault.* schemas.

CREATE TABLE IF NOT EXISTS core.monthly_vehicle_stats (
    vehicle_id             BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    month                  TIMESTAMPTZ NOT NULL, -- 1st of month 00:00:00+08:00 stored in UTC
    month_label            TEXT NOT NULL,        -- 'YYYY-MM'
    official_mileage_km    DOUBLE PRECISION,
    official_ad_mileage_km DOUBLE PRECISION,
    hnoa_mileage_km        DOUBLE PRECISION,
    cnoa_mileage_km        DOUBLE PRECISION,
    total_energy_kwh       DOUBLE PRECISION,
    avg_consumption        DOUBLE PRECISION,
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (vehicle_id, month_label)
);

-- Preserve exact existing column order (1..9) and append month_label at the end.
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
        COALESCE(SUM(t.assisted_drive_km), 0) AS total_assisted_km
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
        END AS avg_kwh_per_100km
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
    j.month_label
FROM joined j
JOIN core.vehicles v ON v.id = j.vehicle_id;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
