package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mimate/mimate/internal/query"
	"github.com/mimate/mimate/internal/vault"
)

// VaultRotateReport summarizes a keyring re-encryption pass over vault.account_credentials
// and vault.app_secrets.
type VaultRotateReport struct {
	CurrentKeyID     string `json:"current_key_id"`
	TotalCredentials int    `json:"total_credentials"`
	Rotated          int    `json:"rotated"`
}

// RotateVaultCredentials re-encrypts any stored credentials and encrypted app settings
// encrypted under an older key ID using the active key in r.kr inside a single atomic transaction.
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

	srows, err := tx.Query(ctx, `
		SELECT key, key_id, alg, nonce, ciphertext
		FROM vault.app_secrets
		ORDER BY key`)
	if err != nil {
		return rep, err
	}
	type secretRow struct {
		key string
		env vault.Envelope
	}
	var secretItems []secretRow
	for srows.Next() {
		var sr secretRow
		if err := srows.Scan(&sr.key, &sr.env.KeyID, &sr.env.Alg, &sr.env.Nonce, &sr.env.Ciphertext); err != nil {
			srows.Close()
			return rep, err
		}
		secretItems = append(secretItems, sr)
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return rep, err
	}

	rep.TotalCredentials += len(secretItems)
	for _, sr := range secretItems {
		updated, rotated, rerr := r.kr.Rotate(sr.env, appSecretAAD(sr.key))
		if rerr != nil {
			return rep, fmt.Errorf("storage: rotate app secret %q: %w", sr.key, rerr)
		}
		if !rotated {
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE vault.app_secrets
			SET key_id = $2, alg = $3, nonce = $4, ciphertext = $5, rotated_at = now(), updated_at = now()
			WHERE key = $1`,
			sr.key, updated.KeyID, updated.Alg, updated.Nonce, updated.Ciphertext); err != nil {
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

// ImportReport summarizes records added during an idempotent ExportBundle restore.
type ImportReport struct {
	TariffPlansImported   int `json:"tariff_plans_imported"`
	TariffPeriodsImported int `json:"tariff_periods_imported"`
	GeofencesImported     int `json:"geofences_imported"`
}

// ImportTarget abstracts configuration persistence for idempotent backup import and dry-runs.
type ImportTarget interface {
	ListTariffPlans(ctx context.Context) ([]TariffPlanRecord, error)
	CreateTariffPlan(ctx context.Context, name, currency, description string) (int64, error)
	AddTariffPeriod(ctx context.Context, planID int64, label string, dayMask, startMin, endMin int, pricePerKWh float64) (int64, error)
	ListGeofences(ctx context.Context) ([]GeofenceRecord, error)
	CreateCircleGeofence(ctx context.Context, name string, lat, lon, radiusM float64, tariffPlanID *int64) (int64, error)
}

var _ ImportTarget = (*PGRepo)(nil)

// ImportExportBundle idempotently restores tariff plans, pricing periods, and
// circular geofences from a schema_version="1" ExportBundle, remapping TariffPlanIDs.
func ImportExportBundle(ctx context.Context, target ImportTarget, bundle ExportBundle) (ImportReport, error) {
	if bundle.SchemaVersion != "1" {
		return ImportReport{}, fmt.Errorf("storage: unsupported export schema_version %q", bundle.SchemaVersion)
	}
	var rep ImportReport

	existingPlans, err := target.ListTariffPlans(ctx)
	if err != nil {
		return rep, err
	}
	planIDByName := make(map[string]int64, len(existingPlans))
	periodSet := make(map[string]bool)
	periodKey := func(planID int64, label string, dayMask, startMin, endMin int) string {
		return fmt.Sprintf("%d|%s|%d|%d|%d", planID, strings.TrimSpace(label), dayMask, startMin, endMin)
	}
	for _, p := range existingPlans {
		nameKey := strings.TrimSpace(p.Name)
		planIDByName[nameKey] = p.ID
		for _, tp := range p.Periods {
			periodSet[periodKey(p.ID, tp.Label, tp.DayMask, tp.StartMinute, tp.EndMinute)] = true
		}
	}

	oldToNewPlanID := make(map[int64]int64, len(bundle.TariffPlans))
	for _, p := range bundle.TariffPlans {
		nameKey := strings.TrimSpace(p.Name)
		if nameKey == "" {
			continue
		}
		targetPlanID, exists := planIDByName[nameKey]
		if !exists {
			newID, cerr := target.CreateTariffPlan(ctx, nameKey, p.Currency, p.Description)
			if cerr != nil {
				return rep, cerr
			}
			targetPlanID = newID
			planIDByName[nameKey] = newID
			rep.TariffPlansImported++
		}
		oldToNewPlanID[p.ID] = targetPlanID

		for _, tp := range p.Periods {
			pk := periodKey(targetPlanID, tp.Label, tp.DayMask, tp.StartMinute, tp.EndMinute)
			if periodSet[pk] {
				continue
			}
			if _, aerr := target.AddTariffPeriod(ctx, targetPlanID, tp.Label, tp.DayMask, tp.StartMinute, tp.EndMinute, tp.PricePerKWh); aerr != nil {
				return rep, aerr
			}
			periodSet[pk] = true
			rep.TariffPeriodsImported++
		}
	}

	existingFences, err := target.ListGeofences(ctx)
	if err != nil {
		return rep, err
	}
	fenceNames := make(map[string]bool, len(existingFences))
	for _, f := range existingFences {
		fenceNames[strings.TrimSpace(f.Name)] = true
	}

	for _, g := range bundle.Geofences {
		nameKey := strings.TrimSpace(g.Name)
		if nameKey == "" || fenceNames[nameKey] {
			continue
		}
		if g.Kind != "" && g.Kind != "circle" {
			continue
		}
		var mappedPlanID *int64
		if g.TariffPlanID != nil {
			if nid, ok := oldToNewPlanID[*g.TariffPlanID]; ok {
				cp := nid
				mappedPlanID = &cp
			}
		}
		if _, cerr := target.CreateCircleGeofence(ctx, nameKey, g.CenterLat, g.CenterLon, g.RadiusMeters, mappedPlanID); cerr != nil {
			return rep, cerr
		}
		fenceNames[nameKey] = true
		rep.GeofencesImported++
	}
	return rep, nil
}

// MemoryImportTarget is an in-memory ImportTarget used for dry-runs and unit tests.
type MemoryImportTarget struct {
	Plans     []TariffPlanRecord
	Geofences []GeofenceRecord
	nextID    int64
}

// NewMemoryImportTarget constructs an empty MemoryImportTarget.
func NewMemoryImportTarget() *MemoryImportTarget {
	return &MemoryImportTarget{nextID: 1}
}

func (m *MemoryImportTarget) ListTariffPlans(context.Context) ([]TariffPlanRecord, error) {
	return append([]TariffPlanRecord(nil), m.Plans...), nil
}
func (m *MemoryImportTarget) CreateTariffPlan(_ context.Context, name, currency, description string) (int64, error) {
	id := m.nextID
	m.nextID++
	m.Plans = append(m.Plans, TariffPlanRecord{ID: id, Name: name, Currency: currency, Description: description})
	return id, nil
}
func (m *MemoryImportTarget) AddTariffPeriod(_ context.Context, planID int64, label string, dayMask, startMin, endMin int, pricePerKWh float64) (int64, error) {
	id := m.nextID
	m.nextID++
	for i := range m.Plans {
		if m.Plans[i].ID == planID {
			m.Plans[i].Periods = append(m.Plans[i].Periods, TariffPeriodRecord{
				ID: id, PlanID: planID, Label: label, DayMask: dayMask,
				StartMinute: startMin, EndMinute: endMin, PricePerKWh: pricePerKWh,
			})
			break
		}
	}
	return id, nil
}
func (m *MemoryImportTarget) ListGeofences(context.Context) ([]GeofenceRecord, error) {
	return append([]GeofenceRecord(nil), m.Geofences...), nil
}
func (m *MemoryImportTarget) CreateCircleGeofence(_ context.Context, name string, lat, lon, radiusM float64, tariffPlanID *int64) (int64, error) {
	id := m.nextID
	m.nextID++
	m.Geofences = append(m.Geofences, GeofenceRecord{
		ID: id, Name: name, Kind: "circle", CenterLat: lat, CenterLon: lon,
		RadiusMeters: radiusM, TariffPlanID: tariffPlanID,
	})
	return id, nil
}
