package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// AccountHealthRecord contains strictly non-secret account operational metadata.
type AccountHealthRecord struct {
	ID            int64
	Label         string
	LoginMode     string
	Status        string
	LastErrorCode string
	LastRenewedAt *time.Time
	UpdatedAt     time.Time
}

// GeofenceRecord represents a configured circular geofence optionally bound to a TOU tariff plan.
type GeofenceRecord struct {
	ID           int64
	Name         string
	Kind         string
	CenterLat    float64
	CenterLon    float64
	RadiusMeters float64
	TariffPlanID *int64
	TariffName   string
}

// TariffPeriodRecord represents a single time-of-use electricity pricing window.
type TariffPeriodRecord struct {
	ID          int64
	PlanID      int64
	Label       string
	DayMask     int
	StartMinute int
	EndMinute   int
	PricePerKWh float64
}

// TariffAnnualTierRecord represents one annual cumulative kWh bracket for a tariff plan.
type TariffAnnualTierRecord struct {
	ID        int64
	PlanID    int64
	TierIndex int
	Label     string
	MinKWh    float64
	MaxKWh    *float64
	PriceMode string // "surcharge" or "override"
	Rate      float64
}

// TariffPlanRecord groups time-of-use pricing periods and optional annual tiers under a named tariff plan.
type TariffPlanRecord struct {
	ID                int64
	Name              string
	Currency          string
	Description       string
	AnnualTierBaseKWh float64
	Periods           []TariffPeriodRecord
	AnnualTiers       []TariffAnnualTierRecord
}

// HomeChargerAdminRecord represents a bound home wallbox charger and its optional tariff plan binding.
type HomeChargerAdminRecord struct {
	ID           int64
	Name         string
	Model        string
	MonthKWh     *float64
	YearKWh      *float64
	TariffPlanID *int64
	TariffName   string
}

// ListGeofences returns all configured geofences joined with their assigned tariff plan name.
func (r *PGRepo) ListGeofences(ctx context.Context) ([]GeofenceRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT g.id, g.name, g.kind, COALESCE(g.center_lat, 0), COALESCE(g.center_lon, 0),
		       COALESCE(g.radius_meters, 0), g.tariff_plan_id, COALESCE(t.name, '')
		FROM core.geofences g
		LEFT JOIN core.tariff_plans t ON t.id = g.tariff_plan_id
		ORDER BY g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GeofenceRecord
	for rows.Next() {
		var g GeofenceRecord
		if err := rows.Scan(&g.ID, &g.Name, &g.Kind, &g.CenterLat, &g.CenterLon, &g.RadiusMeters, &g.TariffPlanID, &g.TariffName); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// CreateCircleGeofence inserts a circular WGS-84 geofence.
func (r *PGRepo) CreateCircleGeofence(ctx context.Context, name string, lat, lon, radiusM float64, tariffPlanID *int64) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, errors.New("storage: geofence name is required")
	}
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 || radiusM <= 0 {
		return 0, errors.New("storage: invalid geofence coordinates or radius")
	}
	var id int64
	err := r.pool.QueryRow(ctx, `
		INSERT INTO core.geofences (name, kind, center_lat, center_lon, radius_meters, tariff_plan_id, updated_at)
		VALUES ($1, 'circle', $2, $3, $4, $5, now())
		RETURNING id`,
		name, lat, lon, radiusM, tariffPlanID).Scan(&id)
	return id, err
}

