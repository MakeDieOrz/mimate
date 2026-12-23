package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mimate/mimate/internal/geo"
	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/vault"
)

// AccountRecord represents non-secret metadata for a Xiaomi account.
type AccountRecord struct {
	ID            int64
	Label         string
	LoginMode     string // "shared" or "master"
	DeviceID      string
	Status        string
	LastErrorCode string
}

// VehicleRecord represents operational metadata for a tracked vehicle.
type VehicleRecord struct {
	ID              int64
	AccountID       int64
	VID             string
	DisplayName     string
	Model           string
	Plate           string
	OTAVersion      string
	CollectorState  string
	VehicleActivity string
	Enabled         bool
}

// VehicleEventRecord represents a deduplicated notification or OTA event.
type VehicleEventRecord struct {
	ExternalID string
	Category   string
	Title      string
	Content    string
	OccurredAt time.Time
}

// MonthlyVehicleStatsRecord holds official Xiaomi monthly mileage, AD, and energy breakdown stats.
type MonthlyVehicleStatsRecord struct {
	MonthStart        time.Time
	MonthLabel        string
	OfficialMileageKM *float64
	OfficialADKM      *float64
	HNOAKM            *float64
	CNOAKM            *float64
	TotalEnergyKWh    *float64
	AvgConsumption    *float64
	DrivingEnergyPct  *float64
	TempCtrlEnergyPct *float64
	DeviceEnergyPct   *float64
	OtherEnergyPct    *float64
}

// DailyADRecord holds one calendar day's assisted-driving vs manual driving distance.
type DailyADRecord struct {
	StatDate       time.Time // Calendar date (YYYY-MM-DD in UTC)
	HumanMileageKM float64
	ADMileageKM    float64
	TotalMileageKM float64
	ADMileagePct   float64
}

// VehicleDailyMetricsRecord holds daily vehicle cellular traffic quota and sentry counters.
type VehicleDailyMetricsRecord struct {
	StatDate         time.Time // Calendar date (YYYY-MM-DD in UTC)
	TrafficPackage   string
	TrafficSurplus   *float64
	TrafficTotal     *float64
	TrafficUnit      string
	SentryDayCount   *int
	SentryTotalCount *int
}

// SyncRunRecord logs a collector or reconciler execution outcome.
type SyncRunRecord struct {
	VehicleID    *int64
	Stream       string
	Status       string
	HTTPStatus   int
	LatencyMS    int
	ItemsSynced  int
	ErrorMessage string
	StartedAt    time.Time
	FinishedAt   time.Time
}

// Store defines the persistence contract required by the collector daemon and CLI.
type Store interface {
	UpsertAccountWithCredentials(ctx context.Context, acct AccountRecord, creds provider.AccountCredentials, sess *provider.ServiceSession) (int64, error)
	ListActiveAccounts(ctx context.Context) ([]AccountRecord, error)
	LoadAccountAuth(ctx context.Context, accountID int64) (provider.AccountCredentials, provider.ServiceSession, error)
	SaveAccountSession(ctx context.Context, accountID int64, sess provider.ServiceSession) error
	MarkAccountStatus(ctx context.Context, accountID int64, status, errCode string) error

	UpsertVehicle(ctx context.Context, accountID int64, v provider.Vehicle) (int64, error)
	ListEnabledVehicles(ctx context.Context, accountID int64) ([]VehicleRecord, error)
	UpdateVehicleState(ctx context.Context, vehicleID int64, collectorState, vehicleActivity string) error

	InsertTelemetrySample(ctx context.Context, vehicleID int64, snap provider.TelemetrySnapshot) error
	TransitionStateInterval(ctx context.Context, vehicleID int64, newState, newActivity string, at time.Time, snap *provider.TelemetrySnapshot, reason string) error
	RecordParkingObservation(ctx context.Context, vehicleID int64, parked bool, snap provider.TelemetrySnapshot, dtSec int) error
	RecordChargingObservation(ctx context.Context, vehicleID int64, charging bool, snap provider.TelemetrySnapshot) error

	UpsertVehicleConfigs(ctx context.Context, vehicleID int64, items []provider.VehicleConfigItem) error
	UpsertTrip(ctx context.Context, vehicleID int64, trip provider.TripRecord, detail *provider.TripDetail) (int64, bool, error)
	ReplaceTripPositions(ctx context.Context, tripID, vehicleID int64, pts []provider.TripTrackPoint) error
	UpsertChargeSession(ctx context.Context, vehicleID int64, ch provider.ChargeRecord) (int64, error)
	UpsertHomeCharger(ctx context.Context, accountID int64, hc provider.HomeCharger, stats *provider.HomeChargerStats, boundVID string) (int64, error)
	UpsertHomeChargerSession(ctx context.Context, chargerID int64, s provider.HomeChargerSession) error
	UpsertPublicChargeOrder(ctx context.Context, accountID int64, o provider.PublicChargeOrder) error
	ReconcileChargingLedger(ctx context.Context, vehicleID, accountID int64) (int, error)
	UpsertMaintenanceItems(ctx context.Context, vehicleID int64, items []provider.MaintenanceItem) error
	UpsertADSummary(ctx context.Context, vehicleID int64, ad provider.ADSummary) error
	UpsertMonthlyVehicleStats(ctx context.Context, vehicleID int64, rec MonthlyVehicleStatsRecord) error
	UpsertDailyADStats(ctx context.Context, vehicleID int64, records []DailyADRecord) error
	UpsertServiceReminders(ctx context.Context, vehicleID int64, items []provider.ServiceReminder) error
	UpsertEquityPackages(ctx context.Context, vehicleID int64, items []provider.EquityPackage) error
	UpsertVehicleDailyMetrics(ctx context.Context, vehicleID int64, rec VehicleDailyMetricsRecord) error
	UpsertSoftwareUpdate(ctx context.Context, vehicleID int64, version, releaseNotes string, detectedAt time.Time) error
	UpsertVehicleEvents(ctx context.Context, vehicleID *int64, source string, events []VehicleEventRecord) (int, error)
	UpsertParkingPhotoMeta(ctx context.Context, vehicleID int64, photos []provider.ParkingPhoto) (int, error)

	GetSyncCursor(ctx context.Context, vehicleID int64, stream string) (string, error)
	SetSyncCursor(ctx context.Context, vehicleID int64, stream, val string) error
	RecordSyncRun(ctx context.Context, run SyncRunRecord) error
	RecalculateEnrichment(ctx context.Context) (EnrichmentReport, error)
}

// PGRepo implements Store against PostgreSQL with AES-256-GCM encrypted vault fields.
type PGRepo struct {
	pool       *pgxpool.Pool
	kr         *vault.KeyRing
	geocoderMu sync.RWMutex
	geocoder   *geo.NominatimClient
}

var _ Store = (*PGRepo)(nil)

// NewPGRepo constructs a PostgreSQL repository using kr for vault credential encryption.
func NewPGRepo(pool *pgxpool.Pool, kr *vault.KeyRing) *PGRepo {
	return &PGRepo{pool: pool, kr: kr}
}

// SetGeocoder installs or clears the optional OSM Nominatim reverse geocoder.
func (r *PGRepo) SetGeocoder(g *geo.NominatimClient) {
	r.geocoderMu.Lock()
	r.geocoder = g
	r.geocoderMu.Unlock()
}

func (r *PGRepo) getGeocoder() *geo.NominatimClient {
	r.geocoderMu.RLock()
	defer r.geocoderMu.RUnlock()
	return r.geocoder
}

