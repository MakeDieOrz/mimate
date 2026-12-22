-- MiMate v0.14.0: Guard analytics.v_vampire_drain against negative drain
-- when a parking session spanned an overnight charging session.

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
    CASE
        WHEN p.start_soc IS NOT NULL AND p.end_soc IS NOT NULL AND p.end_soc <= p.start_soc + 1
        THEN GREATEST(p.start_soc - p.end_soc, 0)
        ELSE NULL
    END AS soc_lost_pct,
    p.start_range_km,
    p.end_range_km,
    CASE
        WHEN p.start_range_km IS NOT NULL AND p.end_range_km IS NOT NULL AND p.end_range_km <= p.start_range_km + 5
        THEN GREATEST(p.start_range_km - p.end_range_km, 0)
        ELSE NULL
    END AS range_lost_km,
    p.energy_lost_kwh,
    p.sleep_ratio,
    g.name AS geofence_name,
    p.parking_spot,
    p.sentry_active_sec,
    (p.sentry_active_sec > 0) AS sentry_enabled
FROM core.parking_sessions p
JOIN core.vehicles v ON v.id = p.vehicle_id
LEFT JOIN core.geofences g ON g.id = p.geofence_id;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
