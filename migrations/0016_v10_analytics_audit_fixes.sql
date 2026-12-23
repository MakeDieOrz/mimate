-- MiMate v1.0.0-rc.5: Analytics view audit fixes (weighted consumption & energy
-- breakdown shares, expose energy_used_kwh in v_efficiency_correlation, guard
-- negative days_on_version, and re-grant SELECT on all analytics views including
-- analytics.v_drive_telemetry added in 0015).
-- NOTE: mimate_grafana_ro MUST retain zero access to core.* and vault.* schemas.

-- Preserve exact column order (1..14) from 0010.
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
        (SUM(t.energy_used_kwh) FILTER (WHERE t.distance_km > 0 AND t.energy_used_kwh > 0)
         / NULLIF(SUM(t.distance_km) FILTER (WHERE t.distance_km > 0 AND t.energy_used_kwh > 0), 0)) * 100.0 AS weighted_kwh_per_100km,
        COALESCE(
            SUM(t.driving_energy_pct * t.energy_used_kwh) FILTER (WHERE t.driving_energy_pct IS NOT NULL AND t.energy_used_kwh > 0)
            / NULLIF(SUM(t.energy_used_kwh) FILTER (WHERE t.driving_energy_pct IS NOT NULL AND t.energy_used_kwh > 0), 0),
            AVG(t.driving_energy_pct)
        ) AS avg_driving_energy_pct,
        COALESCE(
            SUM(t.temp_ctrl_energy_pct * t.energy_used_kwh) FILTER (WHERE t.temp_ctrl_energy_pct IS NOT NULL AND t.energy_used_kwh > 0)
            / NULLIF(SUM(t.energy_used_kwh) FILTER (WHERE t.temp_ctrl_energy_pct IS NOT NULL AND t.energy_used_kwh > 0), 0),
            AVG(t.temp_ctrl_energy_pct)
        ) AS avg_temp_ctrl_energy_pct,
        COALESCE(
            SUM(t.device_energy_pct * t.energy_used_kwh) FILTER (WHERE t.device_energy_pct IS NOT NULL AND t.energy_used_kwh > 0)
            / NULLIF(SUM(t.energy_used_kwh) FILTER (WHERE t.device_energy_pct IS NOT NULL AND t.energy_used_kwh > 0), 0),
            AVG(t.device_energy_pct)
        ) AS avg_device_energy_pct,
        COALESCE(
            SUM(t.other_energy_pct * t.energy_used_kwh) FILTER (WHERE t.other_energy_pct IS NOT NULL AND t.energy_used_kwh > 0)
            / NULLIF(SUM(t.energy_used_kwh) FILTER (WHERE t.other_energy_pct IS NOT NULL AND t.energy_used_kwh > 0), 0),
            AVG(t.other_energy_pct)
        ) AS avg_other_energy_pct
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
        COALESCE(ta.weighted_kwh_per_100km, ms.avg_consumption) AS avg_kwh_per_100km,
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

-- Preserve exact column order (1..14) from 0011 and append column 15 (energy_used_kwh).
CREATE OR REPLACE VIEW analytics.v_efficiency_correlation AS
SELECT
    t.id AS trip_id,
    t.vehicle_id,
    v.display_name,
    t.started_at,
    t.distance_km,
    t.avg_speed_kmh,
    t.avg_consumption,
    t.driving_energy_pct,
    t.temp_ctrl_energy_pct,
    s.outside_temp_c,
    CASE
        WHEN t.avg_speed_kmh IS NULL THEN NULL
        WHEN t.avg_speed_kmh < 25 THEN '<25 km/h'
        WHEN t.avg_speed_kmh < 45 THEN '25-45 km/h'
        WHEN t.avg_speed_kmh < 65 THEN '45-65 km/h'
        WHEN t.avg_speed_kmh < 85 THEN '65-85 km/h'
        ELSE '85+ km/h'
    END AS speed_band,
    CASE
        WHEN t.avg_speed_kmh IS NULL THEN NULL
        WHEN t.avg_speed_kmh < 25 THEN 1
        WHEN t.avg_speed_kmh < 45 THEN 2
        WHEN t.avg_speed_kmh < 65 THEN 3
        WHEN t.avg_speed_kmh < 85 THEN 4
        ELSE 5
    END AS speed_band_order,
    CASE
        WHEN s.outside_temp_c IS NULL THEN NULL
        WHEN s.outside_temp_c < 0 THEN '<0°C'
        WHEN s.outside_temp_c < 10 THEN '0-10°C'
        WHEN s.outside_temp_c < 20 THEN '10-20°C'
        WHEN s.outside_temp_c < 30 THEN '20-30°C'
        ELSE '≥30°C'
    END AS temp_band,
    CASE
        WHEN s.outside_temp_c IS NULL THEN NULL
        WHEN s.outside_temp_c < 0 THEN 1
        WHEN s.outside_temp_c < 10 THEN 2
        WHEN s.outside_temp_c < 20 THEN 3
        WHEN s.outside_temp_c < 30 THEN 4
        ELSE 5
    END AS temp_band_order,
    t.energy_used_kwh
FROM core.trips t
JOIN core.vehicles v ON v.id = t.vehicle_id
LEFT JOIN LATERAL (
    SELECT ts.outside_temp_c
    FROM core.telemetry_samples ts
    WHERE ts.vehicle_id = t.vehicle_id
      AND ts.outside_temp_c IS NOT NULL
      AND ts.observed_at BETWEEN t.started_at - INTERVAL '30 minutes'
                             AND COALESCE(t.ended_at, t.started_at) + INTERVAL '30 minutes'
    ORDER BY ABS(EXTRACT(EPOCH FROM (ts.observed_at - t.started_at)))
    LIMIT 1
) s ON TRUE
WHERE t.distance_km >= 2
  AND t.avg_consumption BETWEEN 5 AND 50;

-- Preserve exact column order (1..13) from 0013.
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
    GREATEST(ROUND((EXTRACT(EPOCH FROM (COALESCE(w.next_detected_at, now()) - w.detected_at)) / 86400.0)::numeric, 1)::double precision, 0) AS days_on_version,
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
            WHEN SUM(t.distance_km) FILTER (WHERE t.distance_km > 0 AND t.energy_used_kwh > 0) > 0
            THEN ROUND(((SUM(t.energy_used_kwh) FILTER (WHERE t.distance_km > 0 AND t.energy_used_kwh > 0)
                         / SUM(t.distance_km) FILTER (WHERE t.distance_km > 0 AND t.energy_used_kwh > 0)) * 100.0)::numeric, 1)::double precision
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

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