func credAAD(accountID int64, field string) []byte {
	return []byte(fmt.Sprintf("account:%d:%s", accountID, field))
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func maskVIN(vin string) string {
	if len(vin) <= 6 {
		return ""
	}
	return vin[:3] + "********" + vin[len(vin)-4:]
}

func (r *PGRepo) upsertCredTx(ctx context.Context, tx pgx.Tx, accountID int64, field, value string) error {
	if value == "" {
		return nil
	}
	if r.kr == nil {
		return vault.ErrNoKeys
	}
	env, err := r.kr.Encrypt([]byte(value), credAAD(accountID, field))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO vault.account_credentials (account_id, field_name, key_id, alg, nonce, ciphertext, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, now())
		ON CONFLICT (account_id, field_name) DO UPDATE SET
			key_id = EXCLUDED.key_id,
			alg = EXCLUDED.alg,
			nonce = EXCLUDED.nonce,
			ciphertext = EXCLUDED.ciphertext,
			updated_at = now()`,
		accountID, field, env.KeyID, env.Alg, env.Nonce, env.Ciphertext,
	)
	return err
}

// UpsertAccountWithCredentials creates or updates an account (matched by xiaomi_user_ref)
// and atomically stores its encrypted credentials and optional session.
func (r *PGRepo) UpsertAccountWithCredentials(ctx context.Context, acct AccountRecord, creds provider.AccountCredentials, sess *provider.ServiceSession) (int64, error) {
	if creds.UserID == "" || creds.PassToken == "" || creds.DeviceID == "" {
		return 0, fmt.Errorf("storage: userId, passToken, and deviceId are required")
	}
	if acct.LoginMode != "shared" && acct.LoginMode != "master" {
		acct.LoginMode = "shared"
	}
	if acct.Label == "" {
		acct.Label = "Xiaomi EV"
	}
	userRef := sha256HexString(creds.UserID)

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var accountID int64
	err = tx.QueryRow(ctx, `SELECT id FROM vault.accounts WHERE xiaomi_user_ref = $1 LIMIT 1`, userRef).Scan(&accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `
			INSERT INTO vault.accounts (label, login_mode, device_id, xiaomi_user_ref, status, last_renewed_at, updated_at)
			VALUES ($1, $2, $3, $4, 'active', now(), now())
			RETURNING id`,
			acct.Label, acct.LoginMode, creds.DeviceID, userRef,
		).Scan(&accountID)
	} else if err == nil {
		_, err = tx.Exec(ctx, `
			UPDATE vault.accounts
			SET label = $2, login_mode = $3, device_id = $4, status = 'active', last_error_code = NULL, last_renewed_at = now(), updated_at = now()
			WHERE id = $1`,
			accountID, acct.Label, acct.LoginMode, creds.DeviceID,
		)
	}
	if err != nil {
		return 0, err
	}

	fields := map[string]string{
		"pass_token":     creds.PassToken,
		"xiaomi_user_id": creds.UserID,
		"c_user_id":      creds.ExpectedCUserID,
		"mobile_id":      creds.MobileID,
		"device_profile": creds.DeviceProfile,
	}
	if sess != nil {
		if sess.ServiceToken != "" {
			fields["service_token"] = sess.ServiceToken
		}
		if sess.CUserID != "" {
			fields["c_user_id"] = sess.CUserID
		}
		if sess.MobileID != "" {
			fields["mobile_id"] = sess.MobileID
		}
		if sess.DeviceProfile != "" && fields["device_profile"] == "" {
			fields["device_profile"] = sess.DeviceProfile
		}
		if sess.Ssecurity != "" {
			fields["ssecurity"] = sess.Ssecurity
		}
		if sess.PH != "" {
			fields["ph"] = sess.PH
		}
		if sess.SLH != "" {
			fields["slh"] = sess.SLH
		}
	}
	for k, v := range fields {
		if err := r.upsertCredTx(ctx, tx, accountID, k, v); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return accountID, nil
}

// ListActiveAccounts returns all accounts with status='active'.
func (r *PGRepo) ListActiveAccounts(ctx context.Context) ([]AccountRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, label, login_mode, device_id, status, COALESCE(last_error_code, '')
		FROM vault.accounts
		WHERE status = 'active'
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccountRecord
	for rows.Next() {
		var a AccountRecord
		if err := rows.Scan(&a.ID, &a.Label, &a.LoginMode, &a.DeviceID, &a.Status, &a.LastErrorCode); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// LoadAccountAuth decrypts stored credentials and cached session for accountID.
func (r *PGRepo) LoadAccountAuth(ctx context.Context, accountID int64) (provider.AccountCredentials, provider.ServiceSession, error) {
	if r.kr == nil {
		return provider.AccountCredentials{}, provider.ServiceSession{}, vault.ErrNoKeys
	}
	var deviceID string
	if err := r.pool.QueryRow(ctx, `SELECT device_id FROM vault.accounts WHERE id = $1`, accountID).Scan(&deviceID); err != nil {
		return provider.AccountCredentials{}, provider.ServiceSession{}, err
	}

	rows, err := r.pool.Query(ctx, `
		SELECT field_name, key_id, alg, nonce, ciphertext
		FROM vault.account_credentials
		WHERE account_id = $1`, accountID)
	if err != nil {
		return provider.AccountCredentials{}, provider.ServiceSession{}, err
	}
	defer rows.Close()

	vals := make(map[string]string)
	for rows.Next() {
		var field string
		var env vault.Envelope
		if err := rows.Scan(&field, &env.KeyID, &env.Alg, &env.Nonce, &env.Ciphertext); err != nil {
			return provider.AccountCredentials{}, provider.ServiceSession{}, err
		}
		plain, err := r.kr.Decrypt(env, credAAD(accountID, field))
		if err != nil {
			return provider.AccountCredentials{}, provider.ServiceSession{}, fmt.Errorf("storage: decrypt %s: %w", field, err)
		}
		vals[field] = string(plain)
		for i := range plain {
			plain[i] = 0
		}
	}
	if err := rows.Err(); err != nil {
		return provider.AccountCredentials{}, provider.ServiceSession{}, err
	}

	creds := provider.AccountCredentials{
		PassToken:       vals["pass_token"],
		UserID:          vals["xiaomi_user_id"],
		DeviceID:        deviceID,
		MobileID:        vals["mobile_id"],
		DeviceProfile:   vals["device_profile"],
		ExpectedCUserID: vals["c_user_id"],
	}
	sess := provider.ServiceSession{
		ServiceToken:  vals["service_token"],
		CUserID:       vals["c_user_id"],
		MobileID:      vals["mobile_id"],
		DeviceProfile: vals["device_profile"],
		Ssecurity:     vals["ssecurity"],
		PH:            vals["ph"],
		SLH:           vals["slh"],
	}
	return creds, sess, nil
}

// SaveAccountSession atomically persists renewed encrypted session tokens.
func (r *PGRepo) SaveAccountSession(ctx context.Context, accountID int64, sess provider.ServiceSession) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for field, val := range map[string]string{
		"service_token":  sess.ServiceToken,
		"c_user_id":      sess.CUserID,
		"mobile_id":      sess.MobileID,
		"device_profile": sess.DeviceProfile,
		"ssecurity":      sess.Ssecurity,
		"ph":             sess.PH,
		"slh":            sess.SLH,
	} {
		if err := r.upsertCredTx(ctx, tx, accountID, field, val); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE vault.accounts
		SET status = 'active', last_error_code = NULL, last_renewed_at = now(), updated_at = now()
		WHERE id = $1`, accountID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MarkAccountStatus updates account status and non-secret error code.
func (r *PGRepo) MarkAccountStatus(ctx context.Context, accountID int64, status, errCode string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE vault.accounts
		SET status = $2, last_error_code = NULLIF($3, ''), updated_at = now()
		WHERE id = $1`, accountID, status, errCode)
	return err
}

// UpsertVehicle registers or updates a vehicle discovered from getUserCarListV3.
func (r *PGRepo) UpsertVehicle(ctx context.Context, accountID int64, v provider.Vehicle) (int64, error) {
	src := v.OwnershipSource
	if src != "own" && src != "authorized" {
		src = "unknown"
	}
	var id int64
	err := r.pool.QueryRow(ctx, `
		INSERT INTO core.vehicles (account_id, vid, display_name, model, plate, vin_masked, ota_version, ownership_source, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
		ON CONFLICT (vid) DO UPDATE SET
			account_id = EXCLUDED.account_id,
			display_name = EXCLUDED.display_name,
			model = EXCLUDED.model,
			plate = EXCLUDED.plate,
			vin_masked = CASE WHEN EXCLUDED.vin_masked <> '' THEN EXCLUDED.vin_masked ELSE core.vehicles.vin_masked END,
			ota_version = CASE WHEN EXCLUDED.ota_version <> '' THEN EXCLUDED.ota_version ELSE core.vehicles.ota_version END,
			ownership_source = EXCLUDED.ownership_source,
			updated_at = now()
		RETURNING id`,
		accountID, v.VID, v.Name, v.Model, v.Plate, maskVIN(v.VIN), v.OTAVersion, src,
	).Scan(&id)
	return id, err
}

// ListEnabledVehicles returns all enabled vehicles belonging to accountID.
func (r *PGRepo) ListEnabledVehicles(ctx context.Context, accountID int64) ([]VehicleRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, COALESCE(account_id, 0), vid, display_name, model, plate, ota_version, collector_state, vehicle_activity, enabled
		FROM core.vehicles
		WHERE account_id = $1 AND enabled = TRUE
		ORDER BY id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VehicleRecord
	for rows.Next() {
		var v VehicleRecord
		if err := rows.Scan(&v.ID, &v.AccountID, &v.VID, &v.DisplayName, &v.Model, &v.Plate, &v.OTAVersion, &v.CollectorState, &v.VehicleActivity, &v.Enabled); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// UpdateVehicleState persists the current FSM collector_state and vehicle_activity.
func (r *PGRepo) UpdateVehicleState(ctx context.Context, vehicleID int64, collectorState, vehicleActivity string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE core.vehicles
		SET collector_state = $2, vehicle_activity = $3, updated_at = now()
		WHERE id = $1`, vehicleID, collectorState, vehicleActivity)
	return err
}

// InsertTelemetrySample writes one normalized telemetry snapshot.
func (r *PGRepo) InsertTelemetrySample(ctx context.Context, vehicleID int64, snap provider.TelemetrySnapshot) error {
	source := snap.Source
	if source == "" {
		source = "telemetry"
	}
	quality := snap.Quality
	if quality == "" {
		quality = "live"
	}
	extra := map[string]interface{}{}
	if len(snap.RawTimestamps) > 0 {
		extra["raw_timestamps"] = snap.RawTimestamps
	}
	extraJSON, _ := json.Marshal(extra)

	_, err := r.pool.Exec(ctx, `
		INSERT INTO core.telemetry_samples (
			vehicle_id, source, quality, observed_at, received_at,
			soc_percent, range_km, standard_range_km, odometer_km, speed_kmh, gear,
			locked, ac_on, inside_temp_c, outside_temp_c, target_temp_c,
			tire_fl_bar, tire_fr_bar, tire_rl_bar, tire_rr_bar,
			window_fl_pct, window_fr_pct, window_rl_pct, window_rr_pct,
			trunk_state, remote_boot_active, sentry_mode_on, parking_spot,
			raw_lat, raw_lon, raw_coord_type, wgs84_lat, wgs84_lon, raw_extra
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10, NULLIF($11, ''),
			$12, $13, $14, $15, $16,
			$17, $18, $19, $20,
			$21, $22, $23, $24,
			$25, $26, $27, NULLIF($28, ''),
			$29, $30, $31, $32, $33, $34
		)`,
		vehicleID, source, quality, snap.ObservedAt, snap.ReceivedAt,
		snap.SOCPercent, snap.RangeKM, snap.StandardRangeKM, snap.OdometerKM, snap.SpeedKMH, snap.Gear,
		snap.Locked, snap.ACOn, snap.InsideTempC, snap.OutsideTempC, snap.TargetTempC,
		snap.TireFLBar, snap.TireFRBar, snap.TireRLBar, snap.TireRRBar,
		snap.WindowFLPct, snap.WindowFRPct, snap.WindowRLPct, snap.WindowRRPct,
		snap.TrunkState, snap.RemoteBootActive, snap.SentryModeOn, snap.ParkingSpot,
		snap.RawLat, snap.RawLon, snap.RawCoordType, snap.WGS84Lat, snap.WGS84Lon, extraJSON,
	)
	return err
}

// TransitionStateInterval closes the open state interval if the state/activity changed and opens a new one.
func (r *PGRepo) TransitionStateInterval(ctx context.Context, vehicleID int64, newState, newActivity string, at time.Time, snap *provider.TelemetrySnapshot, reason string) error {
	var curID int64
	var curState, curActivity string
	err := r.pool.QueryRow(ctx, `
		SELECT id, collector_state, vehicle_activity
		FROM core.vehicle_state_intervals
		WHERE vehicle_id = $1 AND ended_at IS NULL
		ORDER BY started_at DESC
		LIMIT 1`, vehicleID).Scan(&curID, &curState, &curActivity)

	var soc, rng, odo *float64
	if snap != nil {
		soc, rng, odo = snap.SOCPercent, snap.RangeKM, snap.OdometerKM
	}

	if err == nil && curState == newState && curActivity == newActivity {
		_, err = r.pool.Exec(ctx, `
			UPDATE core.vehicle_state_intervals
			SET end_soc = COALESCE($2, end_soc), end_range_km = COALESCE($3, end_range_km), end_odometer = COALESCE($4, end_odometer)
			WHERE id = $1`, curID, soc, rng, odo)
		return err
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if curID > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE core.vehicle_state_intervals
			SET ended_at = $2, end_soc = COALESCE($3, end_soc), end_range_km = COALESCE($4, end_range_km), end_odometer = COALESCE($5, end_odometer)
			WHERE id = $1`, curID, at, soc, rng, odo); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO core.vehicle_state_intervals (vehicle_id, collector_state, vehicle_activity, started_at, start_soc, start_range_km, start_odometer, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		vehicleID, newState, newActivity, at, soc, rng, odo, reason); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RecordParkingObservation maintains an open parking session while parked, splits
// the session if charging occurred in between, and accumulates sentry_active_sec.
func (r *PGRepo) RecordParkingObservation(ctx context.Context, vehicleID int64, parked bool, snap provider.TelemetrySnapshot, dtSec int) error {
	if dtSec < 0 {
		dtSec = 0
	}
	var openID int64
	var startedAt time.Time
	var prevEndSOC *float64
	err := r.pool.QueryRow(ctx, `
		SELECT id, started_at, end_soc
		FROM core.parking_sessions
		WHERE vehicle_id = $1 AND ended_at IS NULL
		ORDER BY started_at DESC
		LIMIT 1`, vehicleID).Scan(&openID, &startedAt, &prevEndSOC)

	if !parked {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		dur := int(snap.ObservedAt.Sub(startedAt).Seconds())
		if dur < 0 {
			dur = 0
		}
		_, err = r.pool.Exec(ctx, `
			UPDATE core.parking_sessions
			SET ended_at = $2, duration_sec = $3, end_soc = COALESCE($4, end_soc), end_range_km = COALESCE($5, end_range_km)
			WHERE id = $1`, openID, snap.ObservedAt, dur, snap.SOCPercent, snap.RangeKM)
		return err
	}

	sentryAdd := 0
	if snap.SentryModeOn != nil && *snap.SentryModeOn {
		sentryAdd = dtSec
	}
	openNew := func() error {
		var gid *int64
		if snap.WGS84Lat != nil && snap.WGS84Lon != nil {
			if fences, ferr := r.ListGeofences(ctx); ferr == nil {
				gid = matchGeofenceID(*snap.WGS84Lat, *snap.WGS84Lon, fences)
			}
		}
		_, ierr := r.pool.Exec(ctx, `
			INSERT INTO core.parking_sessions (
				vehicle_id, started_at, start_soc, end_soc, start_range_km, end_range_km,
				parking_spot, wgs84_lat, wgs84_lon, geofence_id, sentry_active_sec, source
			) VALUES ($1, $2, $3, $3, $4, $4, NULLIF($5, ''), $6, $7, $8, $9, 'telemetry')`,
			vehicleID, snap.ObservedAt, snap.SOCPercent, snap.RangeKM, snap.ParkingSpot, snap.WGS84Lat, snap.WGS84Lon, gid, sentryAdd)
		return ierr
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return openNew()
	}
	if err != nil {
		return err
	}

	// Split the open parking session if a charging session overlapped or SOC jumped upward.
	var chargeStart *time.Time
	_ = r.pool.QueryRow(ctx, `
		SELECT MIN(started_at)
		FROM core.charging_sessions
		WHERE vehicle_id = $1
		  AND started_at > $2
		  AND started_at < $3`, vehicleID, startedAt, snap.ObservedAt).Scan(&chargeStart)
	socJumped := snap.SOCPercent != nil && prevEndSOC != nil && *snap.SOCPercent > *prevEndSOC+1.5
	if chargeStart != nil || socJumped {
		closeAt := snap.ObservedAt
		if chargeStart != nil && !chargeStart.Before(startedAt) {
			closeAt = *chargeStart
		}
		cdur := int(closeAt.Sub(startedAt).Seconds())
		if cdur < 0 {
			cdur = 0
		}
		_, _ = r.pool.Exec(ctx, `
			UPDATE core.parking_sessions
			SET ended_at = $2, duration_sec = $3
			WHERE id = $1`, openID, closeAt, cdur)
		return openNew()
	}

	dur := int(snap.ObservedAt.Sub(startedAt).Seconds())
	if dur < 0 {
		dur = 0
	}
	_, err = r.pool.Exec(ctx, `
		UPDATE core.parking_sessions
		SET duration_sec = $2,
			end_soc = COALESCE($3, end_soc),
			end_range_km = COALESCE($4, end_range_km),
			parking_spot = COALESCE(NULLIF($5, ''), parking_spot),
			sentry_active_sec = sentry_active_sec + $6
		WHERE id = $1`, openID, dur, snap.SOCPercent, snap.RangeKM, snap.ParkingSpot, sentryAdd)
	return err
}

// RecordChargingObservation maintains an open live telemetry charging session
// and appends high-resolution power/voltage/current samples to core.charging_samples.
func (r *PGRepo) RecordChargingObservation(ctx context.Context, vehicleID int64, charging bool, snap provider.TelemetrySnapshot) error {
	var openID int64
	var startedAt time.Time
	err := r.pool.QueryRow(ctx, `
		SELECT id, started_at
		FROM core.charging_sessions
		WHERE vehicle_id = $1 AND source = 'telemetry' AND ended_at IS NULL
		ORDER BY started_at DESC
		LIMIT 1`, vehicleID).Scan(&openID, &startedAt)

	if !charging {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		dur := int(snap.ObservedAt.Sub(startedAt).Seconds())
		if dur < 0 {
			dur = 0
		}
		_, err = r.pool.Exec(ctx, `
			UPDATE core.charging_sessions
			SET ended_at = $2, duration_sec = $3,
			    end_soc = COALESCE($4, end_soc),
			    end_range_km = COALESCE($5, end_range_km)
			WHERE id = $1`, openID, snap.ObservedAt, dur, snap.SOCPercent, snap.RangeKM)
		return err
	}

	if errors.Is(err, pgx.ErrNoRows) {
		var gid *int64
		if snap.WGS84Lat != nil && snap.WGS84Lon != nil {
			if fences, ferr := r.ListGeofences(ctx); ferr == nil {
				gid = matchGeofenceID(*snap.WGS84Lat, *snap.WGS84Lon, fences)
			}
		}
		err = r.pool.QueryRow(ctx, `
			INSERT INTO core.charging_sessions (
				vehicle_id, source, quality, started_at, start_soc, end_soc,
				start_range_km, end_range_km, max_power_kw, geofence_id,
				wgs84_lat, wgs84_lon, observed_at, received_at
			) VALUES ($1, 'telemetry', 'live', $2, $3, $3, $4, $4, $5, $6, $7, $8, $2, $9)
			RETURNING id`,
			vehicleID, snap.ObservedAt, snap.SOCPercent, snap.RangeKM, snap.ChargingPowerKW,
			gid, snap.WGS84Lat, snap.WGS84Lon, snap.ReceivedAt).Scan(&openID)
		if err != nil {
			return err
		}
		startedAt = snap.ObservedAt
	} else if err != nil {
		return err
	} else {
		dur := int(snap.ObservedAt.Sub(startedAt).Seconds())
		if dur < 0 {
			dur = 0
		}
		if _, err = r.pool.Exec(ctx, `
			UPDATE core.charging_sessions
			SET duration_sec = $2,
			    end_soc = COALESCE($3, end_soc),
			    end_range_km = COALESCE($4, end_range_km),
			    max_power_kw = GREATEST(COALESCE(max_power_kw, 0), COALESCE($5, 0))
			WHERE id = $1`, openID, dur, snap.SOCPercent, snap.RangeKM, snap.ChargingPowerKW); err != nil {
			return err
		}
	}

	_, err = r.pool.Exec(ctx, `
		INSERT INTO core.charging_samples (
			session_id, vehicle_id, observed_at, soc_percent, range_km,
			power_kw, voltage_v, current_a, temp_c, source
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'telemetry')`,
		openID, vehicleID, snap.ObservedAt, snap.SOCPercent, snap.RangeKM,
		snap.ChargingPowerKW, snap.ChargingVoltageV, snap.ChargingCurrentA, snap.OutsideTempC)
	return err
}

// UpsertVehicleConfigs persists hardware configuration dictionary entries into core.vehicle_capabilities.
func (r *PGRepo) UpsertVehicleConfigs(ctx context.Context, vehicleID int64, items []provider.VehicleConfigItem) error {
	for _, it := range items {
		capKey := fmt.Sprintf("cfg_%03d", it.Number)
		meta, _ := json.Marshal(map[string]interface{}{
			"number":       it.Number,
			"value":        it.Value,
			"desc":         it.Desc,
			"chinese_desc": it.ChineseDesc,
		})
		if _, err := r.pool.Exec(ctx, `
			INSERT INTO core.vehicle_capabilities (vehicle_id, capability, supported, metadata, verified_at)
			VALUES ($1, $2, TRUE, $3, now())
			ON CONFLICT (vehicle_id, capability) DO UPDATE SET
				metadata = EXCLUDED.metadata,
				verified_at = now()`, vehicleID, capKey, meta); err != nil {
			return err
		}
	}
	return nil
}

// extractTripEnergyBreakdown maps Xiaomi's named energy breakdown items into
// explicit driving / temp_ctrl / device / other percentage pointers.
func extractTripEnergyBreakdown(items []provider.TripScoreItem) (driving, tempCtrl, device, other *float64) {
	for _, it := range items {
		label := strings.ToLower(strings.TrimSpace(it.Item))
		val := it.Score
		switch label {
		case "驱动", "driving", "drive":
			driving = &val
		case "温控", "空调", "climate", "temp", "hvac":
			tempCtrl = &val
		case "设备", "device", "devices":
			device = &val
		case "其他", "other":
			other = &val
		}
	}
	return driving, tempCtrl, device, other
}

// UpsertTrip idempotently saves an official cloud trip record and optional detail.
func (r *PGRepo) UpsertTrip(ctx context.Context, vehicleID int64, trip provider.TripRecord, detail *provider.TripDetail) (int64, bool, error) {
	var existingID int64
	var hasDetail bool
	err := r.pool.QueryRow(ctx, `SELECT id, (avg_speed_kmh IS NOT NULL AND energy_breakdown IS NOT NULL) FROM core.trips WHERE vehicle_id = $1 AND external_id = $2`, vehicleID, trip.ExternalID).Scan(&existingID, &hasDetail)
	isNew := errors.Is(err, pgx.ErrNoRows)

	var avgSpd, maxSpd, energyUsed, avgCons, adKM *float64
	var idleEnergy, drivingPct, tempCtrlPct, devicePct, otherPct *float64
	var drivingScoresJSON, energyBreakdownJSON []byte
	var sProv, sCity, sCode, sDist, eProv, eCity, eCode, eDist string
	sAddr := trip.StartLocation
	eAddr := trip.EndLocation
	quality := "official"
	if detail != nil {
		if detail.StartLocation != "" {
			sAddr = detail.StartLocation
		}
		if detail.EndLocation != "" {
			eAddr = detail.EndLocation
		}
		avgSpd = detail.AvgSpeedKMH
		maxSpd = detail.MaxSpeedKMH
		energyUsed = detail.TotalPowerKWh
		avgCons = detail.EnergyConsumptionKWhPer100KM
		idleEnergy = detail.IdlePowerKWh
		drivingPct, tempCtrlPct, devicePct, otherPct = extractTripEnergyBreakdown(detail.EnergyBreakdown)
		if len(detail.DrivingScores) == 0 {
			drivingScoresJSON = []byte("[]")
		} else if b, merr := json.Marshal(detail.DrivingScores); merr == nil {
			drivingScoresJSON = b
		} else {
			drivingScoresJSON = []byte("[]")
		}
		if len(detail.EnergyBreakdown) == 0 {
			energyBreakdownJSON = []byte("[]")
		} else if b, merr := json.Marshal(detail.EnergyBreakdown); merr == nil {
			energyBreakdownJSON = b
		} else {
			energyBreakdownJSON = []byte("[]")
		}
		if detail.NOAMileageKM != nil || detail.LCCMileageKM != nil {
			var sum float64
			if detail.NOAMileageKM != nil {
				sum += *detail.NOAMileageKM
			}
			if detail.LCCMileageKM != nil {
				sum += *detail.LCCMileageKM
			}
			adKM = &sum
		}
		var sLat, sLon, eLat, eLon float64
		if detail.StartLat != nil && detail.StartLon != nil {
			sLat, sLon = *detail.StartLat, *detail.StartLon
			if (detail.GPSType == 0 || detail.GPSType == 2) && !geo.OutOfChina(sLat, sLon) {
				sLat, sLon = geo.GCJ02ToWGS84(sLat, sLon)
			}
		}
		if adm, ok := geo.MatchAdminDivision(sLat, sLon, sAddr); ok {
			sProv, sCity, sCode = adm.Province, adm.City, adm.Adcode
		}
		if dist, ok := geo.MatchAdminDistrict(sLat, sLon, sCity); ok {
			sDist = dist.District
			if sProv == "" {
				sProv = dist.Province
			}
			if sCity == "" {
				sCity = dist.City
			}
			if dist.Adcode != "" {
				sCode = dist.Adcode
			}
		} else if dist, ok := geo.MatchAdminDistrictByText(sAddr, sCity); ok {
			sDist = dist.District
			if sProv == "" {
				sProv = dist.Province
			}
			if sCity == "" {
				sCity = dist.City
			}
			if sCode == "" && dist.Adcode != "" {
				sCode = dist.Adcode
			}
		}
		if detail.EndLat != nil && detail.EndLon != nil {
			eLat, eLon = *detail.EndLat, *detail.EndLon
			if (detail.GPSType == 0 || detail.GPSType == 2) && !geo.OutOfChina(eLat, eLon) {
				eLat, eLon = geo.GCJ02ToWGS84(eLat, eLon)
			}
		}
		if adm, ok := geo.MatchAdminDivision(eLat, eLon, eAddr); ok {
			eProv, eCity, eCode = adm.Province, adm.City, adm.Adcode
		}
		if dist, ok := geo.MatchAdminDistrict(eLat, eLon, eCity); ok {
			eDist = dist.District
			if eProv == "" {
				eProv = dist.Province
			}
			if eCity == "" {
				eCity = dist.City
			}
			if dist.Adcode != "" {
				eCode = dist.Adcode
			}
		} else if dist, ok := geo.MatchAdminDistrictByText(eAddr, eCity); ok {
			eDist = dist.District
			if eProv == "" {
				eProv = dist.Province
			}
			if eCity == "" {
				eCity = dist.City
			}
			if eCode == "" && dist.Adcode != "" {
				eCode = dist.Adcode
			}
		}
		quality = "reconciled"
	} else {
		if adm, ok := geo.MatchAdminDivision(0, 0, sAddr); ok {
			sProv, sCity, sCode = adm.Province, adm.City, adm.Adcode
		}
		if dist, ok := geo.MatchAdminDistrictByText(sAddr, sCity); ok {
			sDist = dist.District
			if sProv == "" {
				sProv = dist.Province
			}
			if sCity == "" {
				sCity = dist.City
			}
			if sCode == "" && dist.Adcode != "" {
				sCode = dist.Adcode
			}
		}
		if adm, ok := geo.MatchAdminDivision(0, 0, eAddr); ok {
			eProv, eCity, eCode = adm.Province, adm.City, adm.Adcode
		}
		if dist, ok := geo.MatchAdminDistrictByText(eAddr, eCity); ok {
			eDist = dist.District
			if eProv == "" {
				eProv = dist.Province
			}
			if eCity == "" {
				eCity = dist.City
			}
			if eCode == "" && dist.Adcode != "" {
				eCode = dist.Adcode
			}
		}
	}

	var id int64
	err = r.pool.QueryRow(ctx, `
		INSERT INTO core.trips (
			vehicle_id, source, external_id, quality, started_at, ended_at,
			duration_sec, distance_km, energy_used_kwh, avg_consumption, avg_speed_kmh, max_speed_kmh, assisted_drive_km,
			start_province, start_city, start_adcode, start_district, start_address, end_province, end_city, end_adcode, end_district, end_address,
			idle_energy_kwh, driving_energy_pct, temp_ctrl_energy_pct, device_energy_pct, other_energy_pct,
			driving_scores, energy_breakdown,
			observed_at, received_at, reconciled_at
		) VALUES (
			$1, 'cloud_history', $2, $3, $4, $5,
			$6, $7, $8, $9, $10, $11, $12,
			NULLIF($13, ''), NULLIF($14, ''), NULLIF($15, ''), NULLIF($16, ''), NULLIF($17, ''), NULLIF($18, ''), NULLIF($19, ''), NULLIF($20, ''), NULLIF($21, ''), NULLIF($22, ''),
			$23, $24, $25, $26, $27,
			$28, $29,
			$4, now(), now()
		)
		ON CONFLICT (vehicle_id, external_id) WHERE external_id IS NOT NULL DO UPDATE SET
			quality = CASE WHEN EXCLUDED.avg_speed_kmh IS NOT NULL THEN 'reconciled' ELSE core.trips.quality END,
			ended_at = COALESCE(EXCLUDED.ended_at, core.trips.ended_at),
			duration_sec = COALESCE(NULLIF(EXCLUDED.duration_sec, 0), core.trips.duration_sec),
			distance_km = COALESCE(NULLIF(EXCLUDED.distance_km, 0), core.trips.distance_km),
			energy_used_kwh = COALESCE(EXCLUDED.energy_used_kwh, core.trips.energy_used_kwh),
			avg_consumption = COALESCE(EXCLUDED.avg_consumption, core.trips.avg_consumption),
			avg_speed_kmh = COALESCE(EXCLUDED.avg_speed_kmh, core.trips.avg_speed_kmh),
			max_speed_kmh = COALESCE(EXCLUDED.max_speed_kmh, core.trips.max_speed_kmh),
			assisted_drive_km = COALESCE(EXCLUDED.assisted_drive_km, core.trips.assisted_drive_km),
			start_province = COALESCE(NULLIF(EXCLUDED.start_province, ''), core.trips.start_province),
			start_city = COALESCE(NULLIF(EXCLUDED.start_city, ''), core.trips.start_city),
			start_adcode = COALESCE(NULLIF(EXCLUDED.start_adcode, ''), core.trips.start_adcode),
			start_district = COALESCE(NULLIF(core.trips.start_district, ''), NULLIF(EXCLUDED.start_district, '')),
			start_address = COALESCE(NULLIF(core.trips.start_address, ''), NULLIF(EXCLUDED.start_address, '')),
			end_province = COALESCE(NULLIF(EXCLUDED.end_province, ''), core.trips.end_province),
			end_city = COALESCE(NULLIF(EXCLUDED.end_city, ''), core.trips.end_city),
			end_adcode = COALESCE(NULLIF(EXCLUDED.end_adcode, ''), core.trips.end_adcode),
			end_district = COALESCE(NULLIF(core.trips.end_district, ''), NULLIF(EXCLUDED.end_district, '')),
			end_address = COALESCE(NULLIF(core.trips.end_address, ''), NULLIF(EXCLUDED.end_address, '')),
			idle_energy_kwh = COALESCE(EXCLUDED.idle_energy_kwh, core.trips.idle_energy_kwh),
			driving_energy_pct = COALESCE(EXCLUDED.driving_energy_pct, core.trips.driving_energy_pct),
			temp_ctrl_energy_pct = COALESCE(EXCLUDED.temp_ctrl_energy_pct, core.trips.temp_ctrl_energy_pct),
			device_energy_pct = COALESCE(EXCLUDED.device_energy_pct, core.trips.device_energy_pct),
			other_energy_pct = COALESCE(EXCLUDED.other_energy_pct, core.trips.other_energy_pct),
			driving_scores = COALESCE(EXCLUDED.driving_scores, core.trips.driving_scores),
			energy_breakdown = COALESCE(EXCLUDED.energy_breakdown, core.trips.energy_breakdown),
			reconciled_at = now()
		RETURNING id`,
		vehicleID, trip.ExternalID, quality, trip.StartedAt, trip.EndedAt,
		int(trip.DurationSec), trip.DistanceKM, energyUsed, avgCons, avgSpd, maxSpd, adKM,
		sProv, sCity, sCode, sDist, sAddr, eProv, eCity, eCode, eDist, eAddr,
		idleEnergy, drivingPct, tempCtrlPct, devicePct, otherPct,
		drivingScoresJSON, energyBreakdownJSON,
	).Scan(&id)
	needsDetail := isNew || (!hasDetail && detail == nil)
	return id, needsDetail, err
}

// ReplaceTripPositions inserts cloud GPS track points idempotently when none exist for tripID.
func (r *PGRepo) ReplaceTripPositions(ctx context.Context, tripID, vehicleID int64, pts []provider.TripTrackPoint) error {
	if len(pts) == 0 {
		return nil
	}
	var count int
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM core.trip_positions WHERE trip_id = $1`, tripID).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, p := range pts {
		if _, err := tx.Exec(ctx, `
			INSERT INTO core.trip_positions (trip_id, vehicle_id, observed_at, wgs84_lat, wgs84_lon, source)
			VALUES ($1, $2, $3, $4, $5, 'cloud_history')`,
			tripID, vehicleID, p.Timestamp, p.WGS84Lat, p.WGS84Lon); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// UpsertChargeSession idempotently saves an official vehicle charge record.
func (r *PGRepo) UpsertChargeSession(ctx context.Context, vehicleID int64, ch provider.ChargeRecord) (int64, error) {
	endedAt := ch.StartedAt.Add(time.Duration(ch.DurationSec) * time.Second)
	added := ch.BatteryEnergyKWh
	if added <= 0 {
		added = ch.EnergyInputKWh
	}
	var id int64
	err := r.pool.QueryRow(ctx, `
		INSERT INTO core.charging_sessions (
			vehicle_id, source, external_id, quality, started_at, ended_at,
			duration_sec, energy_added_kwh, energy_source_priority, charge_type, energy_input_kwh, observed_at, received_at
		) VALUES ($1, 'cloud_history', $2, 'official', $3, $4, $5, $6, 'vehicle_counter', $7, NULLIF($8, 0), $3, now())
		ON CONFLICT (vehicle_id, external_id) WHERE external_id IS NOT NULL DO UPDATE SET
			ended_at = EXCLUDED.ended_at,
			duration_sec = EXCLUDED.duration_sec,
			energy_added_kwh = EXCLUDED.energy_added_kwh,
			charge_type = CASE WHEN EXCLUDED.charge_type <> '' THEN EXCLUDED.charge_type ELSE core.charging_sessions.charge_type END,
			energy_input_kwh = COALESCE(EXCLUDED.energy_input_kwh, core.charging_sessions.energy_input_kwh)
		RETURNING id`,
		vehicleID, ch.ExternalID, ch.StartedAt, endedAt, int(ch.DurationSec), added, ch.ChargeType, ch.EnergyInputKWh,
	).Scan(&id)
	return id, err
}

// UpsertHomeCharger persists Xiaomi wallbox metadata and latest monthly/yearly totals.
func (r *PGRepo) UpsertHomeCharger(ctx context.Context, accountID int64, hc provider.HomeCharger, stats *provider.HomeChargerStats, boundVID string) (int64, error) {
	var monthKWh, yearKWh *float64
	if stats != nil {
		monthKWh, yearKWh = &stats.MonthKWh, &stats.YearKWh
	}
	var id int64
	err := r.pool.QueryRow(ctx, `
		INSERT INTO core.home_chargers (
			account_id, equipment_id, name, model, firmware_version,
			online_status, signal_level, clock_charge_status, month_kwh, year_kwh, bound_vid, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now())
		ON CONFLICT (equipment_id) DO UPDATE SET
			account_id = EXCLUDED.account_id,
			name = EXCLUDED.name,
			model = CASE WHEN EXCLUDED.model <> '' THEN EXCLUDED.model ELSE core.home_chargers.model END,
			firmware_version = CASE WHEN EXCLUDED.firmware_version <> '' THEN EXCLUDED.firmware_version ELSE core.home_chargers.firmware_version END,
			online_status = EXCLUDED.online_status,
			signal_level = EXCLUDED.signal_level,
			clock_charge_status = COALESCE(EXCLUDED.clock_charge_status, core.home_chargers.clock_charge_status),
			month_kwh = COALESCE(EXCLUDED.month_kwh, core.home_chargers.month_kwh),
			year_kwh = COALESCE(EXCLUDED.year_kwh, core.home_chargers.year_kwh),
			bound_vid = CASE WHEN EXCLUDED.bound_vid <> '' THEN EXCLUDED.bound_vid ELSE core.home_chargers.bound_vid END,
			updated_at = now()
		RETURNING id`,
		accountID, hc.EquipmentID, hc.Name, hc.Model, hc.FirmwareVersion,
		hc.OnlineStatus, hc.SignalLevel, hc.ClockChargeStatus, monthKWh, yearKWh, boundVID,
	).Scan(&id)
	return id, err
}

// UpsertHomeChargerSession idempotently records one wallbox metered charging session.
func (r *PGRepo) UpsertHomeChargerSession(ctx context.Context, chargerID int64, s provider.HomeChargerSession) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO core.home_charger_sessions (charger_id, trade_id, plug_start_at, plug_end_at, active_minutes, meter_energy_kwh, error_code)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (trade_id) DO UPDATE SET
			plug_end_at = EXCLUDED.plug_end_at,
			active_minutes = EXCLUDED.active_minutes,
			meter_energy_kwh = EXCLUDED.meter_energy_kwh,
			error_code = EXCLUDED.error_code`,
		chargerID, s.TradeID, s.PlugStartAt, s.PlugEndAt, s.ActiveMinutes, s.MeterEnergyKWh, s.ErrorCode)
	return err
}

// UpsertPublicChargeOrder idempotently records a public supercharging order.
func (r *PGRepo) UpsertPublicChargeOrder(ctx context.Context, accountID int64, o provider.PublicChargeOrder) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO core.public_charge_orders (account_id, order_id, station_name, created_at, energy_kwh, fee_rmb, order_status, completed, points_count, card_deduct_rmb)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (order_id) DO UPDATE SET
			energy_kwh = COALESCE(EXCLUDED.energy_kwh, core.public_charge_orders.energy_kwh),
			fee_rmb = EXCLUDED.fee_rmb,
			order_status = EXCLUDED.order_status,
			completed = EXCLUDED.completed,
			points_count = EXCLUDED.points_count,
			card_deduct_rmb = EXCLUDED.card_deduct_rmb`,
		accountID, o.OrderID, o.StationName, o.CreatedAt, o.EnergyKWh, o.FeeRMB, o.OrderStatus, o.Completed, o.PointsCount, o.CardDeductRMB)
	return err
}

// MergeTelemetryChargingSessions folds live `source='telemetry'` charging sessions
// into overlapping official `source='cloud_history'` sessions so power/voltage/current
// curves, SOC bounds, and peak power stay attached to the canonical record without duplicates.
func (r *PGRepo) MergeTelemetryChargingSessions(ctx context.Context, vehicleID int64) (int, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT t.id,
		       (SELECT c.id
		        FROM core.charging_sessions c
		        WHERE c.vehicle_id = t.vehicle_id
		          AND c.source = 'cloud_history'
		          AND t.started_at <= COALESCE(c.ended_at, c.started_at + GREATEST(COALESCE(c.duration_sec, 0), 0) * interval '1 second') + interval '15 minutes'
		          AND COALESCE(t.ended_at, t.started_at + GREATEST(COALESCE(t.duration_sec, 0), 0) * interval '1 second') >= c.started_at - interval '15 minutes'
		        ORDER BY ABS(EXTRACT(EPOCH FROM (c.started_at - t.started_at))) ASC, c.id ASC
		        LIMIT 1) AS cloud_id
		FROM core.charging_sessions t
		WHERE t.source = 'telemetry'
		  AND t.external_id IS NULL
		  AND ($1::bigint = 0 OR t.vehicle_id = $1::bigint)
		ORDER BY t.started_at ASC, t.id ASC`, vehicleID)
	if err != nil {
		return 0, err
	}
	type mergePair struct {
		telID   int64
		cloudID int64
	}
	var pairs []mergePair
	for rows.Next() {
		var telID int64
		var cloudID *int64
		if err := rows.Scan(&telID, &cloudID); err != nil {
			rows.Close()
			return 0, err
		}
		if cloudID != nil && *cloudID > 0 && *cloudID != telID {
			pairs = append(pairs, mergePair{telID: telID, cloudID: *cloudID})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	merged := 0
	for _, p := range pairs {
		tx, err := r.pool.Begin(ctx)
		if err != nil {
			return merged, err
		}
		if _, err := tx.Exec(ctx, `UPDATE core.charging_samples SET session_id = $2::bigint WHERE session_id = $1::bigint`, p.telID, p.cloudID); err != nil {
			_ = tx.Rollback(ctx)
			return merged, err
		}
		if _, err := tx.Exec(ctx, `UPDATE core.home_charger_sessions SET reconciled_charge_id = $2::bigint WHERE reconciled_charge_id = $1::bigint`, p.telID, p.cloudID); err != nil {
			_ = tx.Rollback(ctx)
			return merged, err
		}
		if _, err := tx.Exec(ctx, `UPDATE core.public_charge_orders SET reconciled_charge_id = $2::bigint WHERE reconciled_charge_id = $1::bigint`, p.telID, p.cloudID); err != nil {
			_ = tx.Rollback(ctx)
			return merged, err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE core.charging_sessions c
			SET start_soc        = COALESCE(c.start_soc, t.start_soc),
			    end_soc          = COALESCE(c.end_soc, t.end_soc),
			    start_range_km   = COALESCE(c.start_range_km, t.start_range_km),
			    end_range_km     = COALESCE(c.end_range_km, t.end_range_km),
			    max_power_kw     = NULLIF(GREATEST(COALESCE(c.max_power_kw, 0), COALESCE(t.max_power_kw, 0)), 0),
			    wgs84_lat        = COALESCE(c.wgs84_lat, t.wgs84_lat),
			    wgs84_lon        = COALESCE(c.wgs84_lon, t.wgs84_lon),
			    geofence_id      = COALESCE(c.geofence_id, t.geofence_id),
			    manual_cost      = COALESCE(c.manual_cost, t.manual_cost),
			    points_used      = c.points_used OR t.points_used,
			    energy_meter_kwh = COALESCE(c.energy_meter_kwh, t.energy_meter_kwh),
			    quality          = 'reconciled',
			    reconciled_at    = now()
			FROM core.charging_sessions t
			WHERE c.id = $2::bigint AND t.id = $1::bigint`, p.telID, p.cloudID)
		if err != nil {
			_ = tx.Rollback(ctx)
			return merged, err
		}
		if tag.RowsAffected() == 0 {
			_ = tx.Rollback(ctx)
			continue
		}
		if _, err := tx.Exec(ctx, `DELETE FROM core.charging_sessions WHERE id = $1::bigint`, p.telID); err != nil {
			_ = tx.Rollback(ctx)
			return merged, err
		}
		if err := tx.Commit(ctx); err != nil {
			return merged, err
		}
		merged++
	}
	if merged > 0 {
		slog.Info("charging_sessions_merged", "module", "storage", "vehicle_id", vehicleID, "merged", merged)
	}
	return merged, nil
}

