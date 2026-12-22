-- MiMate v0.13.0: Persist charging type & input energy, enrich analytics.v_charges,
-- and expose read-only wallbox/public-order detail views for Grafana charging analysis.

ALTER TABLE core.charging_sessions
    ADD COLUMN IF NOT EXISTS charge_type TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS energy_input_kwh DOUBLE PRECISION;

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
    c.reconciled_at,
    c.charge_type,
    c.energy_input_kwh,
    CASE
        WHEN COALESCE(c.energy_meter_kwh, c.energy_input_kwh) > 0
             AND c.energy_added_kwh > 0
             AND c.energy_added_kwh <= COALESCE(c.energy_meter_kwh, c.energy_input_kwh)
        THEN ROUND(((1.0 - c.energy_added_kwh / COALESCE(c.energy_meter_kwh, c.energy_input_kwh)) * 100.0)::numeric, 1)
        ELSE NULL
    END AS charge_loss_pct
FROM core.charging_sessions c
JOIN core.vehicles v ON v.id = c.vehicle_id
LEFT JOIN core.geofences g ON g.id = c.geofence_id;

CREATE OR REPLACE VIEW analytics.v_home_charger_sessions AS
SELECT
    h.id,
    h.charger_id,
    c.name AS charger_name,
    h.trade_id,
    h.plug_start_at,
    h.plug_end_at,
    h.active_minutes,
    h.meter_energy_kwh,
    h.error_code,
    h.reconciled_charge_id
FROM core.home_charger_sessions h
JOIN core.home_chargers c ON c.id = h.charger_id;

CREATE OR REPLACE VIEW analytics.v_public_charge_orders AS
SELECT
    o.id,
    o.order_id,
    o.station_name,
    o.created_at,
    o.energy_kwh,
    o.fee_rmb,
    o.order_status,
    o.completed,
    o.points_count,
    o.card_deduct_rmb,
    o.reconciled_charge_id
FROM core.public_charge_orders o;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