// UpdateGeofence updates an existing circular WGS-84 geofence.
func (r *PGRepo) UpdateGeofence(ctx context.Context, id int64, name string, lat, lon, radiusM float64, tariffPlanID *int64) error {
	name = strings.TrimSpace(name)
	if id <= 0 || name == "" {
		return errors.New("storage: geofence id and name are required")
	}
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 || radiusM <= 0 {
		return errors.New("storage: invalid geofence coordinates or radius")
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE core.geofences
		SET name = $2, center_lat = $3, center_lon = $4, radius_meters = $5, tariff_plan_id = $6, updated_at = now()
		WHERE id = $1`,
		id, name, lat, lon, radiusM, tariffPlanID)
	return err
}

// DeleteGeofence deletes a geofence by ID.
func (r *PGRepo) DeleteGeofence(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("storage: invalid geofence id")
	}
	_, err := r.pool.Exec(ctx, `DELETE FROM core.geofences WHERE id = $1`, id)
	return err
}

// ListTariffPlans returns all tariff plans with their ordered TOU periods and annual tiers.
func (r *PGRepo) ListTariffPlans(ctx context.Context) ([]TariffPlanRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, name, currency, description, COALESCE(annual_tier_base_kwh, 0)
		FROM core.tariff_plans
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plans []TariffPlanRecord
	idxByID := make(map[int64]int)
	for rows.Next() {
		var p TariffPlanRecord
		if err := rows.Scan(&p.ID, &p.Name, &p.Currency, &p.Description, &p.AnnualTierBaseKWh); err != nil {
			return nil, err
		}
		idxByID[p.ID] = len(plans)
		plans = append(plans, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(plans) == 0 {
		return plans, nil
	}

	prows, err := r.pool.Query(ctx, `
		SELECT id, plan_id, label, day_mask, start_minute, end_minute, price_per_kwh::double precision
		FROM core.tariff_periods
		ORDER BY plan_id, start_minute, id`)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var tp TariffPeriodRecord
		if err := prows.Scan(&tp.ID, &tp.PlanID, &tp.Label, &tp.DayMask, &tp.StartMinute, &tp.EndMinute, &tp.PricePerKWh); err != nil {
			return nil, err
		}
		if idx, ok := idxByID[tp.PlanID]; ok {
			plans[idx].Periods = append(plans[idx].Periods, tp)
		}
	}
	if err := prows.Err(); err != nil {
		return nil, err
	}

	trows, err := r.pool.Query(ctx, `
		SELECT id, plan_id, tier_index, label, min_kwh, max_kwh, price_mode, price_delta_or_rate::double precision
		FROM core.tariff_annual_tiers
		ORDER BY plan_id, min_kwh, tier_index, id`)
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var tr TariffAnnualTierRecord
		if err := trows.Scan(&tr.ID, &tr.PlanID, &tr.TierIndex, &tr.Label, &tr.MinKWh, &tr.MaxKWh, &tr.PriceMode, &tr.Rate); err != nil {
			return nil, err
		}
		if idx, ok := idxByID[tr.PlanID]; ok {
			plans[idx].AnnualTiers = append(plans[idx].AnnualTiers, tr)
		}
	}
	return plans, trows.Err()
}

// CreateTariffPlan inserts a new named TOU tariff plan.
func (r *PGRepo) CreateTariffPlan(ctx context.Context, name, currency, description string) (int64, error) {
	name = strings.TrimSpace(name)
	currency = strings.TrimSpace(strings.ToUpper(currency))
	if name == "" {
		return 0, errors.New("storage: tariff plan name is required")
	}
	if currency == "" {
		currency = "CNY"
	}
	var id int64
	err := r.pool.QueryRow(ctx, `
		INSERT INTO core.tariff_plans (name, currency, description, updated_at)
		VALUES ($1, $2, $3, now())
		RETURNING id`,
		name, currency, strings.TrimSpace(description)).Scan(&id)
	return id, err
}

// AddTariffPeriod adds a pricing period to an existing tariff plan.
func (r *PGRepo) AddTariffPeriod(ctx context.Context, planID int64, label string, dayMask, startMin, endMin int, pricePerKWh float64) (int64, error) {
	label = strings.TrimSpace(label)
	if planID <= 0 || label == "" {
		return 0, errors.New("storage: plan id and period label are required")
	}
	if dayMask <= 0 || dayMask > 127 {
		dayMask = 127
	}
	if startMin < 0 || startMin >= 1440 || endMin <= 0 || endMin > 1440 || startMin == endMin {
		return 0, fmt.Errorf("storage: invalid period window %d..%d", startMin, endMin)
	}
	if pricePerKWh < 0 {
		return 0, errors.New("storage: price_per_kwh must be non-negative")
	}
	var id int64
	err := r.pool.QueryRow(ctx, `
		INSERT INTO core.tariff_periods (plan_id, label, day_mask, start_minute, end_minute, price_per_kwh)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id`,
		planID, label, dayMask, startMin, endMin, pricePerKWh).Scan(&id)
	return id, err
}

// DeleteTariffPeriod removes a single time-of-use period row.
func (r *PGRepo) DeleteTariffPeriod(ctx context.Context, periodID int64) error {
	if periodID <= 0 {
		return errors.New("storage: invalid period id")
	}
	_, err := r.pool.Exec(ctx, `DELETE FROM core.tariff_periods WHERE id = $1`, periodID)
	return err
}

// SaveTariffPlan atomically creates or updates a tariff plan along with all of its
// time-of-use periods and annual cumulative kWh tiers inside one transaction.
func (r *PGRepo) SaveTariffPlan(ctx context.Context, plan TariffPlanRecord) (int64, error) {
	name := strings.TrimSpace(plan.Name)
	if name == "" {
		return 0, errors.New("storage: tariff plan name is required")
	}
	currency := strings.TrimSpace(strings.ToUpper(plan.Currency))
	if currency == "" {
		currency = "CNY"
	}
	if plan.AnnualTierBaseKWh < 0 {
		return 0, errors.New("storage: annual_tier_base_kwh must be non-negative")
	}
	for i := range plan.Periods {
		p := &plan.Periods[i]
		p.Label = strings.TrimSpace(p.Label)
		if p.Label == "" {
			return 0, errors.New("storage: period label is required")
		}
		if p.DayMask <= 0 || p.DayMask > 127 {
			p.DayMask = 127
		}
		if p.StartMinute < 0 || p.StartMinute >= 1440 || p.EndMinute <= 0 || p.EndMinute > 1440 || p.StartMinute == p.EndMinute {
			return 0, fmt.Errorf("storage: invalid period window %d..%d", p.StartMinute, p.EndMinute)
		}
		if p.PricePerKWh < 0 {
			return 0, errors.New("storage: price_per_kwh must be non-negative")
		}
	}
	for i := range plan.AnnualTiers {
		tr := &plan.AnnualTiers[i]
		if tr.TierIndex <= 0 {
			tr.TierIndex = i + 1
		}
		tr.Label = strings.TrimSpace(tr.Label)
		if tr.Label == "" {
			return 0, errors.New("storage: annual tier label is required")
		}
		if tr.MinKWh < 0 || (tr.MaxKWh != nil && *tr.MaxKWh <= tr.MinKWh) {
			return 0, errors.New("storage: invalid annual tier kWh range")
		}
		tr.PriceMode = strings.ToLower(strings.TrimSpace(tr.PriceMode))
		if tr.PriceMode != "surcharge" && tr.PriceMode != "override" {
			return 0, errors.New("storage: price_mode must be surcharge or override")
		}
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	planID := plan.ID
	if planID <= 0 {
		if err := tx.QueryRow(ctx, `
			INSERT INTO core.tariff_plans (name, currency, description, annual_tier_base_kwh, updated_at)
			VALUES ($1, $2, $3, $4, now())
			RETURNING id`,
			name, currency, strings.TrimSpace(plan.Description), plan.AnnualTierBaseKWh).Scan(&planID); err != nil {
			return 0, err
		}
	} else {
		tag, err := tx.Exec(ctx, `
			UPDATE core.tariff_plans
			SET name = $2, currency = $3, description = $4, annual_tier_base_kwh = $5, updated_at = now()
			WHERE id = $1`,
			planID, name, currency, strings.TrimSpace(plan.Description), plan.AnnualTierBaseKWh)
		if err != nil {
			return 0, err
		}
		if tag.RowsAffected() == 0 {
			return 0, errors.New("storage: tariff plan not found")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM core.tariff_periods WHERE plan_id = $1`, planID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM core.tariff_annual_tiers WHERE plan_id = $1`, planID); err != nil {
			return 0, err
		}
	}

	for _, p := range plan.Periods {
		if _, err := tx.Exec(ctx, `
			INSERT INTO core.tariff_periods (plan_id, label, day_mask, start_minute, end_minute, price_per_kwh)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			planID, p.Label, p.DayMask, p.StartMinute, p.EndMinute, p.PricePerKWh); err != nil {
			return 0, err
		}
	}
	for _, tr := range plan.AnnualTiers {
		if _, err := tx.Exec(ctx, `
			INSERT INTO core.tariff_annual_tiers (plan_id, tier_index, label, min_kwh, max_kwh, price_mode, price_delta_or_rate)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			planID, tr.TierIndex, tr.Label, tr.MinKWh, tr.MaxKWh, tr.PriceMode, tr.Rate); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return planID, nil
}

// DeleteTariffPlan removes a tariff plan and cascades its periods and annual tiers.
func (r *PGRepo) DeleteTariffPlan(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("storage: invalid tariff plan id")
	}
	_, err := r.pool.Exec(ctx, `DELETE FROM core.tariff_plans WHERE id = $1`, id)
	return err
}

// UpdateTariffAnnualBase sets the annual cumulative kWh starting offset for a tariff plan.
func (r *PGRepo) UpdateTariffAnnualBase(ctx context.Context, planID int64, baseKWh float64) error {
	if planID <= 0 || baseKWh < 0 {
		return errors.New("storage: invalid plan id or base kWh")
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE core.tariff_plans
		SET annual_tier_base_kwh = $2, updated_at = now()
		WHERE id = $1`, planID, baseKWh)
	return err
}