// ReconcileChargingLedger promotes charging_sessions energy/cost priority using
// authoritative wallbox meter readings and completed public charge orders.
func (r *PGRepo) ReconcileChargingLedger(ctx context.Context, vehicleID, accountID int64) (int, error) {
	reconciled, merr := r.MergeTelemetryChargingSessions(ctx, vehicleID)
	if merr != nil {
		slog.Warn("merge_telemetry_charges_failed", "module", "storage", "vehicle_id", vehicleID, "err", merr.Error())
		reconciled = 0
	}

	// 1. Reconcile home wallbox meter sessions (within widened plug-in/out overlap window ± 30 minutes).
	rows, err := r.pool.Query(ctx, `
		SELECT h.id, COALESCE(c.name, ''), h.meter_energy_kwh, h.plug_start_at, h.plug_end_at
		FROM core.home_charger_sessions h
		JOIN core.home_chargers c ON c.id = h.charger_id
		JOIN core.vehicles v ON v.id = $1
		WHERE (c.account_id = $2 OR c.bound_vid = v.vid)
		  AND (c.bound_vid = '' OR c.bound_vid = v.vid)
		  AND h.reconciled_charge_id IS NULL
		ORDER BY h.plug_start_at`, vehicleID, accountID)
	if err != nil {
		return 0, err
	}
	type hsMatch struct {
		id          int64
		chargerName string
		meterKWh    float64
		plugStart   time.Time
		plugEnd     time.Time
	}
	var wallbox []hsMatch
	for rows.Next() {
		var m hsMatch
		if err := rows.Scan(&m.id, &m.chargerName, &m.meterKWh, &m.plugStart, &m.plugEnd); err != nil {
			rows.Close()
			return 0, err
		}
		wallbox = append(wallbox, m)
	}
	rows.Close()

	for _, m := range wallbox {
		winStart := m.plugStart.Add(-30 * time.Minute)
		winEnd := m.plugEnd.Add(30 * time.Minute)
		var chargeID int64
		err := r.pool.QueryRow(ctx, `
			SELECT id FROM core.charging_sessions
			WHERE vehicle_id = $1
			  AND energy_source_priority IN ('soc_delta', 'power_integral', 'vehicle_counter')
			  AND (
				started_at BETWEEN $2 AND $3
				OR (ended_at IS NOT NULL AND ended_at BETWEEN $2 AND $3)
			  )
			ORDER BY ABS(EXTRACT(EPOCH FROM (started_at - $4::timestamptz)))
			LIMIT 1`, vehicleID, winStart, winEnd, m.plugStart).Scan(&chargeID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return reconciled, err
		}
		locLabel := m.chargerName
		if locLabel == "" {
			locLabel = "家充桩"
		}
		if _, err := r.pool.Exec(ctx, `
			UPDATE core.charging_sessions
			SET energy_meter_kwh = $2,
				energy_source_priority = 'meter',
				location_name = CASE WHEN COALESCE(location_name, '') = '' THEN $3 ELSE location_name END,
				quality = 'reconciled',
				reconciled_at = now()
			WHERE id = $1`, chargeID, m.meterKWh, locLabel); err != nil {
			return reconciled, err
		}
		_, _ = r.pool.Exec(ctx, `UPDATE core.home_charger_sessions SET reconciled_charge_id = $2 WHERE id = $1`, m.id, chargeID)
		reconciled++
	}

	// 2. Reconcile completed public supercharging orders (matching start or completion time window).
	prows, err := r.pool.Query(ctx, `
		SELECT id, station_name, created_at, energy_kwh, fee_rmb, points_count
		FROM core.public_charge_orders
		WHERE account_id = $1 AND completed = TRUE AND reconciled_charge_id IS NULL
		ORDER BY created_at`, accountID)
	if err != nil {
		return reconciled, err
	}
	type pubMatch struct {
		id          int64
		stationName string
		createdAt   time.Time
		energyKWh   *float64
		feeRMB      float64
		pointsCount int
	}
	var orders []pubMatch
	for prows.Next() {
		var p pubMatch
		if err := prows.Scan(&p.id, &p.stationName, &p.createdAt, &p.energyKWh, &p.feeRMB, &p.pointsCount); err != nil {
			prows.Close()
			return reconciled, err
		}
		orders = append(orders, p)
	}
	prows.Close()

	for _, o := range orders {
		pubStart := o.createdAt.Add(-45 * time.Minute)
		pubEnd := o.createdAt.Add(15 * time.Minute)
		var chargeID int64
		err := r.pool.QueryRow(ctx, `
			SELECT id FROM core.charging_sessions
			WHERE vehicle_id = $1
			  AND (
				ABS(EXTRACT(EPOCH FROM (started_at - $2::timestamptz))) <= 3600
				OR (ended_at IS NOT NULL AND started_at <= $3 AND ended_at >= $4)
			  )
			ORDER BY ABS(EXTRACT(EPOCH FROM (started_at - $2::timestamptz)))
			LIMIT 1`, vehicleID, o.createdAt, pubEnd, pubStart).Scan(&chargeID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return reconciled, err
		}
		if _, err := r.pool.Exec(ctx, `
			UPDATE core.charging_sessions
			SET manual_cost = $2,
				energy_meter_kwh = COALESCE($3, energy_meter_kwh),
				energy_source_priority = 'cloud_bill',
				location_name = CASE WHEN $4 <> '' THEN $4 ELSE location_name END,
				points_used = $5,
				quality = 'reconciled',
				reconciled_at = now()
			WHERE id = $1`, chargeID, o.feeRMB, o.energyKWh, o.stationName, o.pointsCount > 0); err != nil {
			return reconciled, err
		}
		_, _ = r.pool.Exec(ctx, `UPDATE core.public_charge_orders SET reconciled_charge_id = $2 WHERE id = $1`, o.id, chargeID)
		reconciled++
	}
	// Backfill missing location_name for any already-reconciled wallbox session.
	_, _ = r.pool.Exec(ctx, `
		UPDATE core.charging_sessions cs
		SET location_name = COALESCE(NULLIF(c.name, ''), '家充桩')
		FROM core.home_charger_sessions h
		JOIN core.home_chargers c ON c.id = h.charger_id
		WHERE h.reconciled_charge_id = cs.id
		  AND cs.vehicle_id = $1
		  AND COALESCE(cs.location_name, '') = ''`, vehicleID)
	return reconciled, nil
}

