package collector

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/provider/xiaomi"
	"github.com/mimate/mimate/internal/publisher"
	"github.com/mimate/mimate/internal/storage"
	"github.com/mimate/mimate/internal/vault"
)

type memCharge struct {
	id         int64
	externalID string
	startedAt  time.Time
	meterKWh   *float64
	manualCost *float64
	priority   string
	quality    string
	location   string
}

type memStore struct {
	mu            sync.Mutex
	accounts      map[int64]storage.AccountRecord
	creds         map[int64]provider.AccountCredentials
	sessions      map[int64]provider.ServiceSession
	vehicles      map[int64]storage.VehicleRecord
	nextID        int64
	samples       []provider.TelemetrySnapshot
	intervals     []string
	parkingSentry int
	chargeSamples int
	chargeOpen    bool
	trips         map[string]int64
	tripTracks    map[int64]int
	charges       map[string]*memCharge
	homeChargers  map[string]int64
	homeSessions  map[string]provider.HomeChargerSession
	homeMatched   map[string]bool
	pubOrders     map[string]provider.PublicChargeOrder
	pubMatched    map[string]bool
	maintCount    int
	adCount       int
	monthlyStats  map[string]storage.MonthlyVehicleStatsRecord
	dailyAD       []storage.DailyADRecord
	reminders     []provider.ServiceReminder
	equities      []provider.EquityPackage
	dailyMetrics  []storage.VehicleDailyMetricsRecord
	otaVersions   []string
	events        map[string]storage.VehicleEventRecord
	photos        map[string]provider.ParkingPhoto
	cursors       map[string]string
	syncRuns      []storage.SyncRunRecord
	configsCount  int
	enrichCount   int
}

func newMemStore() *memStore {
	return &memStore{
		accounts:     make(map[int64]storage.AccountRecord),
		creds:        make(map[int64]provider.AccountCredentials),
		sessions:     make(map[int64]provider.ServiceSession),
		vehicles:     make(map[int64]storage.VehicleRecord),
		nextID:       1,
		trips:        make(map[string]int64),
		tripTracks:   make(map[int64]int),
		charges:      make(map[string]*memCharge),
		homeChargers: make(map[string]int64),
		homeSessions: make(map[string]provider.HomeChargerSession),
		homeMatched:  make(map[string]bool),
		pubOrders:    make(map[string]provider.PublicChargeOrder),
		pubMatched:   make(map[string]bool),
		monthlyStats: make(map[string]storage.MonthlyVehicleStatsRecord),
		events:       make(map[string]storage.VehicleEventRecord),
		photos:       make(map[string]provider.ParkingPhoto),
		cursors:      make(map[string]string),
	}
}

