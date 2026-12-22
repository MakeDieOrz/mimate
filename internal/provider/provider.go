package provider

import (
	"context"
	"time"
)

// AuthCredentials holds long-lived Xiaomi account session material.
// Never log this struct directly.
type AccountCredentials struct {
	PassToken       string
	UserID          string
	DeviceID        string // Passport account deviceId (16-char alnum on native SDK, YSFTV... on legacy shared)
	MobileID        string // Optional ICCC gateway mobileId (36-char UUID on iOS; defaults to DeviceID)
	DeviceProfile   string // "android", "ios", or "ipad" (defaults to "android")
	ExpectedCUserID string
}

// ServiceSession holds short-lived EV API session material derived via STS exchange.
// Never log this struct directly.
type ServiceSession struct {
	ServiceToken  string
	CUserID       string
	MobileID      string
	DeviceProfile string
	Ssecurity     string
	PH            string
	SLH           string
}

// LoginChallenge represents a pending SMS verification step during account login.
type LoginChallenge struct {
	NeedCode bool
	Context  string
}

// QRLoginStatus holds non-secret state for an active Xiaomi QR code login flow.
type QRLoginStatus struct {
	ID            string    `json:"id"`
	Status        string    `json:"status"` // "pending", "completed", "failed", "expired"
	QRDataURI     string    `json:"-"`
	Tips          string    `json:"tips,omitempty"`
	Message       string    `json:"message,omitempty"`
	VehiclesAdded int       `json:"vehicles_added,omitempty"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// Vehicle describes a Xiaomi EV returned by getUserCarListV3.
type Vehicle struct {
	VID             string `json:"vid"`
	Name            string `json:"name"`
	Model           string `json:"model"`
	Plate           string `json:"plate"`
	VIN             string `json:"vin,omitempty"`
	OTAVersion      string `json:"ota_version,omitempty"`
	OwnershipSource string `json:"ownership_source"` // "own" or "authorized"
}

// TelemetrySnapshot contains normalized read-only vehicle telemetry.
type TelemetrySnapshot struct {
	VID                      string           `json:"vid"`
	ObservedAt               time.Time        `json:"observed_at"`
	ReceivedAt               time.Time        `json:"received_at"`
	Source                   string           `json:"source"`
	Quality                  string           `json:"quality"`
	SOCPercent               *float64         `json:"soc_percent,omitempty"`
	RangeKM                  *float64         `json:"range_km,omitempty"`
	StandardRangeKM          *float64         `json:"standard_range_km,omitempty"`
	OdometerKM               *float64         `json:"odometer_km,omitempty"`
	SpeedKMH                 *float64         `json:"speed_kmh,omitempty"`
	Gear                     string           `json:"gear,omitempty"`
	Locked                   *bool            `json:"locked,omitempty"`
	ACOn                     *bool            `json:"ac_on,omitempty"`
	InsideTempC              *float64         `json:"inside_temp_c,omitempty"`
	OutsideTempC             *float64         `json:"outside_temp_c,omitempty"`
	TargetTempC              *float64         `json:"target_temp_c,omitempty"`
	TireFLBar                *float64         `json:"tire_fl_bar,omitempty"`
	TireFRBar                *float64         `json:"tire_fr_bar,omitempty"`
	TireRLBar                *float64         `json:"tire_rl_bar,omitempty"`
	TireRRBar                *float64         `json:"tire_rr_bar,omitempty"`
	WindowFLPct              *float64         `json:"window_fl_pct,omitempty"`
	WindowFRPct              *float64         `json:"window_fr_pct,omitempty"`
	WindowRLPct              *float64         `json:"window_rl_pct,omitempty"`
	WindowRRPct              *float64         `json:"window_rr_pct,omitempty"`
	TrunkState               *int             `json:"trunk_state,omitempty"`
	RemoteBootActive         *bool            `json:"remote_boot_active,omitempty"`
	SentryModeOn             *bool            `json:"sentry_mode_on,omitempty"`
	ChargingState            string           `json:"charging_state,omitempty"`
	ChargingPlugged          *bool            `json:"charging_plugged,omitempty"`
	ChargingPowerKW          *float64         `json:"charging_power_kw,omitempty"`
	ChargingVoltageV         *float64         `json:"charging_voltage_v,omitempty"`
	ChargingCurrentA         *float64         `json:"charging_current_a,omitempty"`
	ChargingEnergyAddedKWh   *float64         `json:"charging_energy_added_kwh,omitempty"`
	ChargingMinutesRemaining *int             `json:"charging_minutes_remaining,omitempty"`
	ChargingSpeedKMH         *float64         `json:"charging_speed_kmh,omitempty"`
	ChargingStandardSpeedKMH *float64         `json:"charging_standard_speed_kmh,omitempty"`
	ChargingLimitPct         *int             `json:"charging_limit_pct,omitempty"`
	ChargingCurrentLimitA    *int             `json:"charging_current_limit_a,omitempty"`
	ParkingSpot              string           `json:"parking_spot,omitempty"`
	RawLat                   *float64         `json:"raw_lat,omitempty"`
	RawLon                   *float64         `json:"raw_lon,omitempty"`
	RawCoordType             *int             `json:"raw_coord_type,omitempty"`
	WGS84Lat                 *float64         `json:"wgs84_lat,omitempty"`
	WGS84Lon                 *float64         `json:"wgs84_lon,omitempty"`
	RawTimestamps            map[string]int64 `json:"raw_timestamps,omitempty"`
}

// ParkingSpot holds the parking bay label returned by parking-spot/query.
type ParkingSpot struct {
	Number string `json:"parking_spot_number"`
}

// TripRecord represents an official cloud-history trip summary.
type TripRecord struct {
	ExternalID    string    `json:"external_id"`
	StartedAt     time.Time `json:"started_at"`
	EndedAt       time.Time `json:"ended_at"`
	DurationSec   int64     `json:"duration_sec"`
	DistanceKM    float64   `json:"distance_km"`
	StartLocation string    `json:"start_location,omitempty"`
	EndLocation   string    `json:"end_location,omitempty"`
	DayStr        string    `json:"day_str,omitempty"`
}

// TripScoreItem represents a named driving or energy score entry.
type TripScoreItem struct {
	Item  string  `json:"item"`
	Score float64 `json:"score"`
}

// TripDetail contains detailed metrics and scores for a single official trip.
type TripDetail struct {
	TripRecord
	AvgSpeedKMH                  *float64        `json:"avg_speed_kmh,omitempty"`
	MaxSpeedKMH                  *float64        `json:"max_speed_kmh,omitempty"`
	EnergyConsumptionKWhPer100KM *float64        `json:"energy_consumption_kwh_per_100km,omitempty"`
	TotalPowerKWh                *float64        `json:"total_power_kwh,omitempty"`
	IdlePowerKWh                 *float64        `json:"idle_power_kwh,omitempty"`
	NOAMileageKM                 *float64        `json:"noa_mileage_km,omitempty"`
	LCCMileageKM                 *float64        `json:"lcc_mileage_km,omitempty"`
	StartLat                     *float64        `json:"start_lat,omitempty"`
	StartLon                     *float64        `json:"start_lon,omitempty"`
	EndLat                       *float64        `json:"end_lat,omitempty"`
	EndLon                       *float64        `json:"end_lon,omitempty"`
	GPSType                      int             `json:"gps_type"`
	DrivingScores                []TripScoreItem `json:"driving_scores,omitempty"`
	EnergyBreakdown              []TripScoreItem `json:"energy_breakdown,omitempty"`
}

// TripTrackPoint holds a single timestamped GPS point along a trip track.
type TripTrackPoint struct {
	Timestamp time.Time `json:"timestamp"`
	RawLat    float64   `json:"raw_lat"`
	RawLon    float64   `json:"raw_lon"`
	WGS84Lat  float64   `json:"wgs84_lat"`
	WGS84Lon  float64   `json:"wgs84_lon"`
	CoordType int       `json:"coord_type"`
}

// ChargeRecord represents an official vehicle cloud-history charging session.
type ChargeRecord struct {
	ExternalID       string    `json:"external_id"`
	Month            string    `json:"month,omitempty"`
	StartedAt        time.Time `json:"started_at"`
	DurationSec      int64     `json:"duration_sec"`
	ChargeType       string    `json:"charge_type"`
	EnergyInputKWh   float64   `json:"energy_input_kwh"`
	BatteryEnergyKWh float64   `json:"battery_energy_kwh"`
	LossPercent      *float64  `json:"loss_percent,omitempty"`
}

// HomeCharger describes a bound Xiaomi residential wallbox charger.
type HomeCharger struct {
	EquipmentID       string   `json:"equipment_id"`
	Name              string   `json:"name"`
	Model             string   `json:"model,omitempty"`
	FirmwareVersion   string   `json:"firmware_version,omitempty"`
	OnlineStatus      int      `json:"online_status"`
	BindStatus        int      `json:"bind_status"`
	EquipmentStatus   int      `json:"equipment_status,omitempty"`
	SignalLevel       int      `json:"signal_level,omitempty"`
	UpgradeAvailable  bool     `json:"upgrade_available"`
	ChargingPowerKW   *float64 `json:"charging_power_kw,omitempty"`
	ClockChargeStatus *int     `json:"clock_charge_status,omitempty"`
}

// HomeChargerStats summarizes monthly and yearly wallbox meter energy.
type HomeChargerStats struct {
	EquipmentID string  `json:"equipment_id"`
	MonthKWh    float64 `json:"month_kwh"`
	YearKWh     float64 `json:"year_kwh"`
}

// HomeChargerSession represents a wallbox metered charging record.
// Note: PlugEndAt - PlugStartAt is the total plug-in window; ActiveMinutes is actual charging duration.
type HomeChargerSession struct {
	TradeID        string    `json:"trade_id"`
	PlugStartAt    time.Time `json:"plug_start_at"`
	PlugEndAt      time.Time `json:"plug_end_at"`
	ActiveMinutes  int       `json:"active_minutes"`
	MeterEnergyKWh float64   `json:"meter_energy_kwh"`
	ErrorCode      string    `json:"error_code,omitempty"`
}

// PublicChargeOrder represents a public supercharging or partner fast-charging order.
type PublicChargeOrder struct {
	OrderID       string    `json:"order_id"`
	StationName   string    `json:"station_name,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	EnergyKWh     *float64  `json:"energy_kwh,omitempty"`
	FeeRMB        float64   `json:"fee_rmb"`
	OrderStatus   int       `json:"order_status"`
	Completed     bool      `json:"completed"`
	PointsCount   int       `json:"points_count,omitempty"`
	CardDeductRMB float64   `json:"card_deduct_rmb,omitempty"`
}

