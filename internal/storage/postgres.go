package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mimate/mimate/migrations"
)

// OpenPool opens a PostgreSQL connection pool tuned for low-memory NAS deployments.
func OpenPool(ctx context.Context, connString string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(connString)
	if err != nil {
		return nil, fmt.Errorf("storage: parse db config: %w", err)
	}
	if !strings.Contains(connString, "pool_max_conns") {
		cfg.MaxConns = 8
	}
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.HealthCheckPeriod = 1 * time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("storage: connect db: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("storage: ping db: %w", err)
	}
	return pool, nil
}

// RunMigrations executes embedded SQL migrations in lexical order inside a
// dedicated core schema_migrations ledger.
func RunMigrations(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, `
		CREATE SCHEMA IF NOT EXISTS core;
		CREATE TABLE IF NOT EXISTS core.schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);`); err != nil {
		return fmt.Errorf("storage: init schema_migrations: %w", err)
	}

	entries, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		return err
	}
	sort.Strings(entries)

	for _, name := range entries {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM core.schema_migrations WHERE version = $1)`, name).Scan(&exists); err != nil {
			return fmt.Errorf("storage: check migration %s: %w", name, err)
		}
		if exists {
			continue
		}
		sqlBytes, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			return fmt.Errorf("storage: read migration %s: %w", name, err)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("storage: apply migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO core.schema_migrations (version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("storage: record migration %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	// Fresh databases created at v0.15.1+ never contain legacy GCJ-02 cloud_history
	// tracks; mark the one-time repair complete immediately so newly inserted WGS-84
	// coordinates are never double-shifted on the first enrichment run.
	if _, err := pool.Exec(ctx, `
		INSERT INTO core.app_settings (key, value, updated_at)
		SELECT 'repair_v151_gcj02_tracks_done', '1', now()
		WHERE NOT EXISTS (SELECT 1 FROM core.trip_positions WHERE source = 'cloud_history' LIMIT 1)
		  AND NOT EXISTS (SELECT 1 FROM core.charging_sessions WHERE source = 'cloud_history' AND wgs84_lat IS NOT NULL LIMIT 1)
		ON CONFLICT (key) DO NOTHING`); err != nil {
		return fmt.Errorf("storage: init fresh gcj02 repair guard: %w", err)
	}
	return nil
}

// ParseDSNIdentity extracts user, password, and database name from a PostgreSQL DSN.
// Error messages never include the raw DSN or password.
func ParseDSNIdentity(connString string) (user, password, database string, err error) {
	cfg, perr := pgxpool.ParseConfig(connString)
	if perr != nil {
		return "", "", "", errors.New("storage: invalid PostgreSQL DSN")
	}
	return cfg.ConnConfig.User, cfg.ConnConfig.Password, cfg.ConnConfig.Database, nil
}

// EnsureReadOnlyRoleFromDSN idempotently creates or updates the dedicated
// read-only database role referenced by roDSN with SELECT-only access to
// analytics.* views and zero privileges on vault.* or core.*.
// This removes any need to mount migrations/init-roles.sh on NAS deployments.
func EnsureReadOnlyRoleFromDSN(ctx context.Context, rwPool *pgxpool.Pool, rwDSN, roDSN string) error {
	if roDSN == "" {
		return nil
	}
	rwUser, _, rwDB, err := ParseDSNIdentity(rwDSN)
	if err != nil {
		return err
	}
	roUser, roPass, roDB, err := ParseDSNIdentity(roDSN)
	if err != nil {
		return err
	}
	if roUser == "" || roPass == "" || roUser == rwUser {
		return nil
	}
	if roDB == "" {
		roDB = rwDB
	}
	if roDB == "" {
		return errors.New("storage: database name missing in DSN")
	}

	tx, err := rwPool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		SELECT set_config('mimate.ro_user', $1, true),
		       set_config('mimate.ro_pass', $2, true),
		       set_config('mimate.ro_db', $3, true)`,
		roUser, roPass, roDB); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
DO $$
DECLARE
  v_user TEXT := current_setting('mimate.ro_user');
  v_pass TEXT := current_setting('mimate.ro_pass');
  v_db   TEXT := current_setting('mimate.ro_db');
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = v_user) THEN
    EXECUTE format('CREATE ROLE %I LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT', v_user, v_pass);
  ELSE
    EXECUTE format('ALTER ROLE %I WITH LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT', v_user, v_pass);
  END IF;

  EXECUTE 'REVOKE ALL ON SCHEMA vault FROM PUBLIC';
  EXECUTE 'REVOKE ALL ON SCHEMA core FROM PUBLIC';
  EXECUTE 'REVOKE ALL ON SCHEMA analytics FROM PUBLIC';

  EXECUTE format('REVOKE ALL ON SCHEMA vault FROM %I', v_user);
  EXECUTE format('REVOKE ALL ON SCHEMA core FROM %I', v_user);

  EXECUTE format('GRANT CONNECT ON DATABASE %I TO %I', v_db, v_user);
  EXECUTE format('GRANT USAGE ON SCHEMA analytics TO %I', v_user);
  EXECUTE format('GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO %I', v_user);
  EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA analytics GRANT SELECT ON TABLES TO %I', v_user);
END $$;`); err != nil {
		return fmt.Errorf("storage: ensure read-only role failed: %w", err)
	}
	return tx.Commit(ctx)
}