// AddTariffAnnualTier adds or replaces an annual cumulative kWh tier bracket for a tariff plan.
func (r *PGRepo) AddTariffAnnualTier(ctx context.Context, planID int64, tierIndex int, label string, minKWh float64, maxKWh *float64, priceMode string, rate float64) (int64, error) {
	label = strings.TrimSpace(label)
	priceMode = strings.ToLower(strings.TrimSpace(priceMode))
	if planID <= 0 || tierIndex <= 0 || label == "" {
		return 0, errors.New("storage: plan id, tier index, and label are required")
	}
	if minKWh < 0 || (maxKWh != nil && *maxKWh <= minKWh) {
		return 0, errors.New("storage: invalid annual tier kWh range")
	}
	if priceMode != "surcharge" && priceMode != "override" {
		return 0, errors.New("storage: price_mode must be surcharge or override")
	}
	var id int64
	err := r.pool.QueryRow(ctx, `
		INSERT INTO core.tariff_annual_tiers (plan_id, tier_index, label, min_kwh, max_kwh, price_mode, price_delta_or_rate)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (plan_id, tier_index) DO UPDATE SET
			label = EXCLUDED.label,
			min_kwh = EXCLUDED.min_kwh,
			max_kwh = EXCLUDED.max_kwh,
			price_mode = EXCLUDED.price_mode,
			price_delta_or_rate = EXCLUDED.price_delta_or_rate
		RETURNING id`,
		planID, tierIndex, label, minKWh, maxKWh, priceMode, rate).Scan(&id)
	return id, err
}