// ADSummary holds aggregated assisted-driving mileage statistics.
type ADSummary struct {
	VID            string  `json:"vid"`
	Date           string  `json:"date,omitempty"`
	ActiveDays     int     `json:"active_days"`
	TotalMileageKM float64 `json:"total_mileage_km"`
	HNOAMileageKM  float64 `json:"hnoa_mileage_km"`
	CNOAMileageKM  float64 `json:"cnoa_mileage_km"`
	NOAMileageKM   float64 `json:"noa_mileage_km"`
	LCCMileageKM   float64 `json:"lcc_mileage_km"`
	ACCMileageKM   float64 `json:"acc_mileage_km"`
	ParkingCount   int     `json:"parking_count"`
}

// MaintenanceItem represents a single consumable or service interval item.
type MaintenanceItem struct {
	Code            string  `json:"code"`
	Name            string  `json:"name"`
	RemainingPct    float64 `json:"remaining_pct"`
	NeedMaintenance bool    `json:"need_maintenance"`
	WarningTip      string  `json:"warning_tip,omitempty"`
	ResetMode       string  `json:"reset_mode,omitempty"`
}

// TrafficQuota describes the vehicle cellular data/service package balance.
type TrafficQuota struct {
	PackageName string  `json:"package_name,omitempty"`
	Surplus     float64 `json:"surplus"`
	Total       float64 `json:"total"`
	Unit        string  `json:"unit,omitempty"`
}