func (m *memStore) UpsertAccountWithCredentials(_ context.Context, acct storage.AccountRecord, creds provider.AccountCredentials, sess *provider.ServiceSession) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextID
	m.nextID++
	acct.ID = id
	acct.Status = "active"
	m.accounts[id] = acct
	m.creds[id] = creds
	if sess != nil {
		m.sessions[id] = *sess
	}
	return id, nil
}
func (m *memStore) ListActiveAccounts(_ context.Context) ([]storage.AccountRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []storage.AccountRecord
	for _, a := range m.accounts {
		if a.Status == "active" {
			out = append(out, a)
		}
	}
	return out, nil
}
func (m *memStore) LoadAccountAuth(_ context.Context, accountID int64) (provider.AccountCredentials, provider.ServiceSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.creds[accountID], m.sessions[accountID], nil
}
func (m *memStore) SaveAccountSession(_ context.Context, accountID int64, sess provider.ServiceSession) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[accountID] = sess
	return nil
}
func (m *memStore) MarkAccountStatus(_ context.Context, accountID int64, status, errCode string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[accountID]
	a.Status = status
	a.LastErrorCode = errCode
	m.accounts[accountID] = a
	return nil
}
func (m *memStore) UpsertVehicle(_ context.Context, accountID int64, v provider.Vehicle) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, existing := range m.vehicles {
		if existing.VID == v.VID {
			return id, nil
		}
	}
	id := m.nextID
	m.nextID++
	m.vehicles[id] = storage.VehicleRecord{ID: id, AccountID: accountID, VID: v.VID, DisplayName: v.Name, Enabled: true}
	return id, nil
}
func (m *memStore) ListEnabledVehicles(_ context.Context, accountID int64) ([]storage.VehicleRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []storage.VehicleRecord
	for _, v := range m.vehicles {
		if v.AccountID == accountID && v.Enabled {
			out = append(out, v)
		}
	}
	return out, nil
}
func (m *memStore) UpdateVehicleState(_ context.Context, vehicleID int64, collectorState, vehicleActivity string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.vehicles[vehicleID]
	v.CollectorState = collectorState
	v.VehicleActivity = vehicleActivity
	m.vehicles[vehicleID] = v
	return nil
}
func (m *memStore) InsertTelemetrySample(_ context.Context, _ int64, snap provider.TelemetrySnapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.samples = append(m.samples, snap)
	return nil
}
func (m *memStore) TransitionStateInterval(_ context.Context, _ int64, newState, newActivity string, _ time.Time, _ *provider.TelemetrySnapshot, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	label := newState + ":" + newActivity
	if len(m.intervals) == 0 || m.intervals[len(m.intervals)-1] != label {
		m.intervals = append(m.intervals, label)
	}
	return nil
}
func (m *memStore) RecordParkingObservation(_ context.Context, _ int64, parked bool, snap provider.TelemetrySnapshot, dtSec int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if parked && snap.SentryModeOn != nil && *snap.SentryModeOn {
		m.parkingSentry += dtSec
	}
	return nil
}
func (m *memStore) RecordChargingObservation(_ context.Context, _ int64, charging bool, _ provider.TelemetrySnapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chargeOpen = charging
	if charging {
		m.chargeSamples++
	}
	return nil
}
func (m *memStore) UpsertVehicleConfigs(_ context.Context, _ int64, items []provider.VehicleConfigItem) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.configsCount = len(items)
	return nil
}
func (m *memStore) UpsertTrip(_ context.Context, _ int64, trip provider.TripRecord, detail *provider.TripDetail) (int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, ok := m.trips[trip.ExternalID]; ok {
		return id, detail != nil, nil
	}
	id := m.nextID
	m.nextID++
	m.trips[trip.ExternalID] = id
	return id, true, nil
}
func (m *memStore) ReplaceTripPositions(_ context.Context, tripID, _ int64, pts []provider.TripTrackPoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tripTracks[tripID] == 0 {
		m.tripTracks[tripID] = len(pts)
	}
	return nil
}
func (m *memStore) UpsertChargeSession(_ context.Context, _ int64, ch provider.ChargeRecord) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.charges[ch.ExternalID]; ok {
		return existing.id, nil
	}
	id := m.nextID
	m.nextID++
	m.charges[ch.ExternalID] = &memCharge{
		id: id, externalID: ch.ExternalID, startedAt: ch.StartedAt, priority: "vehicle_counter", quality: "official",
	}
	return id, nil
}
func (m *memStore) UpsertHomeCharger(_ context.Context, _ int64, hc provider.HomeCharger, _ *provider.HomeChargerStats, _ string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, ok := m.homeChargers[hc.EquipmentID]; ok {
		return id, nil
	}
	id := m.nextID
	m.nextID++
	m.homeChargers[hc.EquipmentID] = id
	return id, nil
}
func (m *memStore) UpsertHomeChargerSession(_ context.Context, _ int64, s provider.HomeChargerSession) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.homeSessions[s.TradeID] = s
	return nil
}
func (m *memStore) UpsertPublicChargeOrder(_ context.Context, _ int64, o provider.PublicChargeOrder) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pubOrders[o.OrderID] = o
	return nil
}
func (m *memStore) ReconcileChargingLedger(_ context.Context, _, _ int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cnt := 0
	for tid, h := range m.homeSessions {
		if m.homeMatched[tid] {
			continue
		}
		for _, c := range m.charges {
			if c.priority == "vehicle_counter" && !c.startedAt.Before(h.PlugStartAt.Add(-5*time.Minute)) && !c.startedAt.After(h.PlugEndAt.Add(5*time.Minute)) {
				mk := h.MeterEnergyKWh
				c.meterKWh = &mk
				c.priority = "meter"
				c.quality = "reconciled"
				m.homeMatched[tid] = true
				cnt++
				break
			}
		}
	}
	for oid, o := range m.pubOrders {
		if !o.Completed || m.pubMatched[oid] {
			continue
		}
		for _, c := range m.charges {
			diff := c.startedAt.Sub(o.CreatedAt)
			if diff < 0 {
				diff = -diff
			}
			if diff <= 30*time.Minute {
				fee := o.FeeRMB
				c.manualCost = &fee
				c.priority = "cloud_bill"
				c.quality = "reconciled"
				c.location = o.StationName
				m.pubMatched[oid] = true
				cnt++
				break
			}
		}
	}
	return cnt, nil
}
func (m *memStore) UpsertMaintenanceItems(_ context.Context, _ int64, items []provider.MaintenanceItem) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maintCount = len(items)
	return nil
}
func (m *memStore) UpsertADSummary(_ context.Context, _ int64, ad provider.ADSummary) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.adCount = 1
	_ = ad
	return nil
}
func (m *memStore) UpsertMonthlyVehicleStats(_ context.Context, _ int64, rec storage.MonthlyVehicleStatsRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.monthlyStats[rec.MonthLabel]
	if !rec.MonthStart.IsZero() {
		cur.MonthStart = rec.MonthStart
	}
	cur.MonthLabel = rec.MonthLabel
	mergePos := func(dst **float64, src *float64) {
		if src != nil && *src != 0 {
			v := *src
			*dst = &v
		}
	}
	mergePos(&cur.OfficialMileageKM, rec.OfficialMileageKM)
	mergePos(&cur.OfficialADKM, rec.OfficialADKM)
	mergePos(&cur.HNOAKM, rec.HNOAKM)
	mergePos(&cur.CNOAKM, rec.CNOAKM)
	mergePos(&cur.TotalEnergyKWh, rec.TotalEnergyKWh)
	mergePos(&cur.AvgConsumption, rec.AvgConsumption)
	mergePos(&cur.DrivingEnergyPct, rec.DrivingEnergyPct)
	mergePos(&cur.TempCtrlEnergyPct, rec.TempCtrlEnergyPct)
	mergePos(&cur.DeviceEnergyPct, rec.DeviceEnergyPct)
	mergePos(&cur.OtherEnergyPct, rec.OtherEnergyPct)
	m.monthlyStats[rec.MonthLabel] = cur
	return nil
}
func (m *memStore) UpsertDailyADStats(_ context.Context, _ int64, records []storage.DailyADRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dailyAD = append([]storage.DailyADRecord(nil), records...)
	return nil
}
func (m *memStore) UpsertServiceReminders(_ context.Context, _ int64, items []provider.ServiceReminder) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reminders = append([]provider.ServiceReminder(nil), items...)
	return nil
}
func (m *memStore) UpsertEquityPackages(_ context.Context, _ int64, items []provider.EquityPackage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.equities = append([]provider.EquityPackage(nil), items...)
	return nil
}
func (m *memStore) UpsertVehicleDailyMetrics(_ context.Context, _ int64, rec storage.VehicleDailyMetricsRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dailyMetrics = append(m.dailyMetrics, rec)
	return nil
}
func (m *memStore) UpsertSoftwareUpdate(_ context.Context, _ int64, version, _ string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.otaVersions = append(m.otaVersions, version)
	return nil
}
func (m *memStore) UpsertVehicleEvents(_ context.Context, _ *int64, source string, events []storage.VehicleEventRecord) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, ev := range events {
		k := source + ":" + ev.ExternalID
		if _, dup := m.events[k]; !dup {
			m.events[k] = ev
			n++
		}
	}
	return n, nil
}
func (m *memStore) UpsertParkingPhotoMeta(_ context.Context, _ int64, photos []provider.ParkingPhoto) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, p := range photos {
		if _, dup := m.photos[p.ObjectName]; !dup {
			m.photos[p.ObjectName] = p
			n++
		}
	}
	return n, nil
}
func (m *memStore) GetSyncCursor(_ context.Context, vehicleID int64, stream string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cursors[fmt.Sprintf("%d:%s", vehicleID, stream)], nil
}
func (m *memStore) SetSyncCursor(_ context.Context, vehicleID int64, stream, val string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cursors[fmt.Sprintf("%d:%s", vehicleID, stream)] = val
	return nil
}
func (m *memStore) RecordSyncRun(_ context.Context, run storage.SyncRunRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncRuns = append(m.syncRuns, run)
	return nil
}
func (m *memStore) RecalculateEnrichment(_ context.Context) (storage.EnrichmentReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enrichCount++
	return storage.EnrichmentReport{}, nil
}

