package collector

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/provider/xiaomi"
	"github.com/mimate/mimate/internal/publisher"
	"github.com/mimate/mimate/internal/storage"
	"github.com/mimate/mimate/internal/vault"
)

// CloudClient combines the strictly read-only Xiaomi provider interfaces.
type CloudClient interface {
	provider.AuthProvider
	provider.TelemetryProvider
	provider.HistoryProvider
}

var _ CloudClient = (*xiaomi.Client)(nil)

// CloudExtras bundles zero-wake cloud-history extras and optional decrypted
// overhead parking photo bytes emitted after a history sync pass.
type CloudExtras struct {
	Maintenance         []provider.MaintenanceItem
	Traffic             *provider.TrafficQuota
	OTA                 *provider.OTADetails
	SentryEvents        *provider.SentryEventTotal
	HomeChargerMonthKWh *float64
	ADTodayKM           *float64
	ADMonthKM           *float64
	NextReminderDays    *int
	OverheadPhotoJPEG   []byte
}

// Config controls background polling and cloud-history reconciliation cadences.
type Config struct {
	TickInterval        time.Duration
	HistorySyncInterval time.Duration
	Now                 func() time.Time
	OnTelemetry         func(v storage.VehicleRecord, snap provider.TelemetrySnapshot, collectorState, activity string)
	OnCloudExtras       func(v storage.VehicleRecord, extras CloudExtras)
	OnEvent             func(evt publisher.Event)
	OnAuthStatus        func(v storage.VehicleRecord, authOK bool)
}

// DefaultConfig returns battery-friendly default daemon intervals.
func DefaultConfig() Config {
	return Config{
		TickInterval:        15 * time.Second,
		HistorySyncInterval: 30 * time.Minute,
		Now:                 time.Now,
	}
}

// Runner orchestrates sleep-safe live telemetry polling, single-flight token
// renewal, and dual cloud-history reconciliation.
type Runner struct {
	store     storage.Store
	client    CloudClient
	scheduler *engine.SleepSafeScheduler
	locker    *vault.AccountLocker
	cfg       Config

	mu          sync.Mutex
	sessions    map[int64]provider.ServiceSession
	lastPoll    map[int64]time.Time
	wasCharging map[int64]bool

	historyRunning  atomic.Bool
	backfillRunning atomic.Bool
}

// NewRunner builds a collector daemon runner.
func NewRunner(store storage.Store, client CloudClient, scheduler *engine.SleepSafeScheduler, locker *vault.AccountLocker, cfg Config) *Runner {
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = 15 * time.Second
	}
	if cfg.HistorySyncInterval <= 0 {
		cfg.HistorySyncInterval = 30 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if locker == nil {
		locker = vault.NewAccountLocker()
	}
	return &Runner{
		store:       store,
		client:      client,
		scheduler:   scheduler,
		locker:      locker,
		cfg:         cfg,
		sessions:    make(map[int64]provider.ServiceSession),
		lastPoll:    make(map[int64]time.Time),
		wasCharging: make(map[int64]bool),
	}
}

func (r *Runner) now() time.Time {
	return r.cfg.Now().UTC()
}

func (r *Runner) emitEvent(evtType string, vehicleID int64, payload map[string]interface{}) {
	if r.cfg.OnEvent == nil {
		return
	}
	r.cfg.OnEvent(publisher.Event{
		Type:      evtType,
		VehicleID: vehicleID,
		Timestamp: r.now(),
		Payload:   payload,
	})
}

func (r *Runner) notifyAuthStatus(ctx context.Context, accountID int64, ok bool) {
	if r.cfg.OnAuthStatus == nil {
		return
	}
	vehicles, err := r.store.ListEnabledVehicles(ctx, accountID)
	if err != nil {
		return
	}
	for _, v := range vehicles {
		r.cfg.OnAuthStatus(v, ok)
	}
}

func (r *Runner) getCachedSession(accountID int64) (provider.ServiceSession, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[accountID]
	return s, ok && s.ServiceToken != ""
}

func (r *Runner) setCachedSession(accountID int64, sess provider.ServiceSession) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions[accountID] = sess
}