// UpsertMaintenanceItems stores latest consumable life percentages.
func (r *PGRepo) UpsertMaintenanceItems(ctx context.Context, vehicleID int64, items []provider.MaintenanceItem) error {
	for _, m := range items {
		if _, err := r.pool.Exec(ctx, `
			INSERT INTO core.maintenance_items (vehicle_id, code, name, remaining_pct, need_maintenance, warning_tip, reset_mode, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, now())
			ON CONFLICT (vehicle_id, code) DO UPDATE SET
				name = EXCLUDED.name,
				remaining_pct = EXCLUDED.remaining_pct,
				need_maintenance = EXCLUDED.need_maintenance,
				warning_tip = EXCLUDED.warning_tip,
				reset_mode = EXCLUDED.reset_mode,
				updated_at = now()`,
			vehicleID, m.Code, m.Name, m.RemainingPct, m.NeedMaintenance, m.WarningTip, m.ResetMode); err != nil {
			return err
		}
	}
	return nil
}

// UpsertADSummary persists a daily snapshot of cumulative assisted-driving stats.
func (r *PGRepo) UpsertADSummary(ctx context.Context, vehicleID int64, ad provider.ADSummary) error {
	snapDate := time.Now().UTC().Format("2006-01-02")
	if len(ad.Date) >= 10 {
		snapDate = ad.Date[:10]
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO core.ad_snapshots (
			vehicle_id, snapshot_date, active_days, total_mileage_km,
			hnoa_mileage_km, cnoa_mileage_km, noa_mileage_km, lcc_mileage_km, acc_mileage_km, parking_count, updated_at
		) VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, $9, $10, now())
		ON CONFLICT (vehicle_id, snapshot_date) DO UPDATE SET
			active_days = EXCLUDED.active_days,
			total_mileage_km = EXCLUDED.total_mileage_km,
			hnoa_mileage_km = EXCLUDED.hnoa_mileage_km,
			cnoa_mileage_km = EXCLUDED.cnoa_mileage_km,
			noa_mileage_km = EXCLUDED.noa_mileage_km,
			lcc_mileage_km = EXCLUDED.lcc_mileage_km,
			acc_mileage_km = EXCLUDED.acc_mileage_km,
			parking_count = EXCLUDED.parking_count,
			updated_at = now()`,
		vehicleID, snapDate, ad.ActiveDays, ad.TotalMileageKM,
		ad.HNOAMileageKM, ad.CNOAMileageKM, ad.NOAMileageKM, ad.LCCMileageKM, ad.ACCMileageKM, ad.ParkingCount)
	return err
}

// UpsertVehicleEvents inserts new deduplicated events and returns the count inserted.
func (r *PGRepo) UpsertVehicleEvents(ctx context.Context, vehicleID *int64, source string, events []VehicleEventRecord) (int, error) {
	inserted := 0
	for _, ev := range events {
		tag, err := r.pool.Exec(ctx, `
			INSERT INTO core.vehicle_events (vehicle_id, source, external_id, category, title, content, occurred_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (source, external_id) DO NOTHING`,
			vehicleID, source, ev.ExternalID, ev.Category, ev.Title, ev.Content, ev.OccurredAt)
		if err != nil {
			return inserted, err
		}
		inserted += int(tag.RowsAffected())
	}
	return inserted, nil
}

// UpsertParkingPhotoMeta stores non-secret metadata for cloud-cached parking photos.
// Secret keys and expiring pre-signed URLs are intentionally NEVER persisted.
func (r *PGRepo) UpsertParkingPhotoMeta(ctx context.Context, vehicleID int64, photos []provider.ParkingPhoto) (int, error) {
	inserted := 0
	for _, p := range photos {
		tag, err := r.pool.Exec(ctx, `
			INSERT INTO core.parking_photos (
				vehicle_id, picture_type, object_name, captured_at,
				origin_file_size, origin_hash, encrypted_file_size, encrypted_hash
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (vehicle_id, object_name) DO NOTHING`,
			vehicleID, p.PictureType, p.ObjectName, p.Timestamp,
			p.OriginFileSize, p.OriginHash, p.EncryptedFileSize, p.EncryptedHash)
		if err != nil {
			return inserted, err
		}
		inserted += int(tag.RowsAffected())
	}
	return inserted, nil
}

// GetSyncCursor fetches a vehicle sync cursor value, returning "" if unset.
func (r *PGRepo) GetSyncCursor(ctx context.Context, vehicleID int64, stream string) (string, error) {
	var val string
	err := r.pool.QueryRow(ctx, `SELECT cursor_val FROM core.sync_cursors WHERE vehicle_id = $1 AND stream = $2`, vehicleID, stream).Scan(&val)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return val, err
}

// SetSyncCursor persists a vehicle sync cursor value.
func (r *PGRepo) SetSyncCursor(ctx context.Context, vehicleID int64, stream, val string) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO core.sync_cursors (vehicle_id, stream, cursor_val, updated_at)
		VALUES ($1, $2, $3, now())
		ON CONFLICT (vehicle_id, stream) DO UPDATE SET cursor_val = EXCLUDED.cursor_val, updated_at = now()`,
		vehicleID, stream, val)
	return err
}

// RecordSyncRun inserts an audit row into core.sync_runs.
func (r *PGRepo) RecordSyncRun(ctx context.Context, run SyncRunRecord) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO core.sync_runs (vehicle_id, stream, status, http_status, latency_ms, items_synced, error_message, started_at, finished_at)
		VALUES ($1, $2, $3, NULLIF($4, 0), $5, $6, NULLIF($7, ''), $8, $9)`,
		run.VehicleID, run.Stream, run.Status, run.HTTPStatus, run.LatencyMS, run.ItemsSynced, run.ErrorMessage, run.StartedAt, run.FinishedAt)
	return err
}

// UpsertMonthlyVehicleStats idempotently stores official Xiaomi monthly mileage,
// assisted-driving totals, and energy breakdown used by analytics.v_efficiency.
func (r *PGRepo) UpsertMonthlyVehicleStats(ctx context.Context, vehicleID int64, rec MonthlyVehicleStatsRecord) error {
	if vehicleID <= 0 || rec.MonthLabel == "" {
		return nil
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO core.monthly_vehicle_stats (
			vehicle_id, month, month_label,
			official_mileage_km, official_ad_mileage_km,
			hnoa_mileage_km, cnoa_mileage_km,
			total_energy_kwh, avg_consumption,
			driving_energy_pct, temp_ctrl_energy_pct, device_energy_pct, other_energy_pct,
			updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, now())
		ON CONFLICT (vehicle_id, month_label) DO UPDATE SET
			month = EXCLUDED.month,
			official_mileage_km = COALESCE(NULLIF(EXCLUDED.official_mileage_km, 0), core.monthly_vehicle_stats.official_mileage_km),
			official_ad_mileage_km = COALESCE(NULLIF(EXCLUDED.official_ad_mileage_km, 0), core.monthly_vehicle_stats.official_ad_mileage_km),
			hnoa_mileage_km = COALESCE(NULLIF(EXCLUDED.hnoa_mileage_km, 0), core.monthly_vehicle_stats.hnoa_mileage_km),
			cnoa_mileage_km = COALESCE(NULLIF(EXCLUDED.cnoa_mileage_km, 0), core.monthly_vehicle_stats.cnoa_mileage_km),
			total_energy_kwh = COALESCE(NULLIF(EXCLUDED.total_energy_kwh, 0), core.monthly_vehicle_stats.total_energy_kwh),
			avg_consumption = COALESCE(NULLIF(EXCLUDED.avg_consumption, 0), core.monthly_vehicle_stats.avg_consumption),
			driving_energy_pct = COALESCE(NULLIF(EXCLUDED.driving_energy_pct, 0), core.monthly_vehicle_stats.driving_energy_pct),
			temp_ctrl_energy_pct = COALESCE(NULLIF(EXCLUDED.temp_ctrl_energy_pct, 0), core.monthly_vehicle_stats.temp_ctrl_energy_pct),
			device_energy_pct = COALESCE(NULLIF(EXCLUDED.device_energy_pct, 0), core.monthly_vehicle_stats.device_energy_pct),
			other_energy_pct = COALESCE(NULLIF(EXCLUDED.other_energy_pct, 0), core.monthly_vehicle_stats.other_energy_pct),
			updated_at = now()`,
		vehicleID, rec.MonthStart, rec.MonthLabel,
		rec.OfficialMileageKM, rec.OfficialADKM, rec.HNOAKM, rec.CNOAKM, rec.TotalEnergyKWh, rec.AvgConsumption,
		rec.DrivingEnergyPct, rec.TempCtrlEnergyPct, rec.DeviceEnergyPct, rec.OtherEnergyPct,
	)
	return err
}