type fakeCloud struct {
	provider.HistoryProvider
	renewCount      atomic.Int32
	pollCount       atomic.Int32
	photoDLCount    atomic.Int32
	renewErr        error
	nextSnap        provider.TelemetrySnapshot
	vehicles        []provider.Vehicle
	trips           []provider.TripRecord
	tripsByBegin    map[string][]provider.TripRecord
	tripMonths      []provider.TripYearMonths
	charges         []provider.ChargeRecord
	chargesByMonth  map[string][]provider.ChargeRecord
	chargeRange     provider.ChargeMonthRange
	piles           []provider.HomeCharger
	pileHist        []provider.HomeChargerSession
	pubOrders       []provider.PublicChargeOrder
	inbox           []provider.InboxMessage
	photos          []provider.ParkingPhoto
	maint           []provider.MaintenanceItem
	configs         []provider.VehicleConfigItem
	monthStatsByKey map[string]provider.TripMonthStats
	adPeriod        *provider.ADPeriodData
	reminders       []provider.ServiceReminder
	equities        []provider.EquityPackage
}

func (f *fakeCloud) ExchangePassToken(_ context.Context, _ provider.AccountCredentials) (provider.ServiceSession, error) {
	n := f.renewCount.Add(1)
	if f.renewErr != nil {
		return provider.ServiceSession{}, f.renewErr
	}
	time.Sleep(15 * time.Millisecond)
	return provider.ServiceSession{ServiceToken: fmt.Sprintf("fresh-token-%d", n), CUserID: "cu"}, nil
}
func (f *fakeCloud) ListVehicles(_ context.Context, _ provider.ServiceSession) ([]provider.Vehicle, error) {
	return f.vehicles, nil
}
func (f *fakeCloud) FetchTelemetry(_ context.Context, _ provider.ServiceSession, _ string) (provider.TelemetrySnapshot, error) {
	f.pollCount.Add(1)
	return f.nextSnap, nil
}
func (f *fakeCloud) FetchParkingSpot(_ context.Context, _ provider.ServiceSession, _ string) (provider.ParkingSpot, error) {
	return provider.ParkingSpot{Number: "B2-001"}, nil
}
func (f *fakeCloud) ListTrips(_ context.Context, _ provider.ServiceSession, _, begin string) ([]provider.TripRecord, error) {
	if f.tripsByBegin != nil {
		if ts, ok := f.tripsByBegin[begin]; ok {
			return ts, nil
		}
	}
	return f.trips, nil
}
func (f *fakeCloud) FetchTripMonths(_ context.Context, _ provider.ServiceSession, _ string) ([]provider.TripYearMonths, error) {
	return f.tripMonths, nil
}
func (f *fakeCloud) GetTripDetail(_ context.Context, _ provider.ServiceSession, _, id string) (provider.TripDetail, error) {
	avg := 40.0
	return provider.TripDetail{TripRecord: provider.TripRecord{ExternalID: id}, AvgSpeedKMH: &avg}, nil
}
func (f *fakeCloud) GetTripTrack(_ context.Context, _ provider.ServiceSession, _, _ string) ([]provider.TripTrackPoint, error) {
	return []provider.TripTrackPoint{{Timestamp: time.Now(), WGS84Lat: 39.9, WGS84Lon: 116.3}}, nil
}
func (f *fakeCloud) ListCharges(_ context.Context, _ provider.ServiceSession, _, month string) ([]provider.ChargeRecord, error) {
	if f.chargesByMonth != nil {
		if cs, ok := f.chargesByMonth[month]; ok {
			return cs, nil
		}
		return nil, nil
	}
	return f.charges, nil
}
func (f *fakeCloud) FetchChargeMonthRange(_ context.Context, _ provider.ServiceSession, _ string) (provider.ChargeMonthRange, error) {
	return f.chargeRange, nil
}
func (f *fakeCloud) ListHomeChargers(_ context.Context, _ provider.ServiceSession) ([]provider.HomeCharger, error) {
	return f.piles, nil
}
func (f *fakeCloud) GetHomeChargerStats(_ context.Context, _ provider.ServiceSession, id string, _ time.Time) (provider.HomeChargerStats, error) {
	return provider.HomeChargerStats{EquipmentID: id, MonthKWh: 100, YearKWh: 500}, nil
}
func (f *fakeCloud) ListHomeChargerVehicles(_ context.Context, _ provider.ServiceSession, _ string) ([]provider.HomeChargerVehicle, error) {
	return []provider.HomeChargerVehicle{{VID: "VID1"}}, nil
}
func (f *fakeCloud) ListHomeChargerHistory(_ context.Context, _ provider.ServiceSession, _ string, _, _ time.Time) ([]provider.HomeChargerSession, error) {
	return f.pileHist, nil
}
func (f *fakeCloud) ListPublicChargeOrders(_ context.Context, _ provider.ServiceSession, _, _ int) ([]provider.PublicChargeOrder, error) {
	return f.pubOrders, nil
}
func (f *fakeCloud) ListInboxMessages(_ context.Context, _ provider.ServiceSession, _ string, _ int) ([]provider.InboxMessage, error) {
	return f.inbox, nil
}
func (f *fakeCloud) FetchVehicleConfigs(_ context.Context, _ provider.ServiceSession, _ string) ([]provider.VehicleConfigItem, error) {
	return f.configs, nil
}
func (f *fakeCloud) FetchMaintenancePlan(_ context.Context, _ provider.ServiceSession, _ string) ([]provider.MaintenanceItem, error) {
	return f.maint, nil
}
func (f *fakeCloud) FetchADSummary(_ context.Context, _ provider.ServiceSession, vid string) (provider.ADSummary, error) {
	return provider.ADSummary{VID: vid, Date: "2026-12-21", ActiveDays: 10, TotalMileageKM: 100}, nil
}
func (f *fakeCloud) FetchTripMonthStats(_ context.Context, _ provider.ServiceSession, _, month string) (provider.TripMonthStats, error) {
	if f.monthStatsByKey != nil {
		if ms, ok := f.monthStatsByKey[month]; ok {
			return ms, nil
		}
	}
	return provider.TripMonthStats{Month: month}, nil
}
func (f *fakeCloud) FetchADPeriodData(_ context.Context, _ provider.ServiceSession, vid string) (provider.ADPeriodData, error) {
	if f.adPeriod != nil {
		return *f.adPeriod, nil
	}
	return provider.ADPeriodData{VID: vid}, nil
}
func (f *fakeCloud) ListServiceReminders(_ context.Context, _ provider.ServiceSession, _ string) ([]provider.ServiceReminder, error) {
	return f.reminders, nil
}
func (f *fakeCloud) ListEquityPackages(_ context.Context, _ provider.ServiceSession, _ string) ([]provider.EquityPackage, error) {
	return f.equities, nil
}
func (f *fakeCloud) FetchOTADetails(_ context.Context, _ provider.ServiceSession, _ string) (provider.OTADetails, error) {
	return provider.OTADetails{DisplayVersion: "1.20.5", ShortDescription: "notes"}, nil
}
func (f *fakeCloud) FetchParkingPhotos(_ context.Context, _ provider.ServiceSession, _ string) ([]provider.ParkingPhoto, error) {
	return f.photos, nil
}
func (f *fakeCloud) FetchTrafficQuota(_ context.Context, _ provider.ServiceSession, _ string) (provider.TrafficQuota, error) {
	return provider.TrafficQuota{Surplus: 210, Total: 365, Unit: "days"}, nil
}
func (f *fakeCloud) FetchSentryEventTotal(_ context.Context, _ provider.ServiceSession, _ string) (provider.SentryEventTotal, error) {
	return provider.SentryEventTotal{TotalCount: 5, DayCount: 1}, nil
}
func (f *fakeCloud) DownloadAndDecryptParkingPhoto(_ context.Context, _ provider.ParkingPhoto) ([]byte, error) {
	f.photoDLCount.Add(1)
	return []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}, nil
}
func (f *fakeCloud) SearchNearbyStations(_ context.Context, _ provider.ServiceSession, _ string, _, _ float64, _ string) ([]provider.ChargingStationSummary, error) {
	return nil, nil
}
func (f *fakeCloud) GetStationDetail(_ context.Context, _ provider.ServiceSession, _ string) (provider.ChargingStationDetail, error) {
	return provider.ChargingStationDetail{}, nil
}

