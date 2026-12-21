-- MiMate v0.10.0: PostgreSQL-backed runtime settings & encrypted secret settings.
-- NOTE: mimate_grafana_ro MUST retain zero access to core.* and vault.* schemas.

CREATE TABLE IF NOT EXISTS core.app_settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS vault.app_secrets (
    key        TEXT PRIMARY KEY,
    key_id     TEXT NOT NULL,
    alg        TEXT NOT NULL DEFAULT 'AES-256-GCM',
    nonce      BYTEA NOT NULL,
    ciphertext BYTEA NOT NULL,
    rotated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