func (r *Runner) ensureSession(ctx context.Context, accountID int64, staleToken string, forceRenew bool) (provider.ServiceSession, error) {
	if !forceRenew {
		if s, ok := r.getCachedSession(accountID); ok {
			return s, nil
		}
	}

	var result provider.ServiceSession
	err := r.locker.WithLock(accountID, func() error {
		// Single-flight re-check inside per-account mutex: if another goroutine
		// already renewed a stale token, reuse it instead of renewing again.
		if s, ok := r.getCachedSession(accountID); ok {
			if !forceRenew || (staleToken != "" && s.ServiceToken != staleToken) {
				result = s
				return nil
			}
		}

		creds, dbSess, err := r.store.LoadAccountAuth(ctx, accountID)
		if err != nil {
			return err
		}
		if !forceRenew && dbSess.ServiceToken != "" {
			r.setCachedSession(accountID, dbSess)
			result = dbSess
			return nil
		}

		slog.Info("session_renew_start", "module", "collector", "account_id", accountID, "force_renew", forceRenew)
		renewed, err := r.client.ExchangePassToken(ctx, creds)
		if err != nil {
			slog.Warn("session_renew_failed", "module", "collector", "account_id", accountID, "force_renew", forceRenew, "err", truncateErr(err.Error()))
			if errors.Is(err, xiaomi.ErrReauthRequired) || errors.Is(err, xiaomi.ErrIdentityMismatch) {
				_ = r.store.MarkAccountStatus(ctx, accountID, "auth_expired", "reauth_required")
				r.notifyAuthStatus(ctx, accountID, false)
				r.emitEvent("auth_expired", 0, map[string]interface{}{
					"account_id": accountID,
					"reason":     "reauth_required",
				})
			}
			return err
		}
		if err := r.store.SaveAccountSession(ctx, accountID, renewed); err != nil {
			slog.Error("session_save_failed", "module", "collector", "account_id", accountID, "err", truncateErr(err.Error()))
			return err
		}
		slog.Info("session_renew_ok", "module", "collector", "account_id", accountID, "profile", renewed.DeviceProfile)
		r.setCachedSession(accountID, renewed)
		r.notifyAuthStatus(ctx, accountID, true)
		result = renewed
		return nil
	})
	return result, err
}

func (r *Runner) withSessionRetry(ctx context.Context, accountID int64, fn func(provider.ServiceSession) error) error {
	sess, err := r.ensureSession(ctx, accountID, "", false)
	if err != nil {
		return err
	}
	err = fn(sess)
	if !errors.Is(err, xiaomi.ErrUnauthorized) {
		return err
	}
	slog.Info("session_401_retrying", "module", "collector", "account_id", accountID)
	renewed, rerr := r.ensureSession(ctx, accountID, sess.ServiceToken, true)
	if rerr != nil {
		return rerr
	}
	return fn(renewed)
}

// Run decouples live telemetry polling from background cloud-history syncs so a slow
// history sync never delays live polling, and ticks until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) {
	var bgWG sync.WaitGroup
	launchHistory := func() {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			_ = r.SyncHistoryOnce(ctx)
		}()
	}

	launchHistory()
	_ = r.PollOnce(ctx)

	pollTicker := time.NewTicker(r.cfg.TickInterval)
	histTicker := time.NewTicker(r.cfg.HistorySyncInterval)
	defer pollTicker.Stop()
	defer histTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			bgWG.Wait()
			return
		case <-pollTicker.C:
			_ = r.PollOnce(ctx)
		case <-histTicker.C:
			launchHistory()
		}
	}
}

// PollOnce executes one sleep-safe telemetry pass across all active accounts and vehicles.
func (r *Runner) PollOnce(ctx context.Context) error {
	accounts, err := r.store.ListActiveAccounts(ctx)
	if err != nil {
		return err
	}
	for _, acct := range accounts {
		vehicles, err := r.store.ListEnabledVehicles(ctx, acct.ID)
		if err != nil {
			continue
		}
		for _, v := range vehicles {
			now := r.now()
			if !r.scheduler.ShouldAllow(v.ID, engine.JobTelemetryLive, now) {
				st, act := r.scheduler.Snapshot(v.ID, now)
				slog.Debug("poll_skipped_sleep_safe", "module", "collector", "vehicle_id", v.ID, "state", st, "activity", act)
				continue
			}
			r.pollVehicle(ctx, acct.ID, v, now)
		}
	}
	return nil
}

