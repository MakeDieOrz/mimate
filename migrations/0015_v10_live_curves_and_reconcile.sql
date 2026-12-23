-- MiMate v1.0.0-rc.4: Expose live telemetry speed & SOC curve view for trips
-- without duplicating GPS track rows in analytics.v_drive_positions.

CREATE OR REPLACE VIEW analytics.v_drive_telemetry AS
SELECT
    t.id AS trip_id,
    s.vehicle_id,
    s.observed_at,
    s.speed_kmh,
    s.soc_percent,
    s.range_km,
    s.source
FROM core.trips t
JOIN core.telemetry_samples s
  ON s.vehicle_id = t.vehicle_id
 AND s.observed_at >= t.started_at - interval '1 minute'
 AND s.observed_at <= COALESCE(
        t.ended_at,
        t.started_at + GREATEST(COALESCE(t.duration_sec, 0), 0) * interval '1 second'
     ) + interval '1 minute'
WHERE s.speed_kmh IS NOT NULL OR s.soc_percent IS NOT NULL;
