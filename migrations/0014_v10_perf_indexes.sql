-- MiMate v1.0.0-rc.1: Targeted performance indexes for reconciliation LATERAL joins,
-- district ranking, GPS fallback lookups, and parking/trip timeline queries.
-- NOTE: mimate_grafana_ro MUST retain zero access to core.* and vault.* schemas.

CREATE INDEX IF NOT EXISTS idx_home_charger_sessions_reconciled
    ON core.home_charger_sessions (reconciled_charge_id)
    WHERE reconciled_charge_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_public_charge_orders_reconciled
    ON core.public_charge_orders (reconciled_charge_id)
    WHERE reconciled_charge_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_trips_vehicle_ended
    ON core.trips (vehicle_id, ended_at DESC);

CREATE INDEX IF NOT EXISTS idx_trips_vehicle_end_district
    ON core.trips (vehicle_id, end_district)
    WHERE end_district IS NOT NULL AND end_district <> '';

CREATE INDEX IF NOT EXISTS idx_telemetry_samples_vehicle_gps
    ON core.telemetry_samples (vehicle_id, observed_at DESC)
    WHERE wgs84_lat IS NOT NULL AND wgs84_lon IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_parking_sessions_vehicle_ended
    ON core.parking_sessions (vehicle_id, ended_at);

CREATE INDEX IF NOT EXISTS idx_trip_positions_vehicle_time
    ON core.trip_positions (vehicle_id, observed_at DESC);
