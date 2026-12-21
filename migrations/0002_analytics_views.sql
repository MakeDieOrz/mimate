-- MiMate v0.1 Stable Read-Only Analytics Views
-- These views are the formal versioned interface for Grafana, CLI, and MCP.
-- Intentionally standard PostgreSQL views (NOT SECURITY INVOKER) so the
-- mimate_grafana_ro role can SELECT analytics.* with zero privileges on
-- core.* or vault.*.

CREATE OR REPLACE VIEW analytics.v_vehicles AS
SELECT
    v.id,
    v.display_name,
    v.model,
    v.plate,
    v.battery_capacity_kwh,
    v.range_mode,
    v.ownership_source,
    v.collector_state,
    v.vehicle_activity,
    v.enabled,
    v.updated_at
FROM core.vehicles v;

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
    s.wgs84_lon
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
    s.wgs84_lon
FROM core.telemetry_samples s;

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
    t.reconciled_at
FROM core.trips t
JOIN core.vehicles v ON v.id = t.vehicle_id
LEFT JOIN core.geofences sg ON sg.id = t.start_geofence_id
LEFT JOIN core.geofences eg ON eg.id = t.end_geofence_id;

CREATE OR REPLACE VIEW analytics.v_drive_positions AS
SELECT
    p.trip_id,
    p.vehicle_id,
    p.observed_at,
    p.wgs84_lat,
    p.wgs84_lon,
    p.speed_kmh,
    p.soc_percent,
    p.range_km,
    p.elevation_m,
    p.source
FROM core.trip_positions p;

CREATE OR REPLACE VIEW analytics.v_charges AS
SELECT
    c.id,
    c.vehicle_id,
    v.display_name,
    c.source,
    c.quality,
    c.started_at,
    c.ended_at,
    c.duration_sec,
    c.start_soc,
    c.end_soc,
    c.start_range_km,
    c.end_range_km,
    COALESCE(c.energy_meter_kwh, c.energy_added_kwh) AS effective_energy_kwh,
    c.energy_added_kwh,
    c.energy_meter_kwh,
    c.energy_source_priority,
    c.max_power_kw,
    g.name AS geofence_name,
    c.location_name,
    COALESCE(c.manual_cost, c.estimated_cost) AS effective_cost,
    c.estimated_cost,
    c.manual_cost,
    c.points_used,
    c.cost_currency,
    c.cost_breakdown,
    c.wgs84_lat,
    c.wgs84_lon,
    c.reconciled_at
FROM core.charging_sessions c
JOIN core.vehicles v ON v.id = c.vehicle_id
LEFT JOIN core.geofences g ON g.id = c.geofence_id;

CREATE OR REPLACE VIEW analytics.v_charge_samples AS
SELECT
    cs.session_id,
    cs.vehicle_id,
    cs.observed_at,
    cs.soc_percent,
    cs.range_km,
    cs.power_kw,
    cs.voltage_v,
    cs.current_a,
    cs.temp_c,
    cs.source
FROM core.charging_samples cs;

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
    p.parking_spot
FROM core.parking_sessions p
JOIN core.vehicles v ON v.id = p.vehicle_id
LEFT JOIN core.geofences g ON g.id = p.geofence_id;

CREATE OR REPLACE VIEW analytics.v_efficiency AS
SELECT
    t.vehicle_id,
    v.display_name,
    date_trunc('month', t.started_at) AS month,
    COUNT(*) AS trip_count,
    COALESCE(SUM(t.distance_km), 0) AS total_distance_km,
    COALESCE(SUM(t.energy_used_kwh), 0) AS total_energy_used_kwh,
    COALESCE(SUM(t.energy_regen_kwh), 0) AS total_energy_regen_kwh,
    COALESCE(SUM(t.assisted_drive_km), 0) AS total_assisted_km,
    CASE
        WHEN COALESCE(SUM(t.distance_km), 0) > 0
        THEN (COALESCE(SUM(t.energy_used_kwh), 0) / SUM(t.distance_km)) * 100.0
        ELSE NULL
    END AS avg_kwh_per_100km
FROM core.trips t
JOIN core.vehicles v ON v.id = t.vehicle_id
GROUP BY t.vehicle_id, v.display_name, date_trunc('month', t.started_at);

CREATE OR REPLACE VIEW analytics.v_footprint AS
SELECT
    t.vehicle_id,
    t.end_province AS province,
    t.end_city AS city,
    t.end_adcode AS adcode,
    COUNT(*) AS visit_count,
    MIN(t.started_at) AS first_visited_at,
    MAX(COALESCE(t.ended_at, t.started_at)) AS last_visited_at
FROM core.trips t
WHERE t.end_city IS NOT NULL AND t.end_city <> ''
GROUP BY t.vehicle_id, t.end_province, t.end_city, t.end_adcode;

CREATE OR REPLACE VIEW analytics.v_system_health AS
SELECT
    r.id,
    r.vehicle_id,
    r.stream,
    r.status,
    r.http_status,
    r.latency_ms,
    r.items_synced,
    r.error_message,
    r.started_at,
    r.finished_at
FROM core.sync_runs r;
