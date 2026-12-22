package storage

import (
	"context"
	"fmt"
	"math"
	"sort"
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
		ORDER BY id
		FOR UPDATE`)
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
		ORDER BY key
		FOR UPDATE`)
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

// ExportScopeMetadata describes what slices and limits were included in an ExportBundle.
type ExportScopeMetadata struct {
	Mode           string         `json:"mode"` // "full", "analytics_only", "mock"
	ConfigIncluded bool           `json:"config_included"`
	ConfigReason   string         `json:"config_reason,omitempty"`
	Limits         map[string]int `json:"limits"`
	Counts         map[string]int `json:"counts"`
}

// ExportOptions tunes query limits and records scope provenance for BuildExportBundleWithOptions.
type ExportOptions struct {
	TripLimit      int
	ChargeLimit    int
	ADLimit        int
	EventLimit     int
	Mode           string
	ConfigIncluded bool
	ConfigReason   string
}

// ExportBundle is a portable, strictly secret-free JSON export of MiMate analytics
// and configuration data. vault.* credentials are never included.
type ExportBundle struct {
	SchemaVersion string                      `json:"schema_version"`
	ExportedAt    time.Time                   `json:"exported_at"`
	ExportScope   *ExportScopeMetadata        `json:"export_scope,omitempty"`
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
// geofence/tariff configuration into a secret-free ExportBundle using default limits.
func BuildExportBundle(ctx context.Context, q query.Querier, geofences []GeofenceRecord, tariffs []TariffPlanRecord) (ExportBundle, error) {
	return BuildExportBundleWithOptions(ctx, q, geofences, tariffs, ExportOptions{
		Mode:           "full",
		ConfigIncluded: true,
	})
}

// BuildExportBundleWithOptions builds an ExportBundle recording exact scope, limits, and counts.
func BuildExportBundleWithOptions(ctx context.Context, q query.Querier, geofences []GeofenceRecord, tariffs []TariffPlanRecord, opts ExportOptions) (ExportBundle, error) {
	tripLimit := opts.TripLimit
	if tripLimit <= 0 {
		tripLimit = 200
	}
	chargeLimit := opts.ChargeLimit
	if chargeLimit <= 0 {
		chargeLimit = 200
	}
	adLimit := opts.ADLimit
	if adLimit <= 0 {
		adLimit = 365
	}
	eventLimit := opts.EventLimit
	if eventLimit <= 0 {
		eventLimit = 200
	}
	mode := opts.Mode
	if mode == "" {
		mode = "full"
	}

	vehicles, err := q.ListVehicles(ctx)
	if err != nil {
		return ExportBundle{}, err
	}
	trips, err := q.QueryTrips(ctx, query.TripFilter{Limit: tripLimit})
	if err != nil {
		return ExportBundle{}, err
	}
	charges, err := q.QueryCharges(ctx, query.ChargeFilter{Limit: chargeLimit})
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
	ad, err := q.GetADProgress(ctx, 0, adLimit)
	if err != nil {
		return ExportBundle{}, err
	}
	events, err := q.QueryVehicleEvents(ctx, 0, eventLimit)
	if err != nil {
		return ExportBundle{}, err
	}

	scope := &ExportScopeMetadata{
		Mode:           mode,
		ConfigIncluded: opts.ConfigIncluded,
		ConfigReason:   opts.ConfigReason,
		Limits: map[string]int{
			"trips":       tripLimit,
			"charges":     chargeLimit,
			"ad_progress": adLimit,
			"events":      eventLimit,
		},
		Counts: map[string]int{
			"vehicles":      len(vehicles),
			"geofences":     len(geofences),
			"tariff_plans":  len(tariffs),
			"trips":         len(trips),
			"charges":       len(charges),
			"maintenance":   len(maint),
			"home_chargers": len(chargers),
			"ad_progress":   len(ad),
			"events":        len(events),
		},
	}

	return ExportBundle{
		SchemaVersion: "1",
		ExportedAt:    time.Now().UTC(),
		ExportScope:   scope,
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

// ImportConflict reports a same-name configuration mismatch encountered during import.
type ImportConflict struct {
	Kind   string `json:"kind"` // "tariff_plan" or "geofence"
	Name   string `json:"name"`
	Reason string `json:"reason"`
	Action string `json:"action"` // "skipped" or "overwritten"
}

// ImportOptions controls conflict handling during ExportBundle restore.
type ImportOptions struct {
	ConflictPolicy string // "skip" (default), "overwrite", or "error"
	DryRun         bool
}

// ImportReport summarizes records added or updated during an ExportBundle restore.
type ImportReport struct {
	TariffPlansImported   int              `json:"tariff_plans_imported"`
	TariffPeriodsImported int              `json:"tariff_periods_imported"`
	AnnualTiersImported   int              `json:"annual_tiers_imported"`
	GeofencesImported     int              `json:"geofences_imported"`
	Conflicts             []ImportConflict `json:"conflicts,omitempty"`
	DryRun                bool             `json:"dry_run,omitempty"`
}

// ImportTarget abstracts configuration persistence for idempotent backup import and dry-runs.
type ImportTarget interface {
	ListTariffPlans(ctx context.Context) ([]TariffPlanRecord, error)
	SaveTariffPlan(ctx context.Context, plan TariffPlanRecord) (int64, error)
	ListGeofences(ctx context.Context) ([]GeofenceRecord, error)
	CreateCircleGeofence(ctx context.Context, name string, lat, lon, radiusM float64, tariffPlanID *int64) (int64, error)
	UpdateGeofence(ctx context.Context, id int64, name string, lat, lon, radiusM float64, tariffPlanID *int64) error
}

var _ ImportTarget = (*PGRepo)(nil)

func tariffPlansEqual(a, b TariffPlanRecord) bool {
	if !strings.EqualFold(strings.TrimSpace(a.Currency), strings.TrimSpace(b.Currency)) {
		return false
	}
	if strings.TrimSpace(a.Description) != strings.TrimSpace(b.Description) {
		return false
	}
	if math.Abs(a.AnnualTierBaseKWh-b.AnnualTierBaseKWh) > 1e-6 {
		return false
	}
	if len(a.Periods) != len(b.Periods) || len(a.AnnualTiers) != len(b.AnnualTiers) {
		return false
	}
	normMask := func(m int) int {
		if m <= 0 || m > 127 {
			return 127
		}
		return m
	}
	pa := append([]TariffPeriodRecord(nil), a.Periods...)
	pb := append([]TariffPeriodRecord(nil), b.Periods...)
	sortP := func(s []TariffPeriodRecord) {
		sort.Slice(s, func(i, j int) bool {
			li, lj := strings.TrimSpace(s[i].Label), strings.TrimSpace(s[j].Label)
			if li != lj {
				return li < lj
			}
			if normMask(s[i].DayMask) != normMask(s[j].DayMask) {
				return normMask(s[i].DayMask) < normMask(s[j].DayMask)
			}
			if s[i].StartMinute != s[j].StartMinute {
				return s[i].StartMinute < s[j].StartMinute
			}
			if s[i].EndMinute != s[j].EndMinute {
				return s[i].EndMinute < s[j].EndMinute
			}
			return s[i].PricePerKWh < s[j].PricePerKWh
		})
	}
	sortP(pa)
	sortP(pb)
	for i := range pa {
		if strings.TrimSpace(pa[i].Label) != strings.TrimSpace(pb[i].Label) ||
			normMask(pa[i].DayMask) != normMask(pb[i].DayMask) ||
			pa[i].StartMinute != pb[i].StartMinute ||
			pa[i].EndMinute != pb[i].EndMinute ||
			math.Abs(pa[i].PricePerKWh-pb[i].PricePerKWh) > 1e-6 {
			return false
		}
	}
	ta := append([]TariffAnnualTierRecord(nil), a.AnnualTiers...)
	tb := append([]TariffAnnualTierRecord(nil), b.AnnualTiers...)
	sortT := func(s []TariffAnnualTierRecord) {
		sort.Slice(s, func(i, j int) bool {
			if s[i].MinKWh != s[j].MinKWh {
				return s[i].MinKWh < s[j].MinKWh
			}
			return s[i].TierIndex < s[j].TierIndex
		})
	}
	sortT(ta)
	sortT(tb)
	for i := range ta {
		if strings.TrimSpace(ta[i].Label) != strings.TrimSpace(tb[i].Label) ||
			math.Abs(ta[i].MinKWh-tb[i].MinKWh) > 1e-6 ||
			!strings.EqualFold(strings.TrimSpace(ta[i].PriceMode), strings.TrimSpace(tb[i].PriceMode)) ||
			math.Abs(ta[i].Rate-tb[i].Rate) > 1e-6 {
			return false
		}
		if (ta[i].MaxKWh == nil) != (tb[i].MaxKWh == nil) {
			return false
		}
		if ta[i].MaxKWh != nil && math.Abs(*ta[i].MaxKWh-*tb[i].MaxKWh) > 1e-6 {
			return false
		}
	}
	return true
}

func geofencesEqual(a, b GeofenceRecord, mappedPlanID *int64) bool {
	if math.Abs(a.CenterLat-b.CenterLat) > 1e-6 ||
		math.Abs(a.CenterLon-b.CenterLon) > 1e-6 ||
		math.Abs(a.RadiusMeters-b.RadiusMeters) > 1e-3 {
		return false
	}
	if (a.TariffPlanID == nil) != (mappedPlanID == nil) {
		return false
	}
	if a.TariffPlanID != nil && *a.TariffPlanID != *mappedPlanID {
		return false
	}
	return true
}

// ImportExportBundle idempotently restores full tariff plans (including annual tiers
// and base kWh) and circular geofences using the default "skip" conflict policy.
func ImportExportBundle(ctx context.Context, target ImportTarget, bundle ExportBundle) (ImportReport, error) {
	return ImportExportBundleWithOptions(ctx, target, bundle, ImportOptions{ConflictPolicy: "skip"})
}

// ImportExportBundleWithOptions restores full tariff plans and circular geofences
// with explicit conflict handling ("skip", "overwrite", or "error") and diff reporting.
func ImportExportBundleWithOptions(ctx context.Context, target ImportTarget, bundle ExportBundle, opts ImportOptions) (ImportReport, error) {
	if bundle.SchemaVersion != "1" {
		return ImportReport{}, fmt.Errorf("storage: unsupported export schema_version %q", bundle.SchemaVersion)
	}
	policy := strings.ToLower(strings.TrimSpace(opts.ConflictPolicy))
	if policy == "" {
		policy = "skip"
	}
	if policy != "skip" && policy != "overwrite" && policy != "error" {
		return ImportReport{}, fmt.Errorf("storage: invalid conflict policy %q (expected skip, overwrite, or error)", policy)
	}
	rep := ImportReport{DryRun: opts.DryRun}

	existingPlans, err := target.ListTariffPlans(ctx)
	if err != nil {
		return rep, err
	}
	planByName := make(map[string]TariffPlanRecord, len(existingPlans))
	for _, p := range existingPlans {
		planByName[strings.TrimSpace(p.Name)] = p
	}

	oldToNewPlanID := make(map[int64]int64, len(bundle.TariffPlans))
	for _, p := range bundle.TariffPlans {
		nameKey := strings.TrimSpace(p.Name)
		if nameKey == "" {
			continue
		}
		incoming := p
		incoming.ID = 0
		incoming.Name = nameKey
		existing, exists := planByName[nameKey]
		if !exists {
			newID, serr := target.SaveTariffPlan(ctx, incoming)
			if serr != nil {
				return rep, serr
			}
			incoming.ID = newID
			planByName[nameKey] = incoming
			oldToNewPlanID[p.ID] = newID
			rep.TariffPlansImported++
			rep.TariffPeriodsImported += len(incoming.Periods)
			rep.AnnualTiersImported += len(incoming.AnnualTiers)
			continue
		}

		oldToNewPlanID[p.ID] = existing.ID
		if tariffPlansEqual(existing, incoming) {
			continue
		}
		if policy == "error" {
			return rep, fmt.Errorf("storage: tariff plan conflict on %q (differs in currency, description, base kWh, periods, or annual tiers)", nameKey)
		}
		if policy == "overwrite" {
			incoming.ID = existing.ID
			if _, serr := target.SaveTariffPlan(ctx, incoming); serr != nil {
				return rep, serr
			}
			planByName[nameKey] = incoming
			rep.TariffPlansImported++
			rep.TariffPeriodsImported += len(incoming.Periods)
			rep.AnnualTiersImported += len(incoming.AnnualTiers)
			rep.Conflicts = append(rep.Conflicts, ImportConflict{
				Kind: "tariff_plan", Name: nameKey, Reason: "definition differs from existing plan", Action: "overwritten",
			})
		} else {
			rep.Conflicts = append(rep.Conflicts, ImportConflict{
				Kind: "tariff_plan", Name: nameKey, Reason: "definition differs from existing plan", Action: "skipped",
			})
		}
	}

	existingFences, err := target.ListGeofences(ctx)
	if err != nil {
		return rep, err
	}
	fenceByName := make(map[string]GeofenceRecord, len(existingFences))
	for _, f := range existingFences {
		fenceByName[strings.TrimSpace(f.Name)] = f
	}

	for _, g := range bundle.Geofences {
		nameKey := strings.TrimSpace(g.Name)
		if nameKey == "" {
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
		existing, exists := fenceByName[nameKey]
		if !exists {
			newID, cerr := target.CreateCircleGeofence(ctx, nameKey, g.CenterLat, g.CenterLon, g.RadiusMeters, mappedPlanID)
			if cerr != nil {
				return rep, cerr
			}
			fenceByName[nameKey] = GeofenceRecord{
				ID: newID, Name: nameKey, Kind: "circle",
				CenterLat: g.CenterLat, CenterLon: g.CenterLon,
				RadiusMeters: g.RadiusMeters, TariffPlanID: mappedPlanID,
			}
			rep.GeofencesImported++
			continue
		}
		if geofencesEqual(existing, g, mappedPlanID) {
			continue
		}
		if policy == "error" {
			return rep, fmt.Errorf("storage: geofence conflict on %q (differs in coordinates, radius, or tariff binding)", nameKey)
		}
		if policy == "overwrite" {
			if uerr := target.UpdateGeofence(ctx, existing.ID, nameKey, g.CenterLat, g.CenterLon, g.RadiusMeters, mappedPlanID); uerr != nil {
				return rep, uerr
			}
			existing.CenterLat = g.CenterLat
			existing.CenterLon = g.CenterLon
			existing.RadiusMeters = g.RadiusMeters
			existing.TariffPlanID = mappedPlanID
			fenceByName[nameKey] = existing
			rep.GeofencesImported++
			rep.Conflicts = append(rep.Conflicts, ImportConflict{
				Kind: "geofence", Name: nameKey, Reason: "coordinates, radius, or tariff binding differs", Action: "overwritten",
			})
		} else {
			rep.Conflicts = append(rep.Conflicts, ImportConflict{
				Kind: "geofence", Name: nameKey, Reason: "coordinates, radius, or tariff binding differs", Action: "skipped",
			})
		}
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

// NewMemoryImportTargetSeeded constructs a MemoryImportTarget pre-populated with existing
// configuration so dry-runs detect real conflicts against a live database without writing.
func NewMemoryImportTargetSeeded(plans []TariffPlanRecord, fences []GeofenceRecord) *MemoryImportTarget {
	var maxID int64
	cpPlans := make([]TariffPlanRecord, len(plans))
	for i, p := range plans {
		cp := p
		cp.Periods = append([]TariffPeriodRecord(nil), p.Periods...)
		cp.AnnualTiers = append([]TariffAnnualTierRecord(nil), p.AnnualTiers...)
		cpPlans[i] = cp
		if p.ID > maxID {
			maxID = p.ID
		}
	}
	cpFences := make([]GeofenceRecord, len(fences))
	for i, f := range fences {
		cpFences[i] = f
		if f.ID > maxID {
			maxID = f.ID
		}
	}
	return &MemoryImportTarget{
		Plans:     cpPlans,
		Geofences: cpFences,
		nextID:    maxID + 1,
	}
}

func (m *MemoryImportTarget) ListTariffPlans(context.Context) ([]TariffPlanRecord, error) {
	out := make([]TariffPlanRecord, len(m.Plans))
	for i, p := range m.Plans {
		cp := p
		cp.Periods = append([]TariffPeriodRecord(nil), p.Periods...)
		cp.AnnualTiers = append([]TariffAnnualTierRecord(nil), p.AnnualTiers...)
		out[i] = cp
	}
	return out, nil
}

func (m *MemoryImportTarget) SaveTariffPlan(_ context.Context, plan TariffPlanRecord) (int64, error) {
	cp := plan
	cp.Name = strings.TrimSpace(cp.Name)
	if cp.Name == "" {
		return 0, fmt.Errorf("storage: tariff plan name is required")
	}
	cp.Currency = strings.TrimSpace(strings.ToUpper(cp.Currency))
	if cp.Currency == "" {
		cp.Currency = "CNY"
	}
	cp.Periods = append([]TariffPeriodRecord(nil), plan.Periods...)
	cp.AnnualTiers = append([]TariffAnnualTierRecord(nil), plan.AnnualTiers...)
	if cp.ID <= 0 {
		cp.ID = m.nextID
		m.nextID++
		for i := range cp.Periods {
			cp.Periods[i].ID = m.nextID
			m.nextID++
			cp.Periods[i].PlanID = cp.ID
		}
		for i := range cp.AnnualTiers {
			cp.AnnualTiers[i].ID = m.nextID
			m.nextID++
			cp.AnnualTiers[i].PlanID = cp.ID
		}
		m.Plans = append(m.Plans, cp)
		return cp.ID, nil
	}
	for i := range m.Plans {
		if m.Plans[i].ID == cp.ID {
			for j := range cp.Periods {
				cp.Periods[j].PlanID = cp.ID
			}
			for j := range cp.AnnualTiers {
				cp.AnnualTiers[j].PlanID = cp.ID
			}
			m.Plans[i] = cp
			return cp.ID, nil
		}
	}
	return 0, fmt.Errorf("storage: tariff plan %d not found", cp.ID)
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

func (m *MemoryImportTarget) UpdateGeofence(_ context.Context, id int64, name string, lat, lon, radiusM float64, tariffPlanID *int64) error {
	for i := range m.Geofences {
		if m.Geofences[i].ID == id {
			m.Geofences[i].Name = name
			m.Geofences[i].CenterLat = lat
			m.Geofences[i].CenterLon = lon
			m.Geofences[i].RadiusMeters = radiusM
			m.Geofences[i].TariffPlanID = tariffPlanID
			return nil
		}
	}
	return fmt.Errorf("storage: geofence %d not found", id)
}
