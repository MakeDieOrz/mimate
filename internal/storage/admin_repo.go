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

// TariffPlanRecord groups time-of-use pricing periods under a named tariff plan.
type TariffPlanRecord struct {
	ID          int64
	Name        string
	Currency    string
	Description string
	Periods     []TariffPeriodRecord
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

// DeleteGeofence deletes a geofence by ID.
func (r *PGRepo) DeleteGeofence(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("storage: invalid geofence id")
	}
	_, err := r.pool.Exec(ctx, `DELETE FROM core.geofences WHERE id = $1`, id)
	return err
}

// ListTariffPlans returns all tariff plans with their ordered pricing periods.
func (r *PGRepo) ListTariffPlans(ctx context.Context) ([]TariffPlanRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, name, currency, description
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
		if err := rows.Scan(&p.ID, &p.Name, &p.Currency, &p.Description); err != nil {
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
	return plans, prows.Err()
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

// DeleteTariffPlan removes a tariff plan and cascades its periods.
func (r *PGRepo) DeleteTariffPlan(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("storage: invalid tariff plan id")
	}
	_, err := r.pool.Exec(ctx, `DELETE FROM core.tariff_plans WHERE id = $1`, id)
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
