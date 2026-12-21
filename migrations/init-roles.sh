#!/bin/sh
set -eu

# Executed automatically by postgres official image on first initialization.
# Grants mimate_grafana_ro strictly SELECT privileges on analytics.* views,
# keeping vault.* and core.* completely inaccessible to Grafana and RO tools.

RO_USER="${GRAFANA_DB_USER:-mimate_grafana_ro}"
RO_PASS="${GRAFANA_DB_PASSWORD:?GRAFANA_DB_PASSWORD must be set}"

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v db_name="$POSTGRES_DB" -v ro_user="$RO_USER" -v ro_pass="$RO_PASS" <<'EOSQL'
CREATE SCHEMA IF NOT EXISTS vault;
CREATE SCHEMA IF NOT EXISTS core;
CREATE SCHEMA IF NOT EXISTS analytics;

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = :'ro_user') THEN
    EXECUTE format('CREATE ROLE %I LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT', :'ro_user', :'ro_pass');
  END IF;
END
$$;

REVOKE ALL ON SCHEMA vault FROM PUBLIC;
REVOKE ALL ON SCHEMA core FROM PUBLIC;
REVOKE ALL ON SCHEMA analytics FROM PUBLIC;

REVOKE ALL ON SCHEMA vault FROM :"ro_user";
REVOKE ALL ON SCHEMA core FROM :"ro_user";

GRANT CONNECT ON DATABASE :"db_name" TO :"ro_user";
GRANT USAGE ON SCHEMA analytics TO :"ro_user";
GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO :"ro_user";
ALTER DEFAULT PRIVILEGES IN SCHEMA analytics GRANT SELECT ON TABLES TO :"ro_user";
EOSQL
