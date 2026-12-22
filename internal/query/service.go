package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("query: record not found")

// VehicleSummary is a credential-free vehicle view from analytics.v_vehicles.
type VehicleSummary struct {
	ID                 int64     `json:"id"`
	DisplayName        string    `json:"display_name"`
	Model              string    `json:"model"`
	Plate              string    `json:"plate"`
	BatteryCapacityKWh *float64  `json:"battery_capacity_kwh,omitempty"`
	RangeMode          string    `json:"range_mode"`
	OwnershipSource    string    `json:"ownership_source"`
	CollectorState     string    `json:"collector_state"`
	VehicleActivity    string    `json:"vehicle_activity"`
	Enabled            bool      `json:"enabled"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// VehicleStatus is the latest cached vehicle state from analytics.v_latest_states.
// Querying it NEVER wakes or contacts the upstream vehicle.
type VehicleStatus struct {
	VehicleID       int64     `json:"vehicle_id"`
	DisplayName     string    `json:"display_name"`
	Model           string    `json:"model"`
	Plate           string    `json:"plate"`
	CollectorState  string    `json:"collector_state"`
	VehicleActivity string    `json:"vehicle_activity"`
	ObservedAt      time.Time `json:"observed_at"`
	ReceivedAt      time.Time `json:"received_at"`
	Source          string    `json:"source"`
	Quality         string    `json:"quality"`
	SOCPercent      *float64  `json:"soc_percent,omitempty"`
	RangeKM         *float64  `json:"range_km,omitempty"`
	OdometerKM      *float64  `json:"odometer_km,omitempty"`
	Gear            *string   `json:"gear,omitempty"`
	Locked          *bool     `json:"locked,omitempty"`
	ACOn            *bool     `json:"ac_on,omitempty"`
	InsideTempC     *float64  `json:"inside_temp_c,omitempty"`
	TargetTempC     *float64  `json:"target_temp_c,omitempty"`
	TireFLBar       *float64  `json:"tire_fl_bar,omitempty"`
	TireFRBar       *float64  `json:"tire_fr_bar,omitempty"`
	TireRLBar       *float64  `json:"tire_rl_bar,omitempty"`
	TireRRBar       *float64  `json:"tire_rr_bar,omitempty"`
	ParkingSpot     *string   `json:"parking_spot,omitempty"`
	WGS84Lat        *float64  `json:"wgs84_lat,omitempty"`
	WGS84Lon        *float64  `json:"wgs84_lon,omitempty"`
}

// TripFilter bounds trip queries.
type TripFilter struct {
	VehicleID int64
	From      *time.Time
	To        *time.Time
	Limit     int
}

// TripSummary describes a completed or reconciled drive from analytics.v_drives.
type TripSummary struct {
	ID                int64           `json:"id"`
	VehicleID         int64           `json:"vehicle_id"`
	DisplayName       string          `json:"display_name"`
	Source            string          `json:"source"`
	Quality           string          `json:"quality"`
	StartedAt         time.Time       `json:"started_at"`
	EndedAt           *time.Time      `json:"ended_at,omitempty"`
	DurationSec       *int            `json:"duration_sec,omitempty"`
	DistanceKM        *float64        `json:"distance_km,omitempty"`
	EnergyUsedKWh     *float64        `json:"energy_used_kwh,omitempty"`
	IdleEnergyKWh     *float64        `json:"idle_energy_kwh,omitempty"`
	AvgConsumption    *float64        `json:"avg_consumption_kwh_per_100km,omitempty"`
	AssistedDriveKM   *float64        `json:"assisted_drive_km,omitempty"`
	DrivingEnergyPct  *float64        `json:"driving_energy_pct,omitempty"`
	TempCtrlEnergyPct *float64        `json:"temp_ctrl_energy_pct,omitempty"`
	DeviceEnergyPct   *float64        `json:"device_energy_pct,omitempty"`
	OtherEnergyPct    *float64        `json:"other_energy_pct,omitempty"`
	DrivingScores     json.RawMessage `json:"driving_scores,omitempty"`
	StartGeofence     *string         `json:"start_geofence,omitempty"`
	EndGeofence       *string         `json:"end_geofence,omitempty"`
	StartCity         *string         `json:"start_city,omitempty"`
	EndCity           *string         `json:"end_city,omitempty"`
}

// ChargeFilter bounds charging session queries.
type ChargeFilter struct {
	VehicleID int64
	Geofence  string
	From      *time.Time
	To        *time.Time
	Limit     int
}

// ChargeSummary describes a charging session from analytics.v_charges.
type ChargeSummary struct {
	ID                   int64      `json:"id"`
	VehicleID            int64      `json:"vehicle_id"`
	DisplayName          string     `json:"display_name"`
	Source               string     `json:"source"`
	Quality              string     `json:"quality"`
	StartedAt            time.Time  `json:"started_at"`
	EndedAt              *time.Time `json:"ended_at,omitempty"`
	DurationSec          *int       `json:"duration_sec,omitempty"`
	StartSOC             *float64   `json:"start_soc,omitempty"`
	EndSOC               *float64   `json:"end_soc,omitempty"`
	EffectiveEnergyKWh   *float64   `json:"effective_energy_kwh,omitempty"`
	EnergySourcePriority string     `json:"energy_source_priority"`
	GeofenceName         *string    `json:"geofence_name,omitempty"`
	LocationName         *string    `json:"location_name,omitempty"`
	EffectiveCost        *float64   `json:"effective_cost,omitempty"`
	PointsUsed           bool       `json:"points_used"`
	CostCurrency         string     `json:"cost_currency"`
	WGS84Lat             *float64   `json:"wgs84_lat,omitempty"`
	WGS84Lon             *float64   `json:"wgs84_lon,omitempty"`
}

// EfficiencyStat aggregates monthly consumption from analytics.v_efficiency.
type EfficiencyStat struct {
	VehicleID          int64     `json:"vehicle_id"`
	DisplayName        string    `json:"display_name"`
	Month              time.Time `json:"month"`
	MonthLabel         string    `json:"month_label,omitempty"`
	TripCount          int       `json:"trip_count"`
	TotalDistanceKM    float64   `json:"total_distance_km"`
	TotalEnergyUsedKWh float64   `json:"total_energy_used_kwh"`
	TotalAssistedKM    float64   `json:"total_assisted_km"`
	AvgKWhPer100KM     *float64  `json:"avg_kwh_per_100km,omitempty"`
	DrivingEnergyPct   *float64  `json:"driving_energy_pct,omitempty"`
	TempCtrlEnergyPct  *float64  `json:"temp_ctrl_energy_pct,omitempty"`
	DeviceEnergyPct    *float64  `json:"device_energy_pct,omitempty"`
	OtherEnergyPct     *float64  `json:"other_energy_pct,omitempty"`
}

// DrainSummary reports parking drain from analytics.v_vampire_drain.
type DrainSummary struct {
	ID            int64      `json:"id"`
	VehicleID     int64      `json:"vehicle_id"`
	DisplayName   string     `json:"display_name"`
	StartedAt     time.Time  `json:"started_at"`
	EndedAt       *time.Time `json:"ended_at,omitempty"`
	DurationSec   *int       `json:"duration_sec,omitempty"`
	SOCLostPct    *float64   `json:"soc_lost_pct,omitempty"`
	RangeLostKM   *float64   `json:"range_lost_km,omitempty"`
	EnergyLostKWh *float64   `json:"energy_lost_kwh,omitempty"`
	SleepRatio    *float64   `json:"sleep_ratio,omitempty"`
	GeofenceName  *string    `json:"geofence_name,omitempty"`
}

// FootprintEntry aggregates city visits from analytics.v_footprint.
type FootprintEntry struct {
	VehicleID     int64     `json:"vehicle_id"`
	Province      *string   `json:"province,omitempty"`
	City          string    `json:"city"`
	Adcode        *string   `json:"adcode,omitempty"`
	VisitCount    int       `json:"visit_count"`
	FirstVisited  time.Time `json:"first_visited_at"`
	LastVisitedAt time.Time `json:"last_visited_at"`
}

// SystemHealth summarizes recent collector/sync health from analytics.v_system_health.
type SystemHealth struct {
	TotalRunsLast24h int        `json:"total_runs_24h"`
	ErrorRunsLast24h int        `json:"error_runs_24h"`
	RateLimited24h   int        `json:"rate_limited_24h"`
	AuthExpired24h   int        `json:"auth_expired_24h"`
	AvgLatencyMS     float64    `json:"avg_latency_ms"`
	LastSyncAt       *time.Time `json:"last_sync_at,omitempty"`
	LastErrorMessage *string    `json:"last_error_message,omitempty"`
}

// MaintenanceSummary describes a vehicle consumable status from analytics.v_maintenance.
type MaintenanceSummary struct {
	VehicleID       int64     `json:"vehicle_id"`
	DisplayName     string    `json:"display_name"`
	Code            string    `json:"code"`
	Name            string    `json:"name"`
	RemainingPct    float64   `json:"remaining_pct"`
	NeedMaintenance bool      `json:"need_maintenance"`
	WarningTip      string    `json:"warning_tip,omitempty"`
	ResetMode       string    `json:"reset_mode,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// HomeChargerSummary describes a bound residential wallbox from analytics.v_home_chargers.
type HomeChargerSummary struct {
	ID                int64     `json:"id"`
	Name              string    `json:"name"`
	Model             string    `json:"model,omitempty"`
	FirmwareVersion   string    `json:"firmware_version,omitempty"`
	OnlineStatus      int       `json:"online_status"`
	SignalLevel       int       `json:"signal_level"`
	ClockChargeStatus *int      `json:"clock_charge_status,omitempty"`
	MonthKWh          *float64  `json:"month_kwh,omitempty"`
	YearKWh           *float64  `json:"year_kwh,omitempty"`
	BoundVID          string    `json:"bound_vid,omitempty"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// ADProgressEntry describes a daily assisted-driving snapshot from analytics.v_ad_progress.
type ADProgressEntry struct {
	VehicleID      int64     `json:"vehicle_id"`
	DisplayName    string    `json:"display_name"`
	SnapshotDate   time.Time `json:"snapshot_date"`
	ActiveDays     int       `json:"active_days"`
	TotalMileageKM float64   `json:"total_mileage_km"`
	HNOAMileageKM  float64   `json:"hnoa_mileage_km"`
	CNOAMileageKM  float64   `json:"cnoa_mileage_km"`
	NOAMileageKM   float64   `json:"noa_mileage_km"`
	LCCMileageKM   float64   `json:"lcc_mileage_km"`
	ACCMileageKM   float64   `json:"acc_mileage_km"`
	ParkingCount   int       `json:"parking_count"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// VehicleEventSummary describes a deduplicated notification or OTA event from analytics.v_vehicle_events.
type VehicleEventSummary struct {
	ID         int64     `json:"id"`
	VehicleID  *int64    `json:"vehicle_id,omitempty"`
	Source     string    `json:"source"`
	Category   string    `json:"category,omitempty"`
	Title      string    `json:"title,omitempty"`
	Content    string    `json:"content,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
}

// DailyADStat describes one calendar day's assisted-driving vs manual driving distance.
type DailyADStat struct {
	VehicleID      int64     `json:"vehicle_id"`
	DisplayName    string    `json:"display_name"`
	StatDate       time.Time `json:"stat_date"`
	HumanMileageKM float64   `json:"human_mileage_km"`
	ADMileageKM    float64   `json:"ad_mileage_km"`
	TotalMileageKM float64   `json:"total_mileage_km"`
	ADMileagePct   float64   `json:"ad_mileage_pct"`
}

// ServiceReminderSummary represents an upcoming service/insurance reminder card.
type ServiceReminderSummary struct {
	VehicleID     int64      `json:"vehicle_id"`
	DisplayName   string     `json:"display_name"`
	ReminderID    string     `json:"reminder_id"`
	DueAt         *time.Time `json:"due_at,omitempty"`
	DaysRemaining *int       `json:"days_remaining,omitempty"`
	HasUnread     bool       `json:"has_unread"`
	Title         string     `json:"title"`
	Description   string     `json:"description,omitempty"`
	ActionLabel   string     `json:"action_label,omitempty"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// EquityPackageSummary represents a vehicle warranty, insurance, or service benefit group.
type EquityPackageSummary struct {
	VehicleID      int64      `json:"vehicle_id"`
	DisplayName    string     `json:"display_name"`
	BenefitGroupID string     `json:"benefit_group_id"`
	BenefitType    string     `json:"benefit_type,omitempty"`
	Title          string     `json:"title"`
	SubTitle       string     `json:"sub_title,omitempty"`
	StatusText     string     `json:"status_text,omitempty"`
	Status         int        `json:"status"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
	DaysRemaining  *int       `json:"days_remaining,omitempty"`
	ItemCount      int        `json:"item_count"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// VehicleDailyMetric holds daily vehicle cellular traffic quota and sentry counters.
type VehicleDailyMetric struct {
	VehicleID        int64     `json:"vehicle_id"`
	DisplayName      string    `json:"display_name"`
	StatDate         time.Time `json:"stat_date"`
	TrafficPackage   string    `json:"traffic_package,omitempty"`
	TrafficSurplus   *float64  `json:"traffic_surplus,omitempty"`
	TrafficTotal     *float64  `json:"traffic_total,omitempty"`
	TrafficUnit      string    `json:"traffic_unit,omitempty"`
	SentryDayCount   *int      `json:"sentry_day_count,omitempty"`
	SentryTotalCount *int      `json:"sentry_total_count,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// VehicleCareSummary bundles reminders, equities, and latest daily network/sentry metric.
type VehicleCareSummary struct {
	Reminders    []ServiceReminderSummary `json:"reminders"`
	Equities     []EquityPackageSummary   `json:"equities"`
	LatestMetric *VehicleDailyMetric      `json:"latest_metric,omitempty"`
}

// VehicleConfigSummary describes one vehicle hardware/option configuration item.
type VehicleConfigSummary struct {
	VehicleID   int64     `json:"vehicle_id"`
	DisplayName string    `json:"display_name"`
	Capability  string    `json:"capability"`
	Value       string    `json:"value"`
	ChineseDesc string    `json:"chinese_desc,omitempty"`
	EnglishDesc string    `json:"english_desc,omitempty"`
	VerifiedAt  time.Time `json:"verified_at"`
}

// MonthlyReportEntry combines driving, assisted-driving, energy breakdown, charging cost,
// top destination, and EV-vs-ICE fuel savings estimate for a single month.
type MonthlyReportEntry struct {
	VehicleID            int64    `json:"vehicle_id"`
	DisplayName          string   `json:"display_name"`
	MonthLabel           string   `json:"month_label"`
	TripCount            int      `json:"trip_count"`
	TotalDistanceKM      float64  `json:"total_distance_km"`
	TotalAssistedKM      float64  `json:"total_assisted_km"`
	ADRatioPct           float64  `json:"ad_ratio_pct"`
	TotalEnergyUsedKWh   float64  `json:"total_energy_used_kwh"`
	AvgKWhPer100KM       *float64 `json:"avg_kwh_per_100km,omitempty"`
	DrivingEnergyPct     *float64 `json:"driving_energy_pct,omitempty"`
	TempCtrlEnergyPct    *float64 `json:"temp_ctrl_energy_pct,omitempty"`
	DeviceEnergyPct      *float64 `json:"device_energy_pct,omitempty"`
	OtherEnergyPct       *float64 `json:"other_energy_pct,omitempty"`
	ChargeCount          int      `json:"charge_count"`
	TotalChargeKWh       float64  `json:"total_charge_kwh"`
	TotalChargeCost      float64  `json:"total_charge_cost"`
	MaxTripKM            float64  `json:"max_trip_km"`
	TopDestination       string   `json:"top_destination,omitempty"`
	ICEComparableCostRMB float64  `json:"ice_comparable_cost_rmb"`
	EstimatedSavingsRMB  float64  `json:"estimated_savings_rmb"`
}

// EstimateICESavings compares EV charging cost against a reference 8.5L/100km petrol car @ ¥7.8/L.
func EstimateICESavings(distanceKM, chargeCostRMB float64) (iceCost, savings float64) {
	if distanceKM <= 0 {
		return 0, 0
	}
	iceCost = distanceKM * 0.085 * 7.8
	savings = iceCost - chargeCostRMB
	return iceCost, savings
}

// Querier is the unified read-only query layer shared by Web API, CLI, and MCP.
type Querier interface {
	ListVehicles(ctx context.Context) ([]VehicleSummary, error)
	GetLatestStatus(ctx context.Context, vehicleID int64) (VehicleStatus, error)
	QueryTrips(ctx context.Context, filter TripFilter) ([]TripSummary, error)
	QueryCharges(ctx context.Context, filter ChargeFilter) ([]ChargeSummary, error)
	GetEfficiencyStats(ctx context.Context, vehicleID int64, limit int) ([]EfficiencyStat, error)
	GetParkingDrain(ctx context.Context, vehicleID int64, days int) ([]DrainSummary, error)
	GetFootprintSummary(ctx context.Context, vehicleID int64) ([]FootprintEntry, error)
	GetMaintenance(ctx context.Context, vehicleID int64) ([]MaintenanceSummary, error)
	ListHomeChargers(ctx context.Context) ([]HomeChargerSummary, error)
	GetADProgress(ctx context.Context, vehicleID int64, limit int) ([]ADProgressEntry, error)
	GetDailyADStats(ctx context.Context, vehicleID int64, limit int) ([]DailyADStat, error)
	GetVehicleCare(ctx context.Context, vehicleID int64) (VehicleCareSummary, error)
	GetVehicleConfigs(ctx context.Context, vehicleID int64) ([]VehicleConfigSummary, error)
	GetMonthlyReports(ctx context.Context, vehicleID int64, limit int) ([]MonthlyReportEntry, error)
	QueryVehicleEvents(ctx context.Context, vehicleID int64, limit int) ([]VehicleEventSummary, error)
	GetSystemHealth(ctx context.Context) (SystemHealth, error)
}

// PGQuerier executes strictly read-only SELECT queries against analytics.v_* views.
type PGQuerier struct {
	pool *pgxpool.Pool
}

// NewPGQuerier wraps a pgxpool (should connect as mimate_grafana_ro).
func NewPGQuerier(pool *pgxpool.Pool) *PGQuerier {
	return &PGQuerier{pool: pool}
}

func (q *PGQuerier) ListVehicles(ctx context.Context) ([]VehicleSummary, error) {
	rows, err := q.pool.Query(ctx, `
		SELECT id, display_name, model, plate, battery_capacity_kwh, range_mode,
		       ownership_source, collector_state, vehicle_activity, enabled, updated_at
		FROM analytics.v_vehicles
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []VehicleSummary
	for rows.Next() {
		var v VehicleSummary
		if err := rows.Scan(&v.ID, &v.DisplayName, &v.Model, &v.Plate, &v.BatteryCapacityKWh,
			&v.RangeMode, &v.OwnershipSource, &v.CollectorState, &v.VehicleActivity, &v.Enabled, &v.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetLatestStatus(ctx context.Context, vehicleID int64) (VehicleStatus, error) {
	var s VehicleStatus
	var err error
	if vehicleID > 0 {
		err = q.pool.QueryRow(ctx, `
			SELECT vehicle_id, display_name, model, plate, collector_state, vehicle_activity,
			       observed_at, received_at, source, quality, soc_percent, range_km, odometer_km,
			       gear, locked, ac_on, inside_temp_c, target_temp_c,
			       tire_fl_bar, tire_fr_bar, tire_rl_bar, tire_rr_bar,
			       parking_spot, wgs84_lat, wgs84_lon
			FROM analytics.v_latest_states
			WHERE vehicle_id = $1`, vehicleID).Scan(
			&s.VehicleID, &s.DisplayName, &s.Model, &s.Plate, &s.CollectorState, &s.VehicleActivity,
			&s.ObservedAt, &s.ReceivedAt, &s.Source, &s.Quality, &s.SOCPercent, &s.RangeKM, &s.OdometerKM,
			&s.Gear, &s.Locked, &s.ACOn, &s.InsideTempC, &s.TargetTempC,
			&s.TireFLBar, &s.TireFRBar, &s.TireRLBar, &s.TireRRBar,
			&s.ParkingSpot, &s.WGS84Lat, &s.WGS84Lon)
	} else {
		err = q.pool.QueryRow(ctx, `
			SELECT vehicle_id, display_name, model, plate, collector_state, vehicle_activity,
			       observed_at, received_at, source, quality, soc_percent, range_km, odometer_km,
			       gear, locked, ac_on, inside_temp_c, target_temp_c,
			       tire_fl_bar, tire_fr_bar, tire_rl_bar, tire_rr_bar,
			       parking_spot, wgs84_lat, wgs84_lon
			FROM analytics.v_latest_states
			ORDER BY vehicle_id LIMIT 1`).Scan(
			&s.VehicleID, &s.DisplayName, &s.Model, &s.Plate, &s.CollectorState, &s.VehicleActivity,
			&s.ObservedAt, &s.ReceivedAt, &s.Source, &s.Quality, &s.SOCPercent, &s.RangeKM, &s.OdometerKM,
			&s.Gear, &s.Locked, &s.ACOn, &s.InsideTempC, &s.TargetTempC,
			&s.TireFLBar, &s.TireFRBar, &s.TireRLBar, &s.TireRRBar,
			&s.ParkingSpot, &s.WGS84Lat, &s.WGS84Lon)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return VehicleStatus{}, ErrNotFound
	}
	return s, err
}

func (q *PGQuerier) QueryTrips(ctx context.Context, filter TripFilter) ([]TripSummary, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := q.pool.Query(ctx, `
		SELECT id, vehicle_id, display_name, source, quality, started_at, ended_at,
		       duration_sec, distance_km, energy_used_kwh, idle_energy_kwh, avg_consumption, assisted_drive_km,
		       driving_energy_pct, temp_ctrl_energy_pct, device_energy_pct, other_energy_pct, driving_scores,
		       start_geofence, end_geofence, start_city, end_city
		FROM analytics.v_drives
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		  AND ($2::timestamptz IS NULL OR started_at >= $2)
		  AND ($3::timestamptz IS NULL OR started_at <= $3)
		ORDER BY started_at DESC
		LIMIT $4`, filter.VehicleID, filter.From, filter.To, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TripSummary
	for rows.Next() {
		var t TripSummary
		var scores []byte
		if err := rows.Scan(&t.ID, &t.VehicleID, &t.DisplayName, &t.Source, &t.Quality,
			&t.StartedAt, &t.EndedAt, &t.DurationSec, &t.DistanceKM, &t.EnergyUsedKWh, &t.IdleEnergyKWh,
			&t.AvgConsumption, &t.AssistedDriveKM,
			&t.DrivingEnergyPct, &t.TempCtrlEnergyPct, &t.DeviceEnergyPct, &t.OtherEnergyPct, &scores,
			&t.StartGeofence, &t.EndGeofence,
			&t.StartCity, &t.EndCity); err != nil {
			return nil, err
		}
		if len(scores) > 0 && string(scores) != "null" {
			t.DrivingScores = append(json.RawMessage(nil), scores...)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (q *PGQuerier) QueryCharges(ctx context.Context, filter ChargeFilter) ([]ChargeSummary, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := q.pool.Query(ctx, `
		SELECT id, vehicle_id, display_name, source, quality, started_at, ended_at,
		       duration_sec, start_soc, end_soc, effective_energy_kwh, energy_source_priority,
		       geofence_name, location_name, effective_cost, points_used, cost_currency,
		       wgs84_lat, wgs84_lon
		FROM analytics.v_charges
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		  AND ($2::text = '' OR geofence_name = $2)
		  AND ($3::timestamptz IS NULL OR started_at >= $3)
		  AND ($4::timestamptz IS NULL OR started_at <= $4)
		ORDER BY started_at DESC
		LIMIT $5`, filter.VehicleID, filter.Geofence, filter.From, filter.To, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ChargeSummary
	for rows.Next() {
		var c ChargeSummary
		if err := rows.Scan(&c.ID, &c.VehicleID, &c.DisplayName, &c.Source, &c.Quality,
			&c.StartedAt, &c.EndedAt, &c.DurationSec, &c.StartSOC, &c.EndSOC,
			&c.EffectiveEnergyKWh, &c.EnergySourcePriority, &c.GeofenceName,
			&c.LocationName, &c.EffectiveCost, &c.PointsUsed, &c.CostCurrency,
			&c.WGS84Lat, &c.WGS84Lon); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetEfficiencyStats(ctx context.Context, vehicleID int64, limit int) ([]EfficiencyStat, error) {
	if limit <= 0 || limit > 36 {
		limit = 12
	}
	rows, err := q.pool.Query(ctx, `
		SELECT vehicle_id, display_name, month, month_label, trip_count, total_distance_km,
		       total_energy_used_kwh, total_assisted_km, avg_kwh_per_100km,
		       driving_energy_pct, temp_ctrl_energy_pct, device_energy_pct, other_energy_pct
		FROM analytics.v_efficiency
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY month DESC
		LIMIT $2`, vehicleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []EfficiencyStat
	for rows.Next() {
		var e EfficiencyStat
		if err := rows.Scan(&e.VehicleID, &e.DisplayName, &e.Month, &e.MonthLabel, &e.TripCount,
			&e.TotalDistanceKM, &e.TotalEnergyUsedKWh, &e.TotalAssistedKM, &e.AvgKWhPer100KM,
			&e.DrivingEnergyPct, &e.TempCtrlEnergyPct, &e.DeviceEnergyPct, &e.OtherEnergyPct); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetParkingDrain(ctx context.Context, vehicleID int64, days int) ([]DrainSummary, error) {
	if days <= 0 || days > 365 {
		days = 30
	}
	since := time.Now().UTC().AddDate(0, 0, -days)
	rows, err := q.pool.Query(ctx, `
		SELECT id, vehicle_id, display_name, started_at, ended_at, duration_sec,
		       soc_lost_pct, range_lost_km, energy_lost_kwh, sleep_ratio, geofence_name
		FROM analytics.v_vampire_drain
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		  AND started_at >= $2
		ORDER BY started_at DESC
		LIMIT 100`, vehicleID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DrainSummary
	for rows.Next() {
		var d DrainSummary
		if err := rows.Scan(&d.ID, &d.VehicleID, &d.DisplayName, &d.StartedAt, &d.EndedAt,
			&d.DurationSec, &d.SOCLostPct, &d.RangeLostKM, &d.EnergyLostKWh,
			&d.SleepRatio, &d.GeofenceName); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetFootprintSummary(ctx context.Context, vehicleID int64) ([]FootprintEntry, error) {
	rows, err := q.pool.Query(ctx, `
		SELECT vehicle_id, province, city, adcode, visit_count, first_visited_at, last_visited_at
		FROM analytics.v_footprint
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY visit_count DESC, last_visited_at DESC
		LIMIT 200`, vehicleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []FootprintEntry
	for rows.Next() {
		var f FootprintEntry
		if err := rows.Scan(&f.VehicleID, &f.Province, &f.City, &f.Adcode,
			&f.VisitCount, &f.FirstVisited, &f.LastVisitedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetMaintenance(ctx context.Context, vehicleID int64) ([]MaintenanceSummary, error) {
	rows, err := q.pool.Query(ctx, `
		SELECT vehicle_id, display_name, code, name, remaining_pct, need_maintenance, warning_tip, reset_mode, updated_at
		FROM analytics.v_maintenance
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY vehicle_id, remaining_pct ASC`, vehicleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MaintenanceSummary
	for rows.Next() {
		var m MaintenanceSummary
		if err := rows.Scan(&m.VehicleID, &m.DisplayName, &m.Code, &m.Name, &m.RemainingPct, &m.NeedMaintenance, &m.WarningTip, &m.ResetMode, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (q *PGQuerier) ListHomeChargers(ctx context.Context) ([]HomeChargerSummary, error) {
	rows, err := q.pool.Query(ctx, `
		SELECT id, name, model, firmware_version, online_status, signal_level, clock_charge_status, month_kwh, year_kwh, bound_vid, updated_at
		FROM analytics.v_home_chargers
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HomeChargerSummary
	for rows.Next() {
		var h HomeChargerSummary
		if err := rows.Scan(&h.ID, &h.Name, &h.Model, &h.FirmwareVersion, &h.OnlineStatus, &h.SignalLevel, &h.ClockChargeStatus, &h.MonthKWh, &h.YearKWh, &h.BoundVID, &h.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetADProgress(ctx context.Context, vehicleID int64, limit int) ([]ADProgressEntry, error) {
	if limit <= 0 || limit > 365 {
		limit = 30
	}
	rows, err := q.pool.Query(ctx, `
		SELECT vehicle_id, display_name, snapshot_date, active_days, total_mileage_km,
		       hnoa_mileage_km, cnoa_mileage_km, noa_mileage_km, lcc_mileage_km, acc_mileage_km,
		       parking_count, updated_at
		FROM analytics.v_ad_progress
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY snapshot_date DESC
		LIMIT $2`, vehicleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ADProgressEntry
	for rows.Next() {
		var a ADProgressEntry
		if err := rows.Scan(&a.VehicleID, &a.DisplayName, &a.SnapshotDate, &a.ActiveDays, &a.TotalMileageKM,
			&a.HNOAMileageKM, &a.CNOAMileageKM, &a.NOAMileageKM, &a.LCCMileageKM, &a.ACCMileageKM,
			&a.ParkingCount, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetDailyADStats(ctx context.Context, vehicleID int64, limit int) ([]DailyADStat, error) {
	if limit <= 0 || limit > 365 {
		limit = 30
	}
	rows, err := q.pool.Query(ctx, `
		SELECT vehicle_id, display_name, stat_date, human_mileage_km, ad_mileage_km, total_mileage_km, ad_mileage_pct
		FROM analytics.v_daily_ad
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY stat_date DESC
		LIMIT $2`, vehicleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DailyADStat
	for rows.Next() {
		var d DailyADStat
		if err := rows.Scan(&d.VehicleID, &d.DisplayName, &d.StatDate, &d.HumanMileageKM, &d.ADMileageKM, &d.TotalMileageKM, &d.ADMileagePct); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetVehicleCare(ctx context.Context, vehicleID int64) (VehicleCareSummary, error) {
	var out VehicleCareSummary
	rRows, err := q.pool.Query(ctx, `
		SELECT vehicle_id, display_name, reminder_id, due_at, days_remaining, has_unread, title, description, action_label, updated_at
		FROM analytics.v_service_reminders
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY days_remaining ASC NULLS LAST, due_at ASC NULLS LAST
		LIMIT 50`, vehicleID)
	if err != nil {
		return out, err
	}
	defer rRows.Close()
	for rRows.Next() {
		var r ServiceReminderSummary
		if err := rRows.Scan(&r.VehicleID, &r.DisplayName, &r.ReminderID, &r.DueAt, &r.DaysRemaining, &r.HasUnread, &r.Title, &r.Description, &r.ActionLabel, &r.UpdatedAt); err != nil {
			return out, err
		}
		out.Reminders = append(out.Reminders, r)
	}
	if err := rRows.Err(); err != nil {
		return out, err
	}

	eRows, err := q.pool.Query(ctx, `
		SELECT vehicle_id, display_name, benefit_group_id, benefit_type, title, sub_title, status_text, status, started_at, ended_at, days_remaining, item_count, updated_at
		FROM analytics.v_equity_packages
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY days_remaining ASC NULLS LAST, ended_at ASC NULLS LAST
		LIMIT 50`, vehicleID)
	if err != nil {
		return out, err
	}
	defer eRows.Close()
	for eRows.Next() {
		var e EquityPackageSummary
		if err := eRows.Scan(&e.VehicleID, &e.DisplayName, &e.BenefitGroupID, &e.BenefitType, &e.Title, &e.SubTitle, &e.StatusText, &e.Status, &e.StartedAt, &e.EndedAt, &e.DaysRemaining, &e.ItemCount, &e.UpdatedAt); err != nil {
			return out, err
		}
		out.Equities = append(out.Equities, e)
	}
	if err := eRows.Err(); err != nil {
		return out, err
	}

	var m VehicleDailyMetric
	merr := q.pool.QueryRow(ctx, `
		SELECT vehicle_id, display_name, stat_date, traffic_package, traffic_surplus, traffic_total, traffic_unit, sentry_day_count, sentry_total_count, updated_at
		FROM analytics.v_vehicle_daily_metrics
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY stat_date DESC
		LIMIT 1`, vehicleID).Scan(
		&m.VehicleID, &m.DisplayName, &m.StatDate, &m.TrafficPackage, &m.TrafficSurplus, &m.TrafficTotal, &m.TrafficUnit, &m.SentryDayCount, &m.SentryTotalCount, &m.UpdatedAt,
	)
	if merr == nil {
		out.LatestMetric = &m
	} else if !errors.Is(merr, pgx.ErrNoRows) {
		return out, merr
	}
	return out, nil
}

func (q *PGQuerier) GetVehicleConfigs(ctx context.Context, vehicleID int64) ([]VehicleConfigSummary, error) {
	rows, err := q.pool.Query(ctx, `
		SELECT vehicle_id, display_name, capability, config_value, chinese_desc, english_desc, verified_at
		FROM analytics.v_vehicle_configs
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY vehicle_id, capability`, vehicleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VehicleConfigSummary
	for rows.Next() {
		var c VehicleConfigSummary
		if err := rows.Scan(&c.VehicleID, &c.DisplayName, &c.Capability, &c.Value, &c.ChineseDesc, &c.EnglishDesc, &c.VerifiedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetMonthlyReports(ctx context.Context, vehicleID int64, limit int) ([]MonthlyReportEntry, error) {
	if limit <= 0 || limit > 36 {
		limit = 12
	}
	rows, err := q.pool.Query(ctx, `
		SELECT vehicle_id, display_name, month_label, trip_count, total_distance_km, total_assisted_km, ad_ratio_pct,
		       total_energy_used_kwh, avg_kwh_per_100km, driving_energy_pct, temp_ctrl_energy_pct, device_energy_pct, other_energy_pct,
		       charge_count, total_charge_kwh, total_charge_cost, max_trip_km, top_destination
		FROM analytics.v_monthly_report
		WHERE ($1::bigint = 0 OR vehicle_id = $1)
		ORDER BY month DESC
		LIMIT $2`, vehicleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MonthlyReportEntry
	for rows.Next() {
		var r MonthlyReportEntry
		if err := rows.Scan(
			&r.VehicleID, &r.DisplayName, &r.MonthLabel, &r.TripCount, &r.TotalDistanceKM, &r.TotalAssistedKM, &r.ADRatioPct,
			&r.TotalEnergyUsedKWh, &r.AvgKWhPer100KM, &r.DrivingEnergyPct, &r.TempCtrlEnergyPct, &r.DeviceEnergyPct, &r.OtherEnergyPct,
			&r.ChargeCount, &r.TotalChargeKWh, &r.TotalChargeCost, &r.MaxTripKM, &r.TopDestination,
		); err != nil {
			return nil, err
		}
		r.ICEComparableCostRMB, r.EstimatedSavingsRMB = EstimateICESavings(r.TotalDistanceKM, r.TotalChargeCost)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *PGQuerier) QueryVehicleEvents(ctx context.Context, vehicleID int64, limit int) ([]VehicleEventSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := q.pool.Query(ctx, `
		SELECT id, vehicle_id, source, category, title, content, occurred_at
		FROM analytics.v_vehicle_events
		WHERE ($1::bigint = 0 OR vehicle_id IS NULL OR vehicle_id = $1)
		ORDER BY occurred_at DESC
		LIMIT $2`, vehicleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VehicleEventSummary
	for rows.Next() {
		var e VehicleEventSummary
		if err := rows.Scan(&e.ID, &e.VehicleID, &e.Source, &e.Category, &e.Title, &e.Content, &e.OccurredAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (q *PGQuerier) GetSystemHealth(ctx context.Context) (SystemHealth, error) {
	var h SystemHealth
	err := q.pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE started_at >= now() - interval '24 hours'),
			COUNT(*) FILTER (WHERE started_at >= now() - interval '24 hours' AND status = 'error'),
			COUNT(*) FILTER (WHERE started_at >= now() - interval '24 hours' AND status = 'rate_limited'),
			COUNT(*) FILTER (WHERE started_at >= now() - interval '24 hours' AND status = 'auth_expired'),
			COALESCE(AVG(latency_ms) FILTER (WHERE started_at >= now() - interval '24 hours' AND status = 'ok'), 0),
			MAX(started_at),
			(SELECT error_message FROM analytics.v_system_health WHERE error_message IS NOT NULL ORDER BY started_at DESC LIMIT 1)
		FROM analytics.v_system_health`).Scan(
		&h.TotalRunsLast24h, &h.ErrorRunsLast24h, &h.RateLimited24h,
		&h.AuthExpired24h, &h.AvgLatencyMS, &h.LastSyncAt, &h.LastErrorMessage)
	if err != nil {
		return SystemHealth{}, fmt.Errorf("query system health: %w", err)
	}
	return h, nil
}

// MemoryQuerier provides deterministic mock data for unit tests and `--mock` CLI/MCP smoke tests.
type MemoryQuerier struct {
	Vehicles       []VehicleSummary
	Statuses       []VehicleStatus
	Trips          []TripSummary
	Charges        []ChargeSummary
	Efficiency     []EfficiencyStat
	Drain          []DrainSummary
	Footprint      []FootprintEntry
	Maintenance    []MaintenanceSummary
	HomeChargers   []HomeChargerSummary
	ADProgress     []ADProgressEntry
	DailyAD        []DailyADStat
	Care           VehicleCareSummary
	VehicleConfigs []VehicleConfigSummary
	MonthlyReports []MonthlyReportEntry
	Events         []VehicleEventSummary
	Health         SystemHealth
}

// NewMockQuerier builds a realistic read-only sample dataset (zero real user data).
func NewMockQuerier() *MemoryQuerier {
	now := time.Now().UTC().Truncate(time.Minute)
	f64 := func(v float64) *float64 { return &v }
	str := func(v string) *string { return &v }
	bl := func(v bool) *bool { return &v }
	iv := func(v int) *int { return &v }
	ended := now.Add(-45 * time.Minute)
	started := ended.Add(-28 * time.Minute)

	return &MemoryQuerier{
		Vehicles: []VehicleSummary{
			{
				ID: 1, DisplayName: "Demo SU7 Max", Model: "SU7 Max", Plate: "DEMO-001",
				BatteryCapacityKWh: f64(101.0), RangeMode: "estimated", OwnershipSource: "authorized",
				CollectorState: "Suspended", VehicleActivity: "Parked", Enabled: true, UpdatedAt: now,
			},
		},
		Statuses: []VehicleStatus{
			{
				VehicleID: 1, DisplayName: "Demo SU7 Max", Model: "SU7 Max", Plate: "DEMO-001",
				CollectorState: "Suspended", VehicleActivity: "Parked",
				ObservedAt: now.Add(-15 * time.Minute), ReceivedAt: now.Add(-15 * time.Minute),
				Source: "telemetry", Quality: "cached",
				SOCPercent: f64(76), RangeKM: f64(488), OdometerKM: f64(8421.3),
				Gear: str("P"), Locked: bl(true), ACOn: bl(false), InsideTempC: f64(19.5),
				TireFLBar: f64(2.9), TireFRBar: f64(2.9), TireRLBar: f64(2.9), TireRRBar: f64(2.9),
				ParkingSpot: str("B2-108"),
			},
		},
		Trips: []TripSummary{
			{
				ID: 1, VehicleID: 1, DisplayName: "Demo SU7 Max", Source: "cloud_history", Quality: "reconciled",
				StartedAt: started, EndedAt: &ended, DurationSec: iv(1680),
				DistanceKM: f64(18.6), EnergyUsedKWh: f64(2.74), AvgConsumption: f64(14.7),
				AssistedDriveKM: f64(11.2), StartGeofence: str("Office"), EndGeofence: str("Home"),
				StartCity: str("Shanghai"), EndCity: str("Shanghai"),
			},
		},
		Charges: []ChargeSummary{
			{
				ID: 1, VehicleID: 1, DisplayName: "Demo SU7 Max", Source: "telemetry", Quality: "live",
				StartedAt: now.Add(-36 * time.Hour), EndedAt: &started, DurationSec: iv(14400),
				StartSOC: f64(32), EndSOC: f64(80), EffectiveEnergyKWh: f64(28.0),
				EnergySourcePriority: "power_integral", GeofenceName: str("Home"),
				EffectiveCost: f64(12.60), CostCurrency: "CNY",
				WGS84Lat: f64(31.2304), WGS84Lon: f64(121.4737),
			},
		},
		Efficiency: []EfficiencyStat{
			{
				VehicleID: 1, DisplayName: "Demo SU7 Max", Month: time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC),
				TripCount: 42, TotalDistanceKM: 912.4, TotalEnergyUsedKWh: 135.2, TotalAssistedKM: 410.0, AvgKWhPer100KM: f64(14.8),
			},
		},
		Drain: []DrainSummary{
			{
				ID: 1, VehicleID: 1, DisplayName: "Demo SU7 Max",
				StartedAt: now.Add(-12 * time.Hour), EndedAt: &now, DurationSec: iv(43200),
				SOCLostPct: f64(0.5), RangeLostKM: f64(3.0), EnergyLostKWh: f64(0.5),
				SleepRatio: f64(0.96), GeofenceName: str("Home"),
			},
		},
		Footprint: []FootprintEntry{
			{VehicleID: 1, Province: str("Shanghai"), City: "Shanghai", Adcode: str("310000"), VisitCount: 42, FirstVisited: now.AddDate(0, -3, 0), LastVisitedAt: now},
		},
		Maintenance: []MaintenanceSummary{
			{VehicleID: 1, DisplayName: "Demo SU7 Max", Code: "CABIN_AIR_FILTER", Name: "空调滤芯", RemainingPct: 78.5, NeedMaintenance: false, UpdatedAt: now},
		},
		HomeChargers: []HomeChargerSummary{
			{ID: 1, Name: "Demo Home Wallbox", Model: "7kW", OnlineStatus: 1, SignalLevel: 4, MonthKWh: f64(142.5), YearKWh: f64(1680.2), UpdatedAt: now},
		},
		ADProgress: []ADProgressEntry{
			{VehicleID: 1, DisplayName: "Demo SU7 Max", SnapshotDate: now, ActiveDays: 65, TotalMileageKM: 1840.2, HNOAMileageKM: 1120.0, CNOAMileageKM: 320.2, NOAMileageKM: 1440.2, LCCMileageKM: 400.0, ParkingCount: 38, UpdatedAt: now},
		},
		DailyAD: []DailyADStat{
			{VehicleID: 1, DisplayName: "Demo SU7 Max", StatDate: now.Truncate(24 * time.Hour), HumanMileageKM: 18.0, ADMileageKM: 24.0, TotalMileageKM: 42.0, ADMileagePct: 57.1},
		},
		Care: VehicleCareSummary{
			Reminders: []ServiceReminderSummary{
				{VehicleID: 1, DisplayName: "Demo SU7 Max", ReminderID: "rem-demo-1", DueAt: func(t time.Time) *time.Time { return &t }(now.AddDate(0, 0, 25)), DaysRemaining: iv(25), Title: "商业险到期提醒", Description: "示例保险提醒", UpdatedAt: now},
			},
			Equities: []EquityPackageSummary{
				{VehicleID: 1, DisplayName: "Demo SU7 Max", BenefitGroupID: "eq-demo-1", Title: "整车质保", StatusText: "生效中", EndedAt: func(t time.Time) *time.Time { return &t }(now.AddDate(2, 0, 0)), DaysRemaining: iv(730), ItemCount: 5, UpdatedAt: now},
			},
			LatestMetric: &VehicleDailyMetric{
				VehicleID: 1, DisplayName: "Demo SU7 Max", StatDate: now.Truncate(24 * time.Hour),
				TrafficPackage: "车载网络流量", TrafficSurplus: f64(210), TrafficTotal: f64(365), TrafficUnit: "天",
				SentryDayCount: iv(1), SentryTotalCount: iv(12), UpdatedAt: now,
			},
		},
		VehicleConfigs: []VehicleConfigSummary{
			{VehicleID: 1, DisplayName: "Demo SU7 Max", Capability: "config_1", Value: "20寸轮毂", ChineseDesc: "轮毂规格", VerifiedAt: now},
		},
		MonthlyReports: func() []MonthlyReportEntry {
			ice, sav := EstimateICESavings(912.4, 118.5)
			return []MonthlyReportEntry{
				{
					VehicleID: 1, DisplayName: "Demo SU7 Max", MonthLabel: now.Format("2006-01"),
					TripCount: 42, TotalDistanceKM: 912.4, TotalAssistedKM: 410.0, ADRatioPct: 44.9,
					TotalEnergyUsedKWh: 135.2, AvgKWhPer100KM: f64(14.8),
					DrivingEnergyPct: f64(79), TempCtrlEnergyPct: f64(14), DeviceEnergyPct: f64(5), OtherEnergyPct: f64(2),
					ChargeCount: 6, TotalChargeKWh: 152.0, TotalChargeCost: 118.5, MaxTripKM: 128.4, TopDestination: "Home",
					ICEComparableCostRMB: ice, EstimatedSavingsRMB: sav,
				},
			}
		}(),
		Events: []VehicleEventSummary{
			{ID: 1, VehicleID: func(v int64) *int64 { return &v }(1), Source: "ota", Category: "ota_update", Title: "OTA 1.20.0", Content: "Sample release note", OccurredAt: now.Add(-24 * time.Hour)},
		},
		Health: SystemHealth{
			TotalRunsLast24h: 48, ErrorRunsLast24h: 0, RateLimited24h: 0, AuthExpired24h: 0,
			AvgLatencyMS: 185.5, LastSyncAt: &now,
		},
	}
}

func (m *MemoryQuerier) ListVehicles(context.Context) ([]VehicleSummary, error) {
	return m.Vehicles, nil
}
func (m *MemoryQuerier) GetLatestStatus(_ context.Context, vehicleID int64) (VehicleStatus, error) {
	for _, s := range m.Statuses {
		if vehicleID == 0 || s.VehicleID == vehicleID {
			return s, nil
		}
	}
	return VehicleStatus{}, ErrNotFound
}
func (m *MemoryQuerier) QueryTrips(context.Context, TripFilter) ([]TripSummary, error) {
	return m.Trips, nil
}
func (m *MemoryQuerier) QueryCharges(context.Context, ChargeFilter) ([]ChargeSummary, error) {
	return m.Charges, nil
}
func (m *MemoryQuerier) GetEfficiencyStats(context.Context, int64, int) ([]EfficiencyStat, error) {
	return m.Efficiency, nil
}
func (m *MemoryQuerier) GetParkingDrain(context.Context, int64, int) ([]DrainSummary, error) {
	return m.Drain, nil
}
func (m *MemoryQuerier) GetFootprintSummary(context.Context, int64) ([]FootprintEntry, error) {
	return m.Footprint, nil
}
func (m *MemoryQuerier) GetMaintenance(context.Context, int64) ([]MaintenanceSummary, error) {
	return m.Maintenance, nil
}
func (m *MemoryQuerier) ListHomeChargers(context.Context) ([]HomeChargerSummary, error) {
	return m.HomeChargers, nil
}
func (m *MemoryQuerier) GetADProgress(context.Context, int64, int) ([]ADProgressEntry, error) {
	return m.ADProgress, nil
}
func (m *MemoryQuerier) GetDailyADStats(context.Context, int64, int) ([]DailyADStat, error) {
	return m.DailyAD, nil
}
func (m *MemoryQuerier) GetVehicleCare(context.Context, int64) (VehicleCareSummary, error) {
	return m.Care, nil
}
func (m *MemoryQuerier) GetVehicleConfigs(context.Context, int64) ([]VehicleConfigSummary, error) {
	return m.VehicleConfigs, nil
}
func (m *MemoryQuerier) GetMonthlyReports(context.Context, int64, int) ([]MonthlyReportEntry, error) {
	return m.MonthlyReports, nil
}
func (m *MemoryQuerier) QueryVehicleEvents(context.Context, int64, int) ([]VehicleEventSummary, error) {
	return m.Events, nil
}
func (m *MemoryQuerier) GetSystemHealth(context.Context) (SystemHealth, error) {
	return m.Health, nil
}