func TestCollectorSingleFlightTokenRenewal(t *testing.T) {
	store := newMemStore()
	acctID, _ := store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "stale-tok", CUserID: "cu"},
	)
	cloud := &fakeCloud{}
	r := NewRunner(store, cloud, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), DefaultConfig())

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.ensureSession(context.Background(), acctID, "stale-tok", true); err != nil {
				t.Errorf("ensureSession error: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := cloud.renewCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 single-flight token renewal, got %d", got)
	}
}

func TestCollectorSleepSafeFSMAndParkingSentryDrain(t *testing.T) {
	store := newMemStore()
	acctID, _ := store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "tok", CUserID: "cu"},
	)
	vehID, _ := store.UpsertVehicle(context.Background(), acctID, provider.Vehicle{VID: "VID1", Name: "Car1"})

	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	cfg := engine.DefaultConfig()
	cfg.SafeFallbackPollEvery = 0
	cfg.DrivingInterval = 10 * time.Second
	cfg.IdleInterval = 10 * time.Second
	cfg.IdleToSleepPending = 60 * time.Second
	cfg.SleepPendingWindow = 60 * time.Second

	sentryOn := true
	cloud := &fakeCloud{
		nextSnap: provider.TelemetrySnapshot{VID: "VID1", Gear: "D", ObservedAt: now},
	}
	sched := engine.NewSleepSafeScheduler(cfg)
	r := NewRunner(store, cloud, sched, vault.NewAccountLocker(), Config{
		Now: func() time.Time { return now },
	})

	// 1. Driving
	_ = r.PollOnce(context.Background())
	// 2. Parked with Sentry ON
	now = now.Add(30 * time.Second)
	cloud.nextSnap = provider.TelemetrySnapshot{VID: "VID1", Gear: "P", SentryModeOn: &sentryOn, ObservedAt: now}
	_ = r.PollOnce(context.Background())
	// 3. Still parked 45s later -> accumulates sentry_active_sec
	now = now.Add(45 * time.Second)
	cloud.nextSnap.ObservedAt = now
	_ = r.PollOnce(context.Background())
	// 4. Cross IdleToSleepPending -> SleepPending
	now = now.Add(30 * time.Second)
	cloud.nextSnap.ObservedAt = now
	_ = r.PollOnce(context.Background())
	// 5. Cross SleepPendingWindow -> Suspended (must stop polling!)
	now = now.Add(90 * time.Second)
	beforeSuspended := cloud.pollCount.Load()
	_ = r.PollOnce(context.Background())
	_ = r.PollOnce(context.Background())
	if cloud.pollCount.Load() != beforeSuspended {
		t.Fatalf("expected Suspended to stop upstream calls, got %d vs %d", cloud.pollCount.Load(), beforeSuspended)
	}
	// 6. WakeHint resumes Idle polling
	if !sched.WakeHint(vehID, now) {
		t.Fatal("expected WakeHint to wake Suspended vehicle")
	}
	_ = r.PollOnce(context.Background())
	if cloud.pollCount.Load() != beforeSuspended+1 {
		t.Fatal("expected poll immediately after WakeHint")
	}
	if store.parkingSentry <= 0 {
		t.Fatalf("expected sentry_active_sec > 0, got %d", store.parkingSentry)
	}
}