func (r *Runner) pollVehicle(ctx context.Context, accountID int64, v storage.VehicleRecord, now time.Time) {
	started := r.now()
	vidPtr := &v.ID
	prevState, _ := r.scheduler.Snapshot(v.ID, now)

	var snap provider.TelemetrySnapshot
	err := r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		var ferr error
		snap, ferr = r.client.FetchTelemetry(ctx, sess, v.VID)
		if ferr != nil {
			return ferr
		}
		if snap.Gear == "P" || (snap.SpeedKMH != nil && *snap.SpeedKMH == 0) {
			if spot, serr := r.client.FetchParkingSpot(ctx, sess, v.VID); serr == nil && spot.Number != "" {
				snap.ParkingSpot = spot.Number
			}
		}
		return nil
	})

	finished := r.now()
	latency := int(finished.Sub(started).Milliseconds())
	if err != nil {
		obs := classifyPollError(err)
		if errors.Is(err, xiaomi.ErrUnauthorized) {
			_ = r.store.MarkAccountStatus(ctx, accountID, "auth_expired", truncateErr(err.Error()))
			r.notifyAuthStatus(ctx, accountID, false)
		}
		newState := r.scheduler.RecordObservation(v.ID, now, obs)
		_, activity := r.scheduler.Snapshot(v.ID, now)
		_ = r.store.UpdateVehicleState(ctx, v.ID, string(newState), string(activity))
		_ = r.store.TransitionStateInterval(ctx, v.ID, string(newState), string(activity), now, nil, "poll_error")
		status := "error"
		if obs.AuthExpired {
			status = "auth_expired"
		} else if obs.RateLimited {
			status = "rate_limited"
		}
		_ = r.store.RecordSyncRun(ctx, storage.SyncRunRecord{
			VehicleID:    vidPtr,
			Stream:       "telemetry_live",
			Status:       status,
			HTTPStatus:   extractHTTPStatus(err),
			LatencyMS:    latency,
			ErrorMessage: truncateErr(err.Error()),
			StartedAt:    started,
			FinishedAt:   finished,
		})
		slog.Warn("telemetry_poll_failed",
			"module", "collector",
			"account_id", accountID,
			"vehicle_id", v.ID,
			"prev_state", prevState,
			"state", newState,
			"http_status", extractHTTPStatus(err),
			"latency_ms", latency,
			"err", truncateErr(err.Error()),
		)
		return
	}

	if snap.ObservedAt.IsZero() {
		snap.ObservedAt = now
	}
	if snap.ReceivedAt.IsZero() {
		snap.ReceivedAt = now
	}

	isCharging := snap.ChargingState == "charging" || (snap.ChargingPowerKW != nil && *snap.ChargingPowerKW > 0.2)
	obs := engine.Observation{
		Gear:       snap.Gear,
		Locked:     snap.Locked,
		IsCharging: isCharging,
	}
	newState := r.scheduler.RecordObservation(v.ID, now, obs)
	_, activity := r.scheduler.Snapshot(v.ID, now)

	r.mu.Lock()
	prevCharging := r.wasCharging[v.ID]
	r.wasCharging[v.ID] = isCharging
	r.mu.Unlock()

	dtSec := r.computeDeltaSec(v.ID, now)
	_ = r.store.InsertTelemetrySample(ctx, v.ID, snap)
	_ = r.store.TransitionStateInterval(ctx, v.ID, string(newState), string(activity), now, &snap, "telemetry")
	_ = r.store.RecordParkingObservation(ctx, v.ID, activity == engine.ActivityParked, snap, dtSec)
	_ = r.store.RecordChargingObservation(ctx, v.ID, isCharging, snap)
	_ = r.store.UpdateVehicleState(ctx, v.ID, string(newState), string(activity))
	_ = r.store.MarkAccountStatus(ctx, accountID, "active", "")
	if !prevCharging && isCharging {
		var soc interface{}
		if snap.SOCPercent != nil {
			soc = *snap.SOCPercent
		}
		slog.Info("charging_state_changed", "module", "collector", "vehicle_id", v.ID, "charging", true, "soc", soc)
		r.emitEvent("charging_started", v.ID, map[string]interface{}{"soc_percent": soc})
	} else if prevCharging && !isCharging {
		var soc interface{}
		if snap.SOCPercent != nil {
			soc = *snap.SOCPercent
		}
		slog.Info("charging_state_changed", "module", "collector", "vehicle_id", v.ID, "charging", false, "soc", soc)
		r.emitEvent("charging_completed", v.ID, map[string]interface{}{"soc_percent": soc})
	}
	if prevState != newState {
		slog.Info("vehicle_state_changed",
			"module", "collector",
			"vehicle_id", v.ID,
			"prev_state", prevState,
			"state", newState,
			"activity", activity,
			"gear", snap.Gear,
			"charging", isCharging,
		)
	}
	pollAttrs := []any{
		"module", "collector",
		"vehicle_id", v.ID,
		"state", newState,
		"activity", activity,
		"gear", snap.Gear,
		"charging", isCharging,
		"latency_ms", latency,
	}
	if snap.SOCPercent != nil {
		pollAttrs = append(pollAttrs, "soc", *snap.SOCPercent)
	}
	if snap.RangeKM != nil {
		pollAttrs = append(pollAttrs, "range_km", *snap.RangeKM)
	}
	slog.Info("telemetry_poll_ok", pollAttrs...)
	_ = r.store.RecordSyncRun(ctx, storage.SyncRunRecord{
		VehicleID:   vidPtr,
		Stream:      "telemetry_live",
		Status:      "ok",
		HTTPStatus:  200,
		LatencyMS:   latency,
		ItemsSynced: 1,
		StartedAt:   started,
		FinishedAt:  finished,
	})
	if r.cfg.OnTelemetry != nil {
		r.cfg.OnTelemetry(v, snap, string(newState), string(activity))
	}
}

