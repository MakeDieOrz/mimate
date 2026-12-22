-- MiMate v0.17.0: Service reminders, equity/warranty packages, daily vehicle
-- network/sentry metrics, hardware config view, full-history GPS heatmap,
-- efficiency speed/temperature correlation, and monthly/yearly report views.
-- NOTE: mimate_grafana_ro MUST retain zero access to core.* and vault.* schemas.

CREATE TABLE IF NOT EXISTS core.service_reminders (
    vehicle_id   BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    reminder_id  TEXT NOT NULL,
    due_at       TIMESTAMPTZ,
    has_unread   BOOLEAN NOT NULL DEFAULT FALSE,
    title        TEXT NOT NULL DEFAULT '',
    description  TEXT NOT NULL DEFAULT '',
    action_label TEXT NOT NULL DEFAULT '',
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (vehicle_id, reminder_id)
);

CREATE TABLE IF NOT EXISTS core.equity_packages (
    vehicle_id       BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    benefit_group_id TEXT NOT NULL,
    benefit_type     TEXT NOT NULL DEFAULT '',
    title            TEXT NOT NULL DEFAULT '',
    sub_title        TEXT NOT NULL DEFAULT '',
    status_text      TEXT NOT NULL DEFAULT '',
    status           INTEGER NOT NULL DEFAULT 0,
    started_at       TIMESTAMPTZ,
    ended_at         TIMESTAMPTZ,
    item_count       INTEGER NOT NULL DEFAULT 0,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (vehicle_id, benefit_group_id)
);

CREATE TABLE IF NOT EXISTS core.vehicle_daily_metrics (
    vehicle_id         BIGINT NOT NULL REFERENCES core.vehicles(id) ON DELETE CASCADE,
    stat_date          DATE NOT NULL,
    traffic_package    TEXT NOT NULL DEFAULT '',
    traffic_surplus    DOUBLE PRECISION,
    traffic_total      DOUBLE PRECISION,
    traffic_unit       TEXT NOT NULL DEFAULT '',
    sentry_day_count   INTEGER,
    sentry_total_count INTEGER,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (vehicle_id, stat_date)
);

CREATE INDEX IF NOT EXISTS idx_vehicle_daily_metrics_vehicle_date
    ON core.vehicle_daily_metrics (vehicle_id, stat_date DESC);

-- ============================================================================
-- Read-Only Analytics Views (analytics.* schema only)
-- ============================================================================

CREATE OR REPLACE VIEW analytics.v_service_reminders AS
SELECT
    r.vehicle_id,
    v.display_name,
    r.reminder_id,
    r.due_at,
    CASE
        WHEN r.due_at IS NOT NULL
        THEN ((r.due_at AT TIME ZONE 'Asia/Shanghai')::date - (now() AT TIME ZONE 'Asia/Shanghai')::date)
        ELSE NULL
    END AS days_remaining,
    r.has_unread,
    r.title,
    r.description,
    r.action_label,
    r.updated_at
FROM core.service_reminders r
JOIN core.vehicles v ON v.id = r.vehicle_id;

CREATE OR REPLACE VIEW analytics.v_equity_packages AS
SELECT
    e.vehicle_id,
    v.display_name,
    e.benefit_group_id,
    e.benefit_type,
    e.title,
    e.sub_title,
    e.status_text,
    e.status,
    e.started_at,
    e.ended_at,
    CASE
        WHEN e.ended_at IS NOT NULL
        THEN ((e.ended_at AT TIME ZONE 'Asia/Shanghai')::date - (now() AT TIME ZONE 'Asia/Shanghai')::date)
        ELSE NULL
    END AS days_remaining,
    e.item_count,
    e.updated_at
FROM core.equity_packages e
JOIN core.vehicles v ON v.id = e.vehicle_id;

CREATE OR REPLACE VIEW analytics.v_vehicle_daily_metrics AS
SELECT
    m.vehicle_id,
    v.display_name,
    m.stat_date,
    (m.stat_date::timestamp AT TIME ZONE 'Asia/Shanghai') AS day_ts,
    m.traffic_package,
    m.traffic_surplus,
    m.traffic_total,
    m.traffic_unit,
    m.sentry_day_count,
    m.sentry_total_count,
    m.updated_at
FROM core.vehicle_daily_metrics m
JOIN core.vehicles v ON v.id = m.vehicle_id;