func TestDualReconcilerIdempotentAndThreeSourceCharging(t *testing.T) {
	store := newMemStore()
	_, _ = store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "tok", CUserID: "cu"},
	)

	tAC := time.Date(2026, 12, 20, 22, 30, 0, 0, time.UTC)
	tDC := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

	cloud := &fakeCloud{
		vehicles: []provider.Vehicle{{VID: "VID1", Name: "Car1"}},
		trips:    []provider.TripRecord{{ExternalID: "T1", StartedAt: tDC, EndedAt: tDC.Add(20 * time.Minute), DistanceKM: 15, DurationSec: 1200}},
		charges: []provider.ChargeRecord{
			{ExternalID: "CHG_AC", StartedAt: tAC, DurationSec: 14400, ChargeType: "AC", EnergyInputKWh: 48.0, BatteryEnergyKWh: 45.0},
			{ExternalID: "CHG_DC", StartedAt: tDC, DurationSec: 1800, ChargeType: "DC", EnergyInputKWh: 35.0, BatteryEnergyKWh: 33.5},
		},
		piles: []provider.HomeCharger{{EquipmentID: "EQ1", Name: "HomeBox"}},
		pileHist: []provider.HomeChargerSession{
			{TradeID: "TR1", PlugStartAt: tAC.Add(-15 * time.Minute), PlugEndAt: tAC.Add(6 * time.Hour), ActiveMinutes: 240, MeterEnergyKWh: 49.035},
		},
		pubOrders: []provider.PublicChargeOrder{
			{OrderID: "PUB_OK", StationName: "SuperStation", CreatedAt: tDC.Add(2 * time.Minute), FeeRMB: 64.46, OrderStatus: 50, Completed: true},
			{OrderID: "PUB_CANCEL", StationName: "IgnoredStation", CreatedAt: tDC.Add(3 * time.Minute), FeeRMB: 0, OrderStatus: 60, Completed: false},
		},
		inbox:   []provider.InboxMessage{{MsgID: "M1", GroupType: "charge_status", Title: "Car", Content: "Done", Timestamp: tDC}},
		photos:  []provider.ParkingPhoto{{PictureType: "OVERHEAD", ObjectName: "pic_0.jpg", Timestamp: tDC, OriginFileSize: 1000}},
		maint:   []provider.MaintenanceItem{{Code: "BRAKE_FLUID", Name: "Brake", RemainingPct: 50}},
		configs: []provider.VehicleConfigItem{{Number: 1, Value: "0x02", Desc: "AWD"}},
	}

	r := NewRunner(store, cloud, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), DefaultConfig())
	// Run twice to prove full idempotency.
	_ = r.SyncHistoryOnce(context.Background())
	_ = r.SyncHistoryOnce(context.Background())

	if len(store.trips) != 1 {
		t.Fatalf("expected 1 trip after 2 syncs, got %d", len(store.trips))
	}
	if len(store.charges) != 2 {
		t.Fatalf("expected 2 charges, got %d", len(store.charges))
	}
	if ac := store.charges["CHG_AC"]; ac.priority != "meter" || ac.meterKWh == nil || *ac.meterKWh != 49.035 {
		t.Fatalf("expected AC charge reconciled to wallbox meter, got %+v", ac)
	}
	if dc := store.charges["CHG_DC"]; dc.priority != "cloud_bill" || dc.manualCost == nil || *dc.manualCost != 64.46 || dc.location != "SuperStation" {
		t.Fatalf("expected DC charge reconciled to completed public order, got %+v", dc)
	}
	if len(store.photos) != 1 || store.maintCount != 1 || store.adCount != 1 || store.configsCount != 1 {
		t.Fatalf("expected photos/maint/ad/configs saved once")
	}
	// 1 inbox event + 1 OTA event, never duplicated on second sync.
	if len(store.events) != 2 {
		t.Fatalf("expected 2 deduplicated events (inbox+ota), got %d", len(store.events))
	}
}

func TestCollectorAuthExpiredCircuitBreaker(t *testing.T) {
	store := newMemStore()
	acctID, _ := store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		nil,
	)
	_, _ = store.UpsertVehicle(context.Background(), acctID, provider.Vehicle{VID: "VID1", Name: "Car1"})

	cloud := &fakeCloud{renewErr: xiaomi.ErrReauthRequired}
	r := NewRunner(store, cloud, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), DefaultConfig())

	_ = r.PollOnce(context.Background())
	if store.accounts[acctID].Status != "auth_expired" {
		t.Fatalf("expected account status auth_expired, got %q", store.accounts[acctID].Status)
	}
	if cloud.pollCount.Load() != 0 {
		t.Fatalf("expected zero telemetry polls on auth expiration, got %d", cloud.pollCount.Load())
	}
	// Subsequent PollOnce must make zero additional renewal attempts.
	_ = r.PollOnce(context.Background())
	if cloud.renewCount.Load() != 1 {
		t.Fatalf("expected circuit breaker to halt renewals after 1 attempt, got %d", cloud.renewCount.Load())
	}
}

func TestBackfillHistoryMultiMonthAndCloudExtrasHook(t *testing.T) {
	store := newMemStore()
	_, _ = store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "tok", CUserID: "cu"},
	)

	tOct := time.Date(2026, 10, 15, 8, 0, 0, 0, time.UTC)
	tNov := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	tNow := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	cloud := &fakeCloud{
		vehicles: []provider.Vehicle{{VID: "VID1", Name: "Car1"}},
		tripMonths: []provider.TripYearMonths{
			{Year: "2026", Months: []string{"10", "11"}},
		},
		tripsByBegin: map[string][]provider.TripRecord{
			"20261031": {{ExternalID: "T_OCT", StartedAt: tOct, EndedAt: tOct.Add(30 * time.Minute), DistanceKM: 12, DurationSec: 1800}},
			"20261130": {{ExternalID: "T_NOV", StartedAt: tNov, EndedAt: tNov.Add(25 * time.Minute), DistanceKM: 18, DurationSec: 1500}},
			// Current in-progress month omitted by queryTripMonths must still be backfilled.
			"20261221": {{ExternalID: "T_DEC", StartedAt: tNow.Add(-2 * time.Hour), EndedAt: tNow.Add(-1 * time.Hour), DistanceKM: 15, DurationSec: 3600}},
		},
		chargeRange: provider.ChargeMonthRange{BeginYear: 2026, BeginMonth: 10, EndYear: 2026, EndMonth: 11},
		chargesByMonth: map[string][]provider.ChargeRecord{
			"202610": {{ExternalID: "C_OCT", StartedAt: tOct, DurationSec: 3600, EnergyInputKWh: 20}},
			"202611": {{ExternalID: "C_NOV", StartedAt: tNov, DurationSec: 3600, EnergyInputKWh: 30}},
		},
		piles:     []provider.HomeCharger{{EquipmentID: "EQ1", Name: "HomeBox"}},
		pileHist:  []provider.HomeChargerSession{{TradeID: "WB1", PlugStartAt: tOct.Add(-5 * time.Minute), PlugEndAt: tOct.Add(2 * time.Hour), ActiveMinutes: 60, MeterEnergyKWh: 21.1}},
		pubOrders: []provider.PublicChargeOrder{{OrderID: "P1", StationName: "StationA", CreatedAt: tNov, FeeRMB: 42.5, OrderStatus: 50, Completed: true}},
		photos:    []provider.ParkingPhoto{{PictureType: "OVERHEAD", ObjectName: "ov_1.jpg", Timestamp: tNow, OriginFileSize: 100}},
		maint:     []provider.MaintenanceItem{{Code: "BRAKE_FLUID", RemainingPct: 80}},
	}

	var mu sync.Mutex
	var extrasCalls []CloudExtras
	r := NewRunner(store, cloud, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), Config{
		Now: func() time.Time { return tNow },
		OnCloudExtras: func(_ storage.VehicleRecord, ex CloudExtras) {
			mu.Lock()
			extrasCalls = append(extrasCalls, ex)
			mu.Unlock()
		},
	})

	// 1. Multi-month backfill.
	rep, err := r.BackfillHistory(context.Background())
	if err != nil {
		t.Fatalf("BackfillHistory: %v", err)
	}
	if rep.Vehicles != 1 || rep.TripsSynced != 3 || rep.ChargesSynced != 2 || rep.PublicOrders != 1 || rep.Reconciled != 2 {
		t.Fatalf("unexpected backfill report: %+v", rep)
	}
	if len(store.trips) != 3 || len(store.charges) != 2 {
		t.Fatalf("expected 3 trips (including current month) & 2 charges persisted, got trips=%d charges=%d", len(store.trips), len(store.charges))
	}

	// 2. SyncHistoryOnce triggers OnCloudExtras and downloads OVERHEAD photo ONLY ONCE across 2 syncs.
	_ = r.SyncHistoryOnce(context.Background())
	_ = r.SyncHistoryOnce(context.Background())
	if gotDL := cloud.photoDLCount.Load(); gotDL != 1 {
		t.Fatalf("expected OVERHEAD photo downloaded exactly once, got %d", gotDL)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(extrasCalls) != 2 {
		t.Fatalf("expected 2 OnCloudExtras calls, got %d", len(extrasCalls))
	}
	if len(extrasCalls[0].OverheadPhotoJPEG) == 0 || len(extrasCalls[1].OverheadPhotoJPEG) != 0 {
		t.Fatalf("expected photo bytes only on first sync, got len1=%d len2=%d", len(extrasCalls[0].OverheadPhotoJPEG), len(extrasCalls[1].OverheadPhotoJPEG))
	}
	if extrasCalls[0].Traffic == nil || extrasCalls[0].Traffic.Surplus != 210 || extrasCalls[0].SentryEvents == nil || extrasCalls[0].SentryEvents.DayCount != 1 {
		t.Fatalf("expected traffic & sentry extras populated, got %+v", extrasCalls[0])
	}
	if extrasCalls[0].HomeChargerMonthKWh == nil || *extrasCalls[0].HomeChargerMonthKWh != 100 {
		t.Fatalf("expected home charger monthly kWh=100, got %+v", extrasCalls[0].HomeChargerMonthKWh)
	}
}

