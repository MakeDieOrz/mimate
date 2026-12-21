package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/mimate/mimate/internal/query"
	"github.com/mimate/mimate/internal/vault"
)

// VaultRotateReport summarizes a keyring re-encryption pass over vault.account_credentials.
type VaultRotateReport struct {
	CurrentKeyID     string `json:"current_key_id"`
	TotalCredentials int    `json:"total_credentials"`
	Rotated          int    `json:"rotated"`
}

// RotateVaultCredentials re-encrypts any stored credentials encrypted under an older
// key ID using the active key in r.kr inside a single atomic database transaction.
func (r *PGRepo) RotateVaultCredentials(ctx context.Context) (VaultRotateReport, error) {
	if r.kr == nil {
		return VaultRotateReport{}, vault.ErrNoKeys
	}
	rep := VaultRotateReport{CurrentKeyID: r.kr.CurrentKeyID()}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return rep, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT id, account_id, field_name, key_id, alg, nonce, ciphertext
		FROM vault.account_credentials
		ORDER BY id`)
	if err != nil {
		return rep, err
	}
	type credRow struct {
		id        int64
		accountID int64
		fieldName string
		env       vault.Envelope
	}
	var items []credRow
	for rows.Next() {
		var c credRow
		if err := rows.Scan(&c.id, &c.accountID, &c.fieldName, &c.env.KeyID, &c.env.Alg, &c.env.Nonce, &c.env.Ciphertext); err != nil {
			rows.Close()
			return rep, err
		}
		items = append(items, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, err
	}

	rep.TotalCredentials = len(items)
	for _, c := range items {
		updated, rotated, rerr := r.kr.Rotate(c.env, credAAD(c.accountID, c.fieldName))
		if rerr != nil {
			return rep, fmt.Errorf("storage: rotate credential %d (%s): %w", c.id, c.fieldName, rerr)
		}
		if !rotated {
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE vault.account_credentials
			SET key_id = $2, alg = $3, nonce = $4, ciphertext = $5, rotated_at = now(), updated_at = now()
			WHERE id = $1`,
			c.id, updated.KeyID, updated.Alg, updated.Nonce, updated.Ciphertext); err != nil {
			return rep, err
		}
		rep.Rotated++
	}
	if err := tx.Commit(ctx); err != nil {
		return rep, err
	}
	return rep, nil
}

// ExportBundle is a portable, strictly secret-free JSON export of MiMate analytics
// and configuration data. vault.* credentials are never included.
type ExportBundle struct {
	SchemaVersion string                      `json:"schema_version"`
	ExportedAt    time.Time                   `json:"exported_at"`
	Vehicles      []query.VehicleSummary      `json:"vehicles"`
	Geofences     []GeofenceRecord            `json:"geofences"`
	TariffPlans   []TariffPlanRecord          `json:"tariff_plans"`
	Trips         []query.TripSummary         `json:"trips"`
	Charges       []query.ChargeSummary       `json:"charges"`
	Maintenance   []query.MaintenanceSummary  `json:"maintenance"`
	HomeChargers  []query.HomeChargerSummary  `json:"home_chargers"`
	ADProgress    []query.ADProgressEntry     `json:"ad_progress"`
	Events        []query.VehicleEventSummary `json:"events"`
}

// BuildExportBundle collects strictly read-only analytics slices plus optional
// geofence/tariff configuration into a secret-free ExportBundle.
func BuildExportBundle(ctx context.Context, q query.Querier, geofences []GeofenceRecord, tariffs []TariffPlanRecord) (ExportBundle, error) {
	vehicles, err := q.ListVehicles(ctx)
	if err != nil {
		return ExportBundle{}, err
	}
	trips, err := q.QueryTrips(ctx, query.TripFilter{Limit: 200})
	if err != nil {
		return ExportBundle{}, err
	}
	charges, err := q.QueryCharges(ctx, query.ChargeFilter{Limit: 200})
	if err != nil {
		return ExportBundle{}, err
	}
	maint, err := q.GetMaintenance(ctx, 0)
	if err != nil {
		return ExportBundle{}, err
	}
	chargers, err := q.ListHomeChargers(ctx)
	if err != nil {
		return ExportBundle{}, err
	}
	ad, err := q.GetADProgress(ctx, 0, 365)
	if err != nil {
		return ExportBundle{}, err
	}
	events, err := q.QueryVehicleEvents(ctx, 0, 200)
	if err != nil {
		return ExportBundle{}, err
	}

	return ExportBundle{
		SchemaVersion: "1",
		ExportedAt:    time.Now().UTC(),
		Vehicles:      vehicles,
		Geofences:     geofences,
		TariffPlans:   tariffs,
		Trips:         trips,
		Charges:       charges,
		Maintenance:   maint,
		HomeChargers:  chargers,
		ADProgress:    ad,
		Events:        events,
	}, nil
}