// UpsertDailyADStats idempotently stores daily assisted-driving vs manual driving mileage.
func (r *PGRepo) UpsertDailyADStats(ctx context.Context, vehicleID int64, records []DailyADRecord) error {
	if vehicleID <= 0 || len(records) == 0 {
		return nil
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, rec := range records {
		if rec.StatDate.IsZero() {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO core.daily_ad_stats (
				vehicle_id, stat_date, human_mileage_km, ad_mileage_km, total_mileage_km, ad_mileage_pct, updated_at
			) VALUES ($1, $2::date, $3, $4, $5, $6, now())
			ON CONFLICT (vehicle_id, stat_date) DO UPDATE SET
				human_mileage_km = EXCLUDED.human_mileage_km,
				ad_mileage_km = EXCLUDED.ad_mileage_km,
				total_mileage_km = EXCLUDED.total_mileage_km,
				ad_mileage_pct = EXCLUDED.ad_mileage_pct,
				updated_at = now()`,
			vehicleID, rec.StatDate.Format("2006-01-02"),
			rec.HumanMileageKM, rec.ADMileageKM, rec.TotalMileageKM, rec.ADMileagePct,
		); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// UpsertServiceReminders idempotently stores vehicle service/insurance reminders.
func (r *PGRepo) UpsertServiceReminders(ctx context.Context, vehicleID int64, items []provider.ServiceReminder) error {
	if vehicleID <= 0 || len(items) == 0 {
		return nil
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for i, it := range items {
		id := strings.TrimSpace(it.ReminderID)
		if id == "" {
			if strings.TrimSpace(it.Title) != "" {
				id = "title:" + sha256HexString(strings.TrimSpace(it.Title))[:16]
			} else {
				id = fmt.Sprintf("idx:%d", i)
			}
		}
		var dueAt *time.Time
		if !it.DueAt.IsZero() {
			t := it.DueAt.UTC()
			dueAt = &t
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO core.service_reminders (
				vehicle_id, reminder_id, due_at, has_unread, title, description, action_label, updated_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, now())
			ON CONFLICT (vehicle_id, reminder_id) DO UPDATE SET
				due_at = COALESCE(EXCLUDED.due_at, core.service_reminders.due_at),
				has_unread = EXCLUDED.has_unread,
				title = COALESCE(NULLIF(EXCLUDED.title, ''), core.service_reminders.title),
				description = COALESCE(NULLIF(EXCLUDED.description, ''), core.service_reminders.description),
				action_label = COALESCE(NULLIF(EXCLUDED.action_label, ''), core.service_reminders.action_label),
				updated_at = now()`,
			vehicleID, id, dueAt, it.HasUnread, it.Title, it.Description, it.ActionLabel,
		); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// UpsertEquityPackages idempotently stores vehicle warranty/insurance/service benefit packages.
func (r *PGRepo) UpsertEquityPackages(ctx context.Context, vehicleID int64, items []provider.EquityPackage) error {
	if vehicleID <= 0 || len(items) == 0 {
		return nil
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for i, it := range items {
		id := strings.TrimSpace(it.BenefitGroupID)
		if id == "" {
			if strings.TrimSpace(it.Title) != "" {
				id = "title:" + sha256HexString(strings.TrimSpace(it.Title))[:16]
			} else {
				id = fmt.Sprintf("idx:%d", i)
			}
		}
		var startedAt, endedAt *time.Time
		if it.StartedAt != nil && !it.StartedAt.IsZero() {
			t := it.StartedAt.UTC()
			startedAt = &t
		}
		if it.EndedAt != nil && !it.EndedAt.IsZero() {
			t := it.EndedAt.UTC()
			endedAt = &t
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO core.equity_packages (
				vehicle_id, benefit_group_id, benefit_type, title, sub_title, status_text, status,
				started_at, ended_at, item_count, updated_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now())
			ON CONFLICT (vehicle_id, benefit_group_id) DO UPDATE SET
				benefit_type = COALESCE(NULLIF(EXCLUDED.benefit_type, ''), core.equity_packages.benefit_type),
				title = COALESCE(NULLIF(EXCLUDED.title, ''), core.equity_packages.title),
				sub_title = COALESCE(NULLIF(EXCLUDED.sub_title, ''), core.equity_packages.sub_title),
				status_text = COALESCE(NULLIF(EXCLUDED.status_text, ''), core.equity_packages.status_text),
				status = EXCLUDED.status,
				started_at = COALESCE(EXCLUDED.started_at, core.equity_packages.started_at),
				ended_at = COALESCE(EXCLUDED.ended_at, core.equity_packages.ended_at),
				item_count = EXCLUDED.item_count,
				updated_at = now()`,
			vehicleID, id, it.BenefitType, it.Title, it.SubTitle, it.StatusText, it.Status,
			startedAt, endedAt, it.ItemCount,
		); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// UpsertVehicleDailyMetrics persists daily cellular traffic quota and sentry event counts.
func (r *PGRepo) UpsertVehicleDailyMetrics(ctx context.Context, vehicleID int64, rec VehicleDailyMetricsRecord) error {
	if vehicleID <= 0 || rec.StatDate.IsZero() {
		return nil
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO core.vehicle_daily_metrics (
			vehicle_id, stat_date, traffic_package, traffic_surplus, traffic_total, traffic_unit,
			sentry_day_count, sentry_total_count, updated_at
		) VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, now())
		ON CONFLICT (vehicle_id, stat_date) DO UPDATE SET
			traffic_package = COALESCE(NULLIF(EXCLUDED.traffic_package, ''), core.vehicle_daily_metrics.traffic_package),
			traffic_surplus = COALESCE(EXCLUDED.traffic_surplus, core.vehicle_daily_metrics.traffic_surplus),
			traffic_total = COALESCE(EXCLUDED.traffic_total, core.vehicle_daily_metrics.traffic_total),
			traffic_unit = COALESCE(NULLIF(EXCLUDED.traffic_unit, ''), core.vehicle_daily_metrics.traffic_unit),
			sentry_day_count = COALESCE(EXCLUDED.sentry_day_count, core.vehicle_daily_metrics.sentry_day_count),
			sentry_total_count = COALESCE(EXCLUDED.sentry_total_count, core.vehicle_daily_metrics.sentry_total_count),
			updated_at = now()`,
		vehicleID, rec.StatDate.Format("2006-01-02"),
		rec.TrafficPackage, rec.TrafficSurplus, rec.TrafficTotal, rec.TrafficUnit,
		rec.SentryDayCount, rec.SentryTotalCount,
	)
	return err
}

// UpsertSoftwareUpdate idempotently records an observed vehicle OTA firmware version
// along with the latest cached odometer reading and keeps core.vehicles.ota_version fresh.
func (r *PGRepo) UpsertSoftwareUpdate(ctx context.Context, vehicleID int64, version, releaseNotes string, detectedAt time.Time) error {
	version = strings.TrimSpace(version)
	if vehicleID <= 0 || version == "" {
		return nil
	}
	if detectedAt.IsZero() {
		detectedAt = time.Now().UTC()
	}
	var odo *float64
	var odoVal float64
	if err := r.pool.QueryRow(ctx, `
		SELECT odometer_km FROM core.telemetry_samples
		WHERE vehicle_id = $1 AND odometer_km IS NOT NULL
		ORDER BY observed_at DESC LIMIT 1`, vehicleID).Scan(&odoVal); err == nil {
		odo = &odoVal
	}
	if _, err := r.pool.Exec(ctx, `
		INSERT INTO core.software_updates (vehicle_id, version, detected_at, odometer_km, release_notes, source)
		VALUES ($1, $2, $3, $4, $5, 'ota_sync')
		ON CONFLICT (vehicle_id, version) DO UPDATE SET
			release_notes = COALESCE(NULLIF(EXCLUDED.release_notes, ''), core.software_updates.release_notes)`,
		vehicleID, version, detectedAt.UTC(), odo, strings.TrimSpace(releaseNotes)); err != nil {
		return err
	}
	_, _ = r.pool.Exec(ctx, `
		UPDATE core.vehicles SET ota_version = $2, updated_at = now()
		WHERE id = $1 AND ota_version IS DISTINCT FROM $2`, vehicleID, version)
	return nil
}

// RepairGCJ02CloudHistoryOnce performs a one-time idempotent GCJ-02 -> WGS-84
// conversion for historical cloud trip tracks and backfilled charging coordinates
// that were stored before v0.15.1 fixed Xiaomi's locationType=0 handling.
func (r *PGRepo) RepairGCJ02CloudHistoryOnce(ctx context.Context) (int, error) {
	var done string
	if err := r.pool.QueryRow(ctx, `SELECT value FROM core.app_settings WHERE key = 'repair_v151_gcj02_tracks_done'`).Scan(&done); err == nil && done == "1" {
		return 0, nil
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Double-check inside transaction.
	if err := tx.QueryRow(ctx, `SELECT value FROM core.app_settings WHERE key = 'repair_v151_gcj02_tracks_done'`).Scan(&done); err == nil && done == "1" {
		return 0, nil
	}

	type ptRow struct {
		id       int64
		lat, lon float64
	}
	rows, err := tx.Query(ctx, `SELECT id, wgs84_lat, wgs84_lon FROM core.trip_positions WHERE source = 'cloud_history'`)
	if err != nil {
		return 0, err
	}
	var pts []ptRow
	for rows.Next() {
		var p ptRow
		if err := rows.Scan(&p.id, &p.lat, &p.lon); err != nil {
			rows.Close()
			return 0, err
		}
		if !geo.OutOfChina(p.lat, p.lon) {
			pts = append(pts, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	batch := &pgx.Batch{}
	repaired := 0
	for _, p := range pts {
		wLat, wLon := geo.GCJ02ToWGS84(p.lat, p.lon)
		batch.Queue(`UPDATE core.trip_positions SET wgs84_lat = $2, wgs84_lon = $3 WHERE id = $1`, p.id, wLat, wLon)
		repaired++
		if batch.Len() >= 1000 {
			br := tx.SendBatch(ctx, batch)
			for i := 0; i < batch.Len(); i++ {
				if _, eerr := br.Exec(); eerr != nil {
					_ = br.Close()
					return 0, eerr
				}
			}
			_ = br.Close()
			batch = &pgx.Batch{}
		}
	}
	if batch.Len() > 0 {
		br := tx.SendBatch(ctx, batch)
		for i := 0; i < batch.Len(); i++ {
			if _, eerr := br.Exec(); eerr != nil {
				_ = br.Close()
				return 0, eerr
			}
		}
		_ = br.Close()
	}

	// Shift any cloud_history charging_sessions coordinates that were backfilled from GCJ-02 trip tracks.
	cRows, cerr := tx.Query(ctx, `
		SELECT id, wgs84_lat, wgs84_lon
		FROM core.charging_sessions
		WHERE source = 'cloud_history' AND wgs84_lat IS NOT NULL AND wgs84_lon IS NOT NULL`)
	if cerr == nil {
		var cPts []ptRow
		for cRows.Next() {
			var p ptRow
			if err := cRows.Scan(&p.id, &p.lat, &p.lon); err == nil && !geo.OutOfChina(p.lat, p.lon) {
				cPts = append(cPts, p)
			}
		}
		cRows.Close()
		for _, p := range cPts {
			wLat, wLon := geo.GCJ02ToWGS84(p.lat, p.lon)
			_, _ = tx.Exec(ctx, `UPDATE core.charging_sessions SET wgs84_lat = $2, wgs84_lon = $3, geofence_id = NULL WHERE id = $1`, p.id, wLat, wLon)
		}
	}

	// Clear cached addresses derived from shifted coordinates & allow geofence re-matching.
	_, _ = tx.Exec(ctx, `DELETE FROM core.addresses`)
	_, _ = tx.Exec(ctx, `UPDATE core.trips SET start_geofence_id = NULL, end_geofence_id = NULL`)

	if _, err := tx.Exec(ctx, `
		INSERT INTO core.app_settings (key, value, updated_at)
		VALUES ('repair_v151_gcj02_tracks_done', '1', now())
		ON CONFLICT (key) DO UPDATE SET value = '1', updated_at = now()`); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	slog.Info("gcj02_tracks_repaired", "module", "storage", "rows", repaired)
	return repaired, nil
}