func (r *Runner) findVehicle(ctx context.Context, vehicleID int64) (int64, string, error) {
	accounts, err := r.store.ListActiveAccounts(ctx)
	if err != nil {
		return 0, "", err
	}
	for _, acct := range accounts {
		vehicles, verr := r.store.ListEnabledVehicles(ctx, acct.ID)
		if verr != nil {
			continue
		}
		for _, v := range vehicles {
			if v.ID == vehicleID {
				return acct.ID, v.VID, nil
			}
		}
	}
	return 0, "", errors.New("collector: vehicle not found or disabled")
}

// ListVehicleParkingPhotos fetches zero-wake cloud-cached parking photo metadata
// with signed DownloadURI and SecretKey stripped before returning.
func (r *Runner) ListVehicleParkingPhotos(ctx context.Context, vehicleID int64) ([]provider.ParkingPhoto, error) {
	acctID, vid, err := r.findVehicle(ctx, vehicleID)
	if err != nil {
		return nil, err
	}
	var sanitized []provider.ParkingPhoto
	err = r.withSessionRetry(ctx, acctID, func(sess provider.ServiceSession) error {
		photos, perr := r.client.FetchParkingPhotos(ctx, sess, vid)
		if perr != nil {
			return perr
		}
		sanitized = make([]provider.ParkingPhoto, 0, len(photos))
		for _, p := range photos {
			p.DownloadURI = ""
			p.SecretKey = ""
			sanitized = append(sanitized, p)
		}
		return nil
	})
	return sanitized, err
}

// FetchDecryptedParkingPhoto decrypts the requested surround-view parking photo
// strictly in memory without persisting or logging keys or signed URLs.
func (r *Runner) FetchDecryptedParkingPhoto(ctx context.Context, vehicleID int64, pictureType string) ([]byte, error) {
	want := strings.ToUpper(strings.TrimSpace(pictureType))
	switch want {
	case "OVERHEAD", "FRONT", "BACK", "LEFT", "RIGHT":
	default:
		return nil, errors.New("collector: unsupported parking photo type")
	}
	acctID, vid, err := r.findVehicle(ctx, vehicleID)
	if err != nil {
		return nil, err
	}
	var jpegBytes []byte
	err = r.withSessionRetry(ctx, acctID, func(sess provider.ServiceSession) error {
		photos, perr := r.client.FetchParkingPhotos(ctx, sess, vid)
		if perr != nil {
			return perr
		}
		for _, p := range photos {
			if strings.EqualFold(p.PictureType, want) {
				b, derr := r.client.DownloadAndDecryptParkingPhoto(ctx, p)
				if derr != nil {
					return derr
				}
				jpegBytes = b
				return nil
			}
		}
		return errors.New("collector: parking photo not found")
	})
	return jpegBytes, err
}

func (r *Runner) findAnyVehicle(ctx context.Context) (int64, string, error) {
	accounts, err := r.store.ListActiveAccounts(ctx)
	if err != nil {
		return 0, "", err
	}
	for _, acct := range accounts {
		vehicles, verr := r.store.ListEnabledVehicles(ctx, acct.ID)
		if verr != nil || len(vehicles) == 0 {
			continue
		}
		return acct.ID, vehicles[0].VID, nil
	}
	return 0, "", errors.New("collector: no active vehicle available")
}

// SearchNearbyStations queries Xiaomi's public charging station map around WGS-84 coords
// without waking the vehicle.
func (r *Runner) SearchNearbyStations(ctx context.Context, wgs84Lat, wgs84Lon float64, keyword string) ([]provider.ChargingStationSummary, error) {
	acctID, vid, err := r.findAnyVehicle(ctx)
	if err != nil {
		return nil, err
	}
	var stations []provider.ChargingStationSummary
	err = r.withSessionRetry(ctx, acctID, func(sess provider.ServiceSession) error {
		res, serr := r.client.SearchNearbyStations(ctx, sess, vid, wgs84Lat, wgs84Lon, keyword)
		if serr != nil {
			return serr
		}
		stations = res
		return nil
	})
	return stations, err
}