func TestCollectorWebhookEventsDedupAndAuthAlert(t *testing.T) {
	store := newMemStore()
	_, _ = store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "tok", CUserID: "cu"},
	)

	var mu sync.Mutex
	var events []publisher.Event
	onEvent := func(evt publisher.Event) {
		mu.Lock()
		events = append(events, evt)
		mu.Unlock()
	}

	cloud := &fakeCloud{
		vehicles: []provider.Vehicle{{VID: "VID1", Name: "Car1"}},
		maint: []provider.MaintenanceItem{
			{Code: "CABIN_AIR_FILTER", Name: "空调滤芯", RemainingPct: 3.0, NeedMaintenance: true},
		},
	}
	tNow := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	r := NewRunner(store, cloud, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), Config{
		Now:     func() time.Time { return tNow },
		OnEvent: onEvent,
	})

	// Run twice -> maintenance_due, sentry_event, ota_update must each fire exactly ONCE.
	_ = r.SyncHistoryOnce(context.Background())
	_ = r.SyncHistoryOnce(context.Background())

	if store.enrichCount != 2 {
		t.Fatalf("expected RecalculateEnrichment called after each sync, got %d", store.enrichCount)
	}

	mu.Lock()
	counts := map[string]int{}
	for _, e := range events {
		counts[e.Type]++
	}
	mu.Unlock()

	for _, kind := range []string{"maintenance_due", "sentry_event", "ota_update"} {
		if counts[kind] != 1 {
			t.Fatalf("expected event %s count=1 across 2 syncs, got %d (all=%v)", kind, counts[kind], counts)
		}
	}

	// Verify auth_expired event on reauth failure (zero secrets in payload).
	store2 := newMemStore()
	acct2, _ := store2.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "exp", LoginMode: "shared", DeviceID: "dev2"},
		provider.AccountCredentials{PassToken: "pt-secret", UserID: "u2", DeviceID: "dev2"},
		nil,
	)
	_, _ = store2.UpsertVehicle(context.Background(), acct2, provider.Vehicle{VID: "VID2", Name: "Car2"})
	var authEvents []publisher.Event
	var authStatuses []bool
	r2 := NewRunner(store2, &fakeCloud{renewErr: xiaomi.ErrReauthRequired}, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), Config{
		Now:          func() time.Time { return tNow },
		OnEvent:      func(e publisher.Event) { authEvents = append(authEvents, e) },
		OnAuthStatus: func(_ storage.VehicleRecord, ok bool) { authStatuses = append(authStatuses, ok) },
	})
	_ = r2.PollOnce(context.Background())
	if len(authEvents) != 1 || authEvents[0].Type != "auth_expired" {
		t.Fatalf("expected 1 auth_expired event, got %+v", authEvents)
	}
	if len(authStatuses) != 1 || authStatuses[0] {
		t.Fatalf("expected OnAuthStatus=[false], got %+v", authStatuses)
	}
	if _, leak := authEvents[0].Payload["pass_token"]; leak {
		t.Fatal("secret leaked into auth_expired event payload")
	}
}

func TestCollectorLiveChargingObservationAndEvents(t *testing.T) {
	store := newMemStore()
	acctID, _ := store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "tok", CUserID: "cu"},
	)
	vehID, _ := store.UpsertVehicle(context.Background(), acctID, provider.Vehicle{VID: "VID1", Name: "Car1"})

	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	kw := 7.2
	soc1, soc2 := 50.0, 52.0
	cloud := &fakeCloud{}
	var evts []string
	sched := engine.NewSleepSafeScheduler(engine.DefaultConfig())
	r := NewRunner(store, cloud, sched, vault.NewAccountLocker(), Config{
		Now:     func() time.Time { return now },
		OnEvent: func(e publisher.Event) { evts = append(evts, e.Type) },
	})

	// 1. Start charging
	cloud.nextSnap = provider.TelemetrySnapshot{VID: "VID1", Gear: "P", SOCPercent: &soc1, ChargingState: "charging", ChargingPowerKW: &kw, ObservedAt: now}
	_ = r.PollOnce(context.Background())
	if st, act := sched.Snapshot(vehID, now); st != engine.StateCharging || act != engine.ActivityCharging {
		t.Fatalf("expected Charging/Charging, got %s/%s", st, act)
	}
	if !store.chargeOpen || store.chargeSamples != 1 {
		t.Fatalf("expected open charging session with 1 sample, got open=%v samples=%d", store.chargeOpen, store.chargeSamples)
	}

	// 2. Stop charging 60s later
	now = now.Add(60 * time.Second)
	cloud.nextSnap = provider.TelemetrySnapshot{VID: "VID1", Gear: "P", SOCPercent: &soc2, ChargingState: "stopped", ObservedAt: now}
	_ = r.PollOnce(context.Background())
	if store.chargeOpen {
		t.Fatal("expected charging session closed after charging stopped")
	}
	if len(evts) != 2 || evts[0] != "charging_started" || evts[1] != "charging_completed" {
		t.Fatalf("expected [charging_started charging_completed], got %v", evts)
	}
}