// OTAStatus holds the current vehicle software version metadata.
type OTAStatus struct {
	DisplayVersion string `json:"display_version"`
	PackageName    string `json:"package_name,omitempty"`
}

// InboxMessage represents a read-only notification center message.
type InboxMessage struct {
	MsgID      string    `json:"msg_id"`
	TabType    string    `json:"tab_type,omitempty"`
	GroupType  string    `json:"group_type,omitempty"`
	GroupName  string    `json:"group_name,omitempty"`
	ReadStatus int       `json:"read_status"`
	Timestamp  time.Time `json:"timestamp"`
	Title      string    `json:"title,omitempty"`
	Content    string    `json:"content,omitempty"`
}

// TripYearMonths lists available trip history months for a given year.
type TripYearMonths struct {
	Year   string   `json:"year"`
	Months []string `json:"months"`
}

// DayMileage holds the total distance driven on a single calendar day.
type DayMileage struct {
	Date      string  `json:"date"`
	MileageKM float64 `json:"mileage_km"`
}

// TripMonthStats summarizes monthly mileage, energy breakdown, and assisted-driving metrics.
type TripMonthStats struct {
	Month              string       `json:"month"`
	TotalMileageKM     float64      `json:"total_mileage_km"`
	AvailDays          int          `json:"avail_days"`
	MaxTripMileageKM   float64      `json:"max_trip_mileage_km"`
	MaxTripDurationSec int64        `json:"max_trip_duration_sec"`
	TotalEnergyKWh     float64      `json:"total_energy_kwh"`
	AvgEnergyPer100KM  float64      `json:"avg_energy_per_100km"`
	BestEnergyPer100KM float64      `json:"best_energy_per_100km"`
	DrivingEnergyPct   float64      `json:"driving_energy_pct"`
	TempCtrlEnergyPct  float64      `json:"temp_ctrl_energy_pct"`
	DeviceEnergyPct    float64      `json:"device_energy_pct"`
	OtherEnergyPct     float64      `json:"other_energy_pct"`
	ADMileageKM        float64      `json:"ad_mileage_km"`
	ADDurationSec      int64        `json:"ad_duration_sec"`
	HNOAMileageKM      float64      `json:"hnoa_mileage_km"`
	CNOAMileageKM      float64      `json:"cnoa_mileage_km"`
	APACount           int          `json:"apa_count"`
	AVPCount           int          `json:"avp_count"`
	DailyMileages      []DayMileage `json:"daily_mileages,omitempty"`
}