// DeleteTariffAnnualTier removes a single annual tier rule.
func (r *PGRepo) DeleteTariffAnnualTier(ctx context.Context, tierID int64) error {
	if tierID <= 0 {
		return errors.New("storage: invalid tier id")
	}
	_, err := r.pool.Exec(ctx, `DELETE FROM core.tariff_annual_tiers WHERE id = $1`, tierID)
	return err
}

// ListHomeChargersAdmin returns bound wallbox chargers with their assigned tariff plan.
func (r *PGRepo) ListHomeChargersAdmin(ctx context.Context) ([]HomeChargerAdminRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT h.id, h.name, h.model, h.month_kwh, h.year_kwh, h.tariff_plan_id, COALESCE(t.name, '')
		FROM core.home_chargers h
		LEFT JOIN core.tariff_plans t ON t.id = h.tariff_plan_id
		ORDER BY h.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HomeChargerAdminRecord
	for rows.Next() {
		var h HomeChargerAdminRecord
		if err := rows.Scan(&h.ID, &h.Name, &h.Model, &h.MonthKWh, &h.YearKWh, &h.TariffPlanID, &h.TariffName); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// BindHomeChargerTariff assigns or clears the direct tariff plan for a home wallbox charger.
func (r *PGRepo) BindHomeChargerTariff(ctx context.Context, chargerID int64, tariffPlanID *int64) error {
	if chargerID <= 0 {
		return errors.New("storage: invalid charger id")
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE core.home_chargers
		SET tariff_plan_id = $2, updated_at = now()
		WHERE id = $1`, chargerID, tariffPlanID)
	return err
}

// UpdateChargeManualCost records a user-supplied out-of-pocket charging fee (highest priority).
func (r *PGRepo) UpdateChargeManualCost(ctx context.Context, chargeID int64, manualCost float64, pointsUsed bool) error {
	if chargeID <= 0 || manualCost < 0 {
		return errors.New("storage: invalid charge id or cost")
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE core.charging_sessions
		SET manual_cost = $2,
		    points_used = $3,
		    quality = 'reconciled',
		    reconciled_at = now()
		WHERE id = $1`,
		chargeID, manualCost, pointsUsed)
	return err
}

// ListAccountsSummary returns non-secret operational health rows for all accounts.
func (r *PGRepo) ListAccountsSummary(ctx context.Context) ([]AccountHealthRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, label, login_mode, status, COALESCE(last_error_code, ''), last_renewed_at, updated_at
		FROM vault.accounts
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccountHealthRecord
	for rows.Next() {
		var a AccountHealthRecord
		if err := rows.Scan(&a.ID, &a.Label, &a.LoginMode, &a.Status, &a.LastErrorCode, &a.LastRenewedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DeleteAccount deletes an account and cascades its encrypted credentials while
// preserving all historical vehicle, trip, charging, and wallbox records (FK SET NULL).
func (r *PGRepo) DeleteAccount(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("storage: invalid account id")
	}
	_, err := r.pool.Exec(ctx, `DELETE FROM vault.accounts WHERE id = $1`, id)
	return err
}

// UpdateVehicleSettings updates display name, optional nominal battery capacity (kWh),
// and polling enablement flag for a vehicle.
func (r *PGRepo) UpdateVehicleSettings(ctx context.Context, vehicleID int64, displayName string, batteryCapacityKWh *float64, enabled bool) error {
	if vehicleID <= 0 {
		return errors.New("storage: invalid vehicle id")
	}
	if batteryCapacityKWh != nil && *batteryCapacityKWh <= 0 {
		return errors.New("storage: battery_capacity_kwh must be positive")
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE core.vehicles
		SET display_name = CASE WHEN NULLIF($2, '') IS NOT NULL THEN $2 ELSE display_name END,
		    battery_capacity_kwh = $3,
		    enabled = $4,
		    updated_at = now()
		WHERE id = $1`,
		vehicleID, strings.TrimSpace(displayName), batteryCapacityKWh, enabled)
	return err
}