// GetStationDetail queries full public charging station metadata and normalized TOU periods.
func (r *Runner) GetStationDetail(ctx context.Context, stationID string) (provider.ChargingStationDetail, error) {
	acctID, _, err := r.findAnyVehicle(ctx)
	if err != nil {
		return provider.ChargingStationDetail{}, err
	}
	var detail provider.ChargingStationDetail
	err = r.withSessionRetry(ctx, acctID, func(sess provider.ServiceSession) error {
		res, derr := r.client.GetStationDetail(ctx, sess, stationID)
		if derr != nil {
			return derr
		}
		detail = res
		return nil
	})
	return detail, err
}

// ExecuteVehicleControl executes an opt-in Tier 1 control callback with single-flight
// session renewal, marks a WakeHint on the Sleep-Safe FSM, and writes an audit row.
func (r *Runner) ExecuteVehicleControl(ctx context.Context, vehicleID int64, stream string, fn func(sess provider.ServiceSession, vid string) error) error {
	targetAcctID, targetVID, err := r.findVehicle(ctx, vehicleID)
	if err != nil {
		return err
	}

	started := r.now()
	err = r.withSessionRetry(ctx, targetAcctID, func(sess provider.ServiceSession) error {
		return fn(sess, targetVID)
	})
	finished := r.now()
	status := "ok"
	httpCode := 200
	errMsg := ""
	if err != nil {
		status = syncStatusForError(err)
		httpCode = extractHTTPStatus(err)
		errMsg = truncateErr(err.Error())
	} else {
		r.scheduler.WakeHint(vehicleID, finished)
	}
	vidCopy := vehicleID
	_ = r.store.RecordSyncRun(ctx, storage.SyncRunRecord{
		VehicleID:    &vidCopy,
		Stream:       stream,
		Status:       status,
		HTTPStatus:   httpCode,
		LatencyMS:    int(finished.Sub(started).Milliseconds()),
		ErrorMessage: errMsg,
		StartedAt:    started,
		FinishedAt:   finished,
	})
	if err != nil {
		slog.Warn("vehicle_control_failed", "module", "collector", "vehicle_id", vehicleID, "stream", stream, "latency_ms", int(finished.Sub(started).Milliseconds()), "err", errMsg)
	} else {
		slog.Info("vehicle_control_done", "module", "collector", "vehicle_id", vehicleID, "stream", stream, "latency_ms", int(finished.Sub(started).Milliseconds()))
	}
	return err
}

func (r *Runner) computeDeltaSec(vehicleID int64, now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, ok := r.lastPoll[vehicleID]
	r.lastPoll[vehicleID] = now
	if !ok {
		return 0
	}
	d := int(now.Sub(prev).Seconds())
	if d < 0 {
		return 0
	}
	if d > 300 {
		return 300
	}
	return d
}

var httpStatusRE = regexp.MustCompile(`HTTP (\d{3})`)

func isAuthError(err error) bool {
	return errors.Is(err, xiaomi.ErrUnauthorized) ||
		errors.Is(err, xiaomi.ErrReauthRequired) ||
		errors.Is(err, xiaomi.ErrIdentityMismatch)
}

func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "HTTP 429") || strings.Contains(strings.ToLower(msg), "rate limit")
}

func syncStatusForError(err error) string {
	if err == nil {
		return "ok"
	}
	if isAuthError(err) {
		return "auth_expired"
	}
	if isRateLimitError(err) {
		return "rate_limited"
	}
	return "error"
}

func extractHTTPStatus(err error) int {
	if err == nil {
		return 200
	}
	if errors.Is(err, xiaomi.ErrUnauthorized) || errors.Is(err, xiaomi.ErrReauthRequired) {
		return 401
	}
	if m := httpStatusRE.FindStringSubmatch(err.Error()); len(m) == 2 {
		if code, cerr := strconv.Atoi(m[1]); cerr == nil && code >= 100 && code <= 599 {
			return code
		}
	}
	if isRateLimitError(err) {
		return 429
	}
	return 0
}

func classifyPollError(err error) engine.Observation {
	if isAuthError(err) {
		return engine.Observation{AuthExpired: true}
	}
	if isRateLimitError(err) {
		return engine.Observation{RateLimited: true}
	}
	return engine.Observation{Offline: true}
}

func truncateErr(s string) string {
	if len(s) > 240 {
		return s[:240]
	}
	return s
}