// ChargeMonthRange defines the earliest and latest months with charging history.
type ChargeMonthRange struct {
	BeginYear  int `json:"begin_year"`
	BeginMonth int `json:"begin_month"`
	EndYear    int `json:"end_year"`
	EndMonth   int `json:"end_month"`
}

// ChargeDayStat holds AC and DC energy added on a single day (YYYYMMDD integer).
type ChargeDayStat struct {
	Day         int      `json:"day"`
	ACEnergyKWh *float64 `json:"ac_energy_kwh,omitempty"`
	DCEnergyKWh *float64 `json:"dc_energy_kwh,omitempty"`
}

// ChargeMonthStats summarizes monthly charging energy and estimated cost.
type ChargeMonthStats struct {
	Month          string          `json:"month"`
	TotalEnergyKWh float64         `json:"total_energy_kwh"`
	TotalPriceRMB  float64         `json:"total_price_rmb"`
	ACEnergyKWh    float64         `json:"ac_energy_kwh"`
	DCEnergyKWh    float64         `json:"dc_energy_kwh"`
	DayDetails     []ChargeDayStat `json:"day_details,omitempty"`
}

// ChargeMonthBreakdown holds AC and DC energy totals for a single month (YYYYMM integer).
type ChargeMonthBreakdown struct {
	Month       int      `json:"month"`
	ACEnergyKWh *float64 `json:"ac_energy_kwh,omitempty"`
	DCEnergyKWh *float64 `json:"dc_energy_kwh,omitempty"`
}

// ChargeYearStats summarizes yearly charging energy and estimated cost.
type ChargeYearStats struct {
	Year           string                 `json:"year"`
	TotalEnergyKWh float64                `json:"total_energy_kwh"`
	TotalPriceRMB  float64                `json:"total_price_rmb"`
	ACEnergyKWh    float64                `json:"ac_energy_kwh"`
	DCEnergyKWh    float64                `json:"dc_energy_kwh"`
	MonthDetails   []ChargeMonthBreakdown `json:"month_details,omitempty"`
}