func TestUnauthorizedClassifiesAuthExpiredWithHTTP401(t *testing.T) {
	obs := classifyPollError(xiaomi.ErrUnauthorized)
	if !obs.AuthExpired {
		t.Fatalf("expected ErrUnauthorized to set AuthExpired=true, got %+v", obs)
	}
	if st := syncStatusForError(xiaomi.ErrUnauthorized); st != "auth_expired" {
		t.Fatalf("expected status=auth_expired, got %q", st)
	}
	if code := extractHTTPStatus(xiaomi.ErrUnauthorized); code != 401 {
		t.Fatalf("expected HTTP 401, got %d", code)
	}
	if code := extractHTTPStatus(errors.New("xiaomi: upstream HTTP 429 too many requests")); code != 429 {
		t.Fatalf("expected HTTP 429, got %d", code)
	}
}

func TestParseADDayDateYearBoundary(t *testing.T) {
	cases := []struct {
		raw      string
		todayCST time.Time
		want     string
		wantOK   bool
	}{
		{"12.02", time.Date(2026, 12, 22, 10, 0, 0, 0, cstZone), "2026-12-02", true},
		{"12.28", time.Date(2027, 1, 5, 10, 0, 0, 0, cstZone), "2026-12-28", true},
		{"01.03", time.Date(2027, 1, 5, 10, 0, 0, 0, cstZone), "2027-01-03", true},
		{"2026.11.30", time.Date(2026, 12, 22, 10, 0, 0, 0, cstZone), "2026-11-30", true},
		{"2026-02-30", time.Date(2026, 12, 22, 10, 0, 0, 0, cstZone), "", false},
	}
	for _, tc := range cases {
		got, ok := parseADDayDate(tc.raw, tc.todayCST)
		if ok != tc.wantOK {
			t.Fatalf("parseADDayDate(%q) ok=%v, want %v", tc.raw, ok, tc.wantOK)
		}
		if ok && got.Format("2006-01-02") != tc.want {
			t.Fatalf("parseADDayDate(%q) = %s, want %s", tc.raw, got.Format("2006-01-02"), tc.want)
		}
	}
}

func TestSyncMonthlyAndDailyADStats(t *testing.T) {
	store := newMemStore()
	_, _ = store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "tok", CUserID: "cu"},
	)

	cloud := &fakeCloud{
		vehicles: []provider.Vehicle{{VID: "VID1", Name: "Car1"}},
		monthStatsByKey: map[string]provider.TripMonthStats{
			"202612": {
				Month:             "202612",
				TotalMileageKM:    320,
				ADMileageKM:       90,
				DrivingEnergyPct:  78,
				TempCtrlEnergyPct: 15,
				DeviceEnergyPct:   5,
				OtherEnergyPct:    2,
			},
		},
		adPeriod: &provider.ADPeriodData{
			VID: "VID1",
			DayData: []provider.ADPeriodPoint{
				{Date: "12.02", HumanMileageKM: 33, ADMileageKM: 12, TotalMileageKM: 45, ADMileagePct: 27},
				{Date: "12.20", HumanMileageKM: 10, ADMileageKM: 30, TotalMileageKM: 0, ADMileagePct: 75},
			},
			MonthData: []provider.ADPeriodPoint{
				{Date: "2026.11", HumanMileageKM: 864, ADMileageKM: 255, TotalMileageKM: 1119, ADMileagePct: 23},
			},
		},
	}

	tNow := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	r := NewRunner(store, cloud, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), Config{
		Now: func() time.Time { return tNow },
	})
	if err := r.SyncHistoryOnce(context.Background()); err != nil {
		t.Fatalf("SyncHistoryOnce failed: %v", err)
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.dailyAD) != 2 {
		t.Fatalf("expected 2 daily AD records, got %d (%+v)", len(store.dailyAD), store.dailyAD)
	}
	if store.dailyAD[0].StatDate.Format("2006-01-02") != "2026-12-02" || store.dailyAD[0].ADMileageKM != 12 {
		t.Fatalf("unexpected first daily AD record: %+v", store.dailyAD[0])
	}
	if store.dailyAD[1].TotalMileageKM != 40 {
		t.Fatalf("expected derived total mileage 40 when cloud returns 0, got %+v", store.dailyAD[1])
	}
	if _, ok := store.monthlyStats["2026-11"]; !ok {
		t.Fatalf("expected 2026-11 monthly stats stored, got %+v", store.monthlyStats)
	}
	dec := store.monthlyStats["2026-12"]
	if dec.OfficialADKM == nil || *dec.OfficialADKM != 42 {
		t.Fatalf("expected 2026-12 current month AD sum=42 from DayData, got %+v", dec)
	}
	if dec.DrivingEnergyPct == nil || *dec.DrivingEnergyPct != 78 {
		t.Fatalf("expected 2026-12 driving_energy_pct=78 preserved after DayData merge, got %+v", dec)
	}
}