CREATE OR REPLACE VIEW analytics.v_vehicle_configs AS
SELECT
    c.vehicle_id,
    v.display_name,
    c.capability,
    COALESCE(c.metadata->>'value', '') AS config_value,
    COALESCE(c.metadata->>'chinese_desc', '') AS chinese_desc,
    COALESCE(c.metadata->>'desc', '') AS english_desc,
    c.verified_at
FROM core.vehicle_capabilities c
JOIN core.vehicles v ON v.id = c.vehicle_id
WHERE c.capability LIKE 'config_%';

CREATE OR REPLACE VIEW analytics.v_footprint_heatmap AS
SELECT
    p.vehicle_id,
    v.display_name,
    ROUND(p.wgs84_lat::numeric, 3)::double precision AS wgs84_lat,
    ROUND(p.wgs84_lon::numeric, 3)::double precision AS wgs84_lon,
    COUNT(*) AS hit_count,
    COUNT(DISTINCT p.trip_id) AS trip_count,
    MAX(p.observed_at) AS last_seen_at
FROM core.trip_positions p
JOIN core.vehicles v ON v.id = p.vehicle_id
WHERE p.wgs84_lat IS NOT NULL AND p.wgs84_lon IS NOT NULL
  AND p.wgs84_lat BETWEEN -85 AND 85
  AND p.wgs84_lon BETWEEN -180 AND 180
GROUP BY p.vehicle_id, v.display_name, 3, 4;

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
    END AS temp_band_order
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

CREATE OR REPLACE VIEW analytics.v_monthly_report AS
WITH charge_agg AS (
    SELECT
        vehicle_id,
        to_char(started_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') AS month_label,
        COUNT(*) AS charge_count,
        COALESCE(SUM(effective_energy_kwh), 0) AS total_charge_kwh,
        COALESCE(SUM(effective_cost), 0) AS total_charge_cost
    FROM analytics.v_charges
    GROUP BY vehicle_id, 2
),
trip_ext AS (
    SELECT
        vehicle_id,
        to_char(started_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') AS month_label,
        MAX(distance_km) AS max_trip_km
    FROM core.trips
    GROUP BY vehicle_id, 2
)
SELECT
    e.vehicle_id,
    e.display_name,
    e.month,
    e.month_label,
    e.trip_count,
    e.total_distance_km,
    e.total_assisted_km,
    CASE
        WHEN e.total_distance_km > 0
        THEN ROUND(((e.total_assisted_km / e.total_distance_km) * 100.0)::numeric, 1)::double precision
        ELSE 0
    END AS ad_ratio_pct,
    e.total_energy_used_kwh,
    e.avg_kwh_per_100km,
    e.driving_energy_pct,
    e.temp_ctrl_energy_pct,
    e.device_energy_pct,
    e.other_energy_pct,
    COALESCE(ca.charge_count, 0) AS charge_count,
    COALESCE(ca.total_charge_kwh, 0) AS total_charge_kwh,
    COALESCE(ca.total_charge_cost, 0) AS total_charge_cost,
    COALESCE(te.max_trip_km, 0) AS max_trip_km,
    COALESCE(tp.place_name, '') AS top_destination
FROM analytics.v_efficiency e
LEFT JOIN charge_agg ca
  ON ca.vehicle_id = e.vehicle_id AND ca.month_label = e.month_label
LEFT JOIN trip_ext te
  ON te.vehicle_id = e.vehicle_id AND te.month_label = e.month_label
LEFT JOIN LATERAL (
    SELECT
        COALESCE(NULLIF(eg.name, ''), NULLIF(t.end_address, ''), NULLIF(t.end_district, ''), NULLIF(t.end_city, '')) AS place_name,
        COUNT(*) AS cnt
    FROM core.trips t
    LEFT JOIN core.geofences eg ON eg.id = t.end_geofence_id
    WHERE t.vehicle_id = e.vehicle_id
      AND to_char(t.started_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') = e.month_label
      AND COALESCE(NULLIF(eg.name, ''), NULLIF(t.end_address, ''), NULLIF(t.end_district, ''), NULLIF(t.end_city, '')) IS NOT NULL
    GROUP BY 1
    ORDER BY 2 DESC, 1 ASC
    LIMIT 1
) tp ON TRUE;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
