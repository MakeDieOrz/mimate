-- MiMate v0.18.0: Annual tiered electricity pricing (按年阶梯电价) &
-- direct home wallbox charger tariff plan binding.
-- NOTE: mimate_grafana_ro MUST retain zero access to core.* and vault.* schemas.

ALTER TABLE core.tariff_plans
    ADD COLUMN IF NOT EXISTS annual_tier_base_kwh DOUBLE PRECISION NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS core.tariff_annual_tiers (
    id                  BIGSERIAL PRIMARY KEY,
    plan_id             BIGINT NOT NULL REFERENCES core.tariff_plans(id) ON DELETE CASCADE,
    tier_index          SMALLINT NOT NULL,
    label               TEXT NOT NULL,
    min_kwh             DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_kwh             DOUBLE PRECISION,
    price_mode          TEXT NOT NULL DEFAULT 'surcharge'
                        CHECK (price_mode IN ('surcharge', 'override')),
    price_delta_or_rate NUMERIC(10, 4) NOT NULL DEFAULT 0,
    UNIQUE (plan_id, tier_index)
);

ALTER TABLE core.home_chargers
    ADD COLUMN IF NOT EXISTS tariff_plan_id BIGINT REFERENCES core.tariff_plans(id) ON DELETE SET NULL;

-- Preserve exact existing column order (1..11) from 0003 and append 12..13 at the end.
CREATE OR REPLACE VIEW analytics.v_home_chargers AS
SELECT
    h.id,
    h.name,
    h.model,
    h.firmware_version,
    h.online_status,
    h.signal_level,
    h.clock_charge_status,
    h.month_kwh,
    h.year_kwh,
    h.bound_vid,
    h.updated_at,
    h.tariff_plan_id,
    COALESCE(t.name, '') AS tariff_name
FROM core.home_chargers h
LEFT JOIN core.tariff_plans t ON t.id = h.tariff_plan_id;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mimate_grafana_ro') THEN
        GRANT USAGE ON SCHEMA analytics TO mimate_grafana_ro;
        GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro;
    END IF;
END $$;