func TestSyncCareEquitiesAndDailyMetrics(t *testing.T) {
	store := newMemStore()
	_, _ = store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "tok", CUserID: "cu"},
	)

	tNow := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	end := tNow.AddDate(1, 0, 0)
	cloud := &fakeCloud{
		vehicles: []provider.Vehicle{{VID: "VID1", Name: "Car1"}},
		reminders: []provider.ServiceReminder{
			{ReminderID: "rem-1", DueAt: tNow.AddDate(0, 0, 18), Title: "商业险到期提醒"},
		},
		equities: []provider.EquityPackage{
			{BenefitGroupID: "eq-1", Title: "整车质保", StatusText: "生效中", EndedAt: &end, ItemCount: 4},
		},
		adPeriod: &provider.ADPeriodData{
			VID: "VID1",
			DayData: []provider.ADPeriodPoint{
				{Date: "12.22", HumanMileageKM: 10, ADMileageKM: 25, TotalMileageKM: 35, ADMileagePct: 71},
			},
		},
	}

	var gotExtras CloudExtras
	r := NewRunner(store, cloud, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), Config{
		Now: func() time.Time { return tNow },
		OnCloudExtras: func(_ storage.VehicleRecord, ex CloudExtras) {
			gotExtras = ex
		},
	})
	if err := r.SyncHistoryOnce(context.Background()); err != nil {
		t.Fatalf("SyncHistoryOnce: %v", err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.reminders) != 1 || len(store.equities) != 1 || len(store.dailyMetrics) != 1 {
		t.Fatalf("expected 1 reminder/equity/dailyMetric, got rem=%d eq=%d dm=%d", len(store.reminders), len(store.equities), len(store.dailyMetrics))
	}
	if gotExtras.NextReminderDays == nil || *gotExtras.NextReminderDays != 18 {
		t.Fatalf("expected NextReminderDays=18, got %+v", gotExtras.NextReminderDays)
	}
	if gotExtras.ADTodayKM == nil || *gotExtras.ADTodayKM != 25 || gotExtras.ADMonthKM == nil || *gotExtras.ADMonthKM != 25 {
		t.Fatalf("expected ADTodayKM=25 ADMonthKM=25, got today=%v month=%v", gotExtras.ADTodayKM, gotExtras.ADMonthKM)
	}
	if len(store.otaVersions) != 1 || store.otaVersions[0] != "1.20.5" {
		t.Fatalf("expected OTA version 1.20.5 recorded, got %v", store.otaVersions)
	}
}

type slowHistoryCloud struct {
	fakeCloud
	started  chan struct{}
	release  chan struct{}
	syncHits atomic.Int32
}

func (s *slowHistoryCloud) ListTrips(_ context.Context, _ provider.ServiceSession, _, _ string) ([]provider.TripRecord, error) {
	if s.syncHits.Add(1) == 1 {
		close(s.started)
	}
	<-s.release
	return nil, nil
}

func TestRunnerSyncCoalescingAndNonBlockingPoll(t *testing.T) {
	store := newMemStore()
	acctID, _ := store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "tok", CUserID: "cu"},
	)
	_, _ = store.UpsertVehicle(context.Background(), acctID, provider.Vehicle{VID: "VID1", Name: "Car1"})

	cloud := &slowHistoryCloud{
		fakeCloud: fakeCloud{
			vehicles: []provider.Vehicle{{VID: "VID1", Name: "Car1"}},
			nextSnap: provider.TelemetrySnapshot{VID: "VID1", Gear: "D", ObservedAt: time.Now().UTC()},
		},
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	cfg := DefaultConfig()
	cfg.TickInterval = 25 * time.Millisecond
	cfg.HistorySyncInterval = 50 * time.Millisecond
	r := NewRunner(store, cloud, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), cfg)

	// Overlapping direct SyncHistoryOnce calls AND BackfillHistory must coalesce to 1 execution.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		_ = r.SyncHistoryOnce(context.Background())
	}()
	<-cloud.started
	go func() {
		defer wg.Done()
		_ = r.SyncHistoryOnce(context.Background())
	}()
	go func() {
		defer wg.Done()
		_, _ = r.BackfillHistory(context.Background())
	}()
	time.Sleep(30 * time.Millisecond)

	// Live PollOnce must proceed immediately while history sync is blocked.
	pollDone := make(chan error, 1)
	go func() { pollDone <- r.PollOnce(context.Background()) }()
	select {
	case perr := <-pollDone:
		if perr != nil {
			t.Fatalf("PollOnce error during slow sync: %v", perr)
		}
	case <-time.After(time.Second):
		t.Fatal("PollOnce was blocked by slow SyncHistoryOnce")
	}

	close(cloud.release)
	wg.Wait()
	if got := cloud.syncHits.Load(); got != 1 {
		t.Fatalf("expected overlapping SyncHistoryOnce+BackfillHistory calls to coalesce to 1, got %d", got)
	}

	// Conversely, SyncHistoryOnce must coalesce while BackfillHistory holds syncActive.
	bfStarted := make(chan struct{})
	bfRelease := make(chan struct{})
	r.syncActive.Store(true)
	go func() {
		close(bfStarted)
		<-bfRelease
		r.syncActive.Store(false)
	}()
	<-bfStarted
	if err := r.SyncHistoryOnce(context.Background()); err != nil {
		t.Fatalf("coalesced SyncHistoryOnce returned error: %v", err)
	}
	if got := cloud.syncHits.Load(); got != 1 {
		t.Fatalf("expected SyncHistoryOnce to coalesce while BackfillHistory active, got %d", got)
	}
	close(bfRelease)
}

func TestFetchDecryptedParkingPhotoRear(t *testing.T) {
	store := newMemStore()
	acctID, err := store.UpsertAccountWithCredentials(context.Background(),
		storage.AccountRecord{Label: "test", LoginMode: "shared", DeviceID: "dev1"},
		provider.AccountCredentials{PassToken: "pt", UserID: "u1", DeviceID: "dev1"},
		&provider.ServiceSession{ServiceToken: "tok", CUserID: "cu"},
	)
	if err != nil {
		t.Fatalf("UpsertAccountWithCredentials: %v", err)
	}
	vehID, err := store.UpsertVehicle(context.Background(), acctID, provider.Vehicle{VID: "V1", Name: "Car1"})
	if err != nil {
		t.Fatalf("UpsertVehicle: %v", err)
	}
	cloud := &fakeCloud{
		vehicles: []provider.Vehicle{{VID: "V1", Name: "Car1"}},
		photos: []provider.ParkingPhoto{
			{PictureType: "REAR", ObjectName: "rear_1.jpg", Timestamp: time.Now(), OriginFileSize: 100},
		},
	}
	r := NewRunner(store, cloud, engine.NewSleepSafeScheduler(engine.DefaultConfig()), vault.NewAccountLocker(), Config{})
	got, err := r.FetchDecryptedParkingPhoto(context.Background(), vehID, "REAR")
	if err != nil {
		t.Fatalf("FetchDecryptedParkingPhoto(REAR) failed: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("expected non-empty decrypted REAR photo bytes")
	}
}