// ChargePriceConfig holds the default and custom AC/DC unit electricity prices.
type ChargePriceConfig struct {
	DefaultACPrice   float64 `json:"default_ac_price"`
	DefaultDCPrice   float64 `json:"default_dc_price"`
	UseCustomACPrice bool    `json:"use_custom_ac_price"`
	UseCustomDCPrice bool    `json:"use_custom_dc_price"`
	CustomACPrice    float64 `json:"custom_ac_price"`
	CustomDCPrice    float64 `json:"custom_dc_price"`
}

// ADPeriodPoint represents one day/week/month point of assisted-driving vs manual mileage.
type ADPeriodPoint struct {
	Date           string  `json:"date"`
	HumanMileageKM float64 `json:"human_mileage_km"`
	ADMileageKM    float64 `json:"ad_mileage_km"`
	TotalMileageKM float64 `json:"total_mileage_km"`
	ADMileagePct   float64 `json:"ad_mileage_pct"`
}

// ADPeriodData contains 30-day, 12-week, and 12-month assisted-driving series.
type ADPeriodData struct {
	VID       string          `json:"vid"`
	DayData   []ADPeriodPoint `json:"day_data,omitempty"`
	WeekData  []ADPeriodPoint `json:"week_data,omitempty"`
	MonthData []ADPeriodPoint `json:"month_data,omitempty"`
}

// VehicleConfigItem represents one vehicle hardware/option configuration entry.
type VehicleConfigItem struct {
	Number      int    `json:"number"`
	Value       string `json:"value"`
	Desc        string `json:"desc,omitempty"`
	ChineseDesc string `json:"chinese_desc,omitempty"`
}

// OTADetails combines current vehicle OTA version, release notes, and pending task status.
type OTADetails struct {
	DisplayVersion         string                 `json:"display_version"`
	PackageName            string                 `json:"package_name,omitempty"`
	ShortDescription       string                 `json:"short_description,omitempty"`
	DetailedDescriptionURL string                 `json:"detailed_description_url,omitempty"`
	HasPendingTask         bool                   `json:"has_pending_task"`
	PendingTaskRaw         map[string]interface{} `json:"pending_task_raw,omitempty"`
}

// SentryEventTotal holds read-only sentry event counters.
type SentryEventTotal struct {
	TotalCount int `json:"total_count"`
	DayCount   int `json:"day_count"`
}

// HomeChargerVehicle describes a vehicle bound to a Xiaomi wallbox charger.
type HomeChargerVehicle struct {
	VID    string `json:"vid"`
	VIN    string `json:"vin,omitempty"`
	Name   string `json:"name,omitempty"`
	Plate  string `json:"plate,omitempty"`
	Status int    `json:"status"`
}

// ServiceReminder represents a vehicle insurance, network, or service reminder card.
type ServiceReminder struct {
	ReminderID  string    `json:"reminder_id"`
	DueAt       time.Time `json:"due_at"`
	HasUnread   bool      `json:"has_unread"`
	Title       string    `json:"title,omitempty"`
	Description string    `json:"description,omitempty"`
	ActionLabel string    `json:"action_label,omitempty"`
}

// ParkingPhoto holds metadata for a cloud-cached surround-view parking photo.
// SecretKey is intentionally excluded from JSON serialization and never persisted.
type ParkingPhoto struct {
	PictureType       string    `json:"picture_type"`
	ObjectName        string    `json:"object_name"`
	DownloadURI       string    `json:"download_uri,omitempty"`
	SecretKey         string    `json:"-"`
	Timestamp         time.Time `json:"timestamp"`
	StitchStatus      int       `json:"stitch_status"`
	OriginFileSize    int64     `json:"origin_file_size"`
	OriginHash        string    `json:"origin_hash"`
	EncryptedFileSize int64     `json:"encrypted_file_size"`
	EncryptedHash     string    `json:"encrypted_hash"`
}

// EquityPackage describes a vehicle warranty, insurance, or service benefit package.
type EquityPackage struct {
	BenefitGroupID string     `json:"benefit_group_id,omitempty"`
	BenefitType    string     `json:"benefit_type,omitempty"`
	Title          string     `json:"title"`
	SubTitle       string     `json:"sub_title,omitempty"`
	StatusText     string     `json:"status_text,omitempty"`
	Status         int        `json:"status"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
	ItemCount      int        `json:"item_count"`
}

// AuthProvider handles read-only session authentication and renewal.
type AuthProvider interface {
	ExchangePassToken(ctx context.Context, creds AccountCredentials) (ServiceSession, error)
}

// TelemetryProvider exposes strictly read-only vehicle discovery and telemetry.
// No control/write methods or camera/sentry methods are permitted in core.
type TelemetryProvider interface {
	ListVehicles(ctx context.Context, sess ServiceSession) ([]Vehicle, error)
	FetchTelemetry(ctx context.Context, sess ServiceSession, vid string) (TelemetrySnapshot, error)
	FetchParkingSpot(ctx context.Context, sess ServiceSession, vid string) (ParkingSpot, error)
}

// ControlProvider defines the opt-in Tier 1 cabin comfort and sentry switch interface.
// Physical security and driving controls (locks, trunk, windows, remote start, horn/flash)
// are permanently excluded by design. This interface is never exposed to MCP or Grafana.
type ControlProvider interface {
	SetACPower(ctx context.Context, sess ServiceSession, vid string, on bool) error
	SetTargetTemp(ctx context.Context, sess ServiceSession, vid string, tempC float64) (float64, error)
	SetMaxHeat(ctx context.Context, sess ServiceSession, vid string, on bool) error
	SetMaxCool(ctx context.Context, sess ServiceSession, vid string, on bool) error
	SetDefrost(ctx context.Context, sess ServiceSession, vid string, on bool) error
	SetSentryMode(ctx context.Context, sess ServiceSession, vid string, on bool) error
	SetChargingPower(ctx context.Context, sess ServiceSession, vid string, on bool) error
	SetChargingCurrentA(ctx context.Context, sess ServiceSession, vid string, amps int) (int, error)
}

// ChargingStationSummary holds a public charging station returned by Xiaomi cloud map search.
type ChargingStationSummary struct {
	StationID      string  `json:"station_id"`
	StationName    string  `json:"station_name"`
	Address        string  `json:"address,omitempty"`
	Operator       string  `json:"operator,omitempty"`
	WGS84Lat       float64 `json:"wgs84_lat"`
	WGS84Lon       float64 `json:"wgs84_lon"`
	DistanceM      int     `json:"distance_m"`
	BusinessHours  string  `json:"business_hours,omitempty"`
	SuperTotal     int     `json:"super_total"`
	SuperFree      int     `json:"super_free"`
	SuperMaxPower  float64 `json:"super_max_power"`
	FastTotal      int     `json:"fast_total"`
	FastFree       int     `json:"fast_free"`
	FastMaxPower   float64 `json:"fast_max_power"`
	SlowTotal      int     `json:"slow_total"`
	SlowFree       int     `json:"slow_free"`
	SlowMaxPower   float64 `json:"slow_max_power"`
	TotalFee       float64 `json:"total_fee"`
	IsSupercharger bool    `json:"is_supercharger"`
}

// StationPricePeriod is a normalized non-overlapping time-of-use electricity + service rate window.
type StationPricePeriod struct {
	Label       string  `json:"label"`
	StartMinute int     `json:"start_minute"`
	EndMinute   int     `json:"end_minute"`
	StartTime   string  `json:"start_time"`
	EndTime     string  `json:"end_time"`
	ElecFee     float64 `json:"electricity_fee"`
	ServiceFee  float64 `json:"service_fee"`
	TotalPrice  float64 `json:"total_price"`
}

// ChargingStationDetail holds full public charging station metadata and normalized TOU periods.
type ChargingStationDetail struct {
	StationID      string               `json:"station_id"`
	StationName    string               `json:"station_name"`
	Operator       string               `json:"operator,omitempty"`
	Address        string               `json:"address,omitempty"`
	WGS84Lat       float64              `json:"wgs84_lat"`
	WGS84Lon       float64              `json:"wgs84_lon"`
	BusinessHours  string               `json:"business_hours,omitempty"`
	ParkFee        string               `json:"park_fee,omitempty"`
	SiteGuide      string               `json:"site_guide,omitempty"`
	PlugAndCharge  string               `json:"plug_and_charge,omitempty"`
	SuperCount     int                  `json:"super_count"`
	FastCount      int                  `json:"fast_count"`
	SlowCount      int                  `json:"slow_count"`
	IsSupercharger bool                 `json:"is_supercharger"`
	PricePeriods   []StationPricePeriod `json:"price_periods"`
}

// HistoryProvider defines the read-only contract for official cloud trip, charging,
// home wallbox, public order, assisted-driving, maintenance, OTA, and inbox data.
type HistoryProvider interface {
	ListTrips(ctx context.Context, sess ServiceSession, vid, beginDate string) ([]TripRecord, error)
	GetTripDetail(ctx context.Context, sess ServiceSession, vid, tripID string) (TripDetail, error)
	GetTripTrack(ctx context.Context, sess ServiceSession, vid, tripID string) ([]TripTrackPoint, error)
	FetchTripMonths(ctx context.Context, sess ServiceSession, vid string) ([]TripYearMonths, error)
	FetchTripMonthStats(ctx context.Context, sess ServiceSession, vid, month string) (TripMonthStats, error)
	ListCharges(ctx context.Context, sess ServiceSession, vid, beginMonth string) ([]ChargeRecord, error)
	FetchChargeMonthRange(ctx context.Context, sess ServiceSession, vid string) (ChargeMonthRange, error)
	FetchChargeMonthStats(ctx context.Context, sess ServiceSession, vid, month string) (ChargeMonthStats, error)
	FetchChargeYearStats(ctx context.Context, sess ServiceSession, vid, year string) (ChargeYearStats, error)
	FetchChargePriceConfig(ctx context.Context, sess ServiceSession, vid string) (ChargePriceConfig, error)
	ListHomeChargers(ctx context.Context, sess ServiceSession) ([]HomeCharger, error)
	GetHomeChargerStats(ctx context.Context, sess ServiceSession, equipmentID string, at time.Time) (HomeChargerStats, error)
	ListHomeChargerHistory(ctx context.Context, sess ServiceSession, equipmentID string, start, end time.Time) ([]HomeChargerSession, error)
	ListHomeChargerVehicles(ctx context.Context, sess ServiceSession, equipmentID string) ([]HomeChargerVehicle, error)
	ListPublicChargeOrders(ctx context.Context, sess ServiceSession, pageNum, pageSize int) ([]PublicChargeOrder, error)
	FetchADSummary(ctx context.Context, sess ServiceSession, vid string) (ADSummary, error)
	FetchADPeriodData(ctx context.Context, sess ServiceSession, vid string) (ADPeriodData, error)
	FetchVehicleConfigs(ctx context.Context, sess ServiceSession, vid string) ([]VehicleConfigItem, error)
	FetchMaintenancePlan(ctx context.Context, sess ServiceSession, vid string) ([]MaintenanceItem, error)
	FetchTrafficQuota(ctx context.Context, sess ServiceSession, vid string) (TrafficQuota, error)
	ListServiceReminders(ctx context.Context, sess ServiceSession, vid string) ([]ServiceReminder, error)
	ListEquityPackages(ctx context.Context, sess ServiceSession, vid string) ([]EquityPackage, error)
	FetchOTAStatus(ctx context.Context, sess ServiceSession, vid string) (OTAStatus, error)
	FetchOTADetails(ctx context.Context, sess ServiceSession, vid string) (OTADetails, error)
	FetchSentryEventTotal(ctx context.Context, sess ServiceSession, vid string) (SentryEventTotal, error)
	FetchParkingTime(ctx context.Context, sess ServiceSession, vid string) (string, error)
	FetchParkingPhotos(ctx context.Context, sess ServiceSession, vid string) ([]ParkingPhoto, error)
	DownloadAndDecryptParkingPhoto(ctx context.Context, photo ParkingPhoto) ([]byte, error)
	ListInboxMessages(ctx context.Context, sess ServiceSession, tabType string, limit int) ([]InboxMessage, error)
	SearchNearbyStations(ctx context.Context, sess ServiceSession, vid string, wgs84Lat, wgs84Lon float64, keyword string) ([]ChargingStationSummary, error)
	GetStationDetail(ctx context.Context, sess ServiceSession, stationID string) (ChargingStationDetail, error)
}
