package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/logging"
	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/query"
	"github.com/mimate/mimate/internal/storage"
)

func TestSecurityHeadersAndBearerEnforcement(t *testing.T) {
	sched := engine.NewSleepSafeScheduler(engine.DefaultConfig())
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
		APIToken:      "ro-token",
		WakeToken:     "wake-token",
		EnableHTTPMCP: true,
	}, query.NewMockQuerier(), sched)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()

	// Security headers on /healthz
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rw.Code != http.StatusOK || rw.Header().Get("X-Frame-Options") != "DENY" || rw.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: code=%d headers=%v", rw.Code, rw.Header())
	}

	// /api/v1/vehicles requires Bearer APIToken.
	rw2 := httptest.NewRecorder()
	h.ServeHTTP(rw2, httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil))
	if rw2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rw2.Code)
	}

	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil)
	reqOK.Header.Set("Authorization", "Bearer ro-token")
	rw3 := httptest.NewRecorder()
	h.ServeHTTP(rw3, reqOK)
	if rw3.Code != http.StatusOK || !strings.Contains(rw3.Body.String(), "Demo SU7 Max") {
		t.Fatalf("expected 200 with vehicles, got %d: %s", rw3.Code, rw3.Body.String())
	}

	// wake-hint requires WakeToken (rejects APIToken when WakeToken differs).
	reqBadWake := httptest.NewRequest(http.MethodPost, "/api/v1/vehicles/1/wake-hint", nil)
	reqBadWake.Header.Set("Authorization", "Bearer ro-token")
	rw4 := httptest.NewRecorder()
	h.ServeHTTP(rw4, reqBadWake)
	if rw4.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using readonly token on wake-hint, got %d", rw4.Code)
	}

	// Transition vehicle 1 to Suspended and verify wake-hint wakes it.
	now := time.Now().UTC()
	sched.RecordObservation(1, now, engine.Observation{Gear: "P"})
	sched.RecordObservation(1, now.Add(6*time.Minute), engine.Observation{Gear: "P"})
	sched.RecordObservation(1, now.Add(20*time.Minute), engine.Observation{Gear: "P"})
	reqWake := httptest.NewRequest(http.MethodPost, "/api/v1/vehicles/1/wake-hint", nil)
	reqWake.Header.Set("Authorization", "Bearer wake-token")
	rw5 := httptest.NewRecorder()
	h.ServeHTTP(rw5, reqWake)
	if rw5.Code != http.StatusOK || !strings.Contains(rw5.Body.String(), `"collector_state":"Idle"`) {
		t.Fatalf("expected wake-hint to move to Idle, got %d: %s", rw5.Code, rw5.Body.String())
	}
}

func TestLoginRejectsMissingCSRF(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	form := url.Values{"username": {"admin"}, "password": {"strong-password-123"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rw := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rw, req)
	if rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing CSRF token, got %d", rw.Code)
	}
}

type fakeAdminStore struct {
	geofences    map[int64]storage.GeofenceRecord
	tariffs      map[int64]storage.TariffPlanRecord
	nextID       int64
	chargeID     int64
	chargeFee    float64
	points       bool
	recalcCount  int
	vehName      string
	vehCap       float64
	vehEnabled   bool
	accounts     []storage.AccountHealthRecord
	homeChargers []storage.HomeChargerAdminRecord
}

func newFakeAdminStore() *fakeAdminStore {
	return &fakeAdminStore{
		geofences: make(map[int64]storage.GeofenceRecord),
		tariffs:   make(map[int64]storage.TariffPlanRecord),
		nextID:    1,
	}
}

func (f *fakeAdminStore) ListGeofences(_ context.Context) ([]storage.GeofenceRecord, error) {
	var out []storage.GeofenceRecord
	for _, g := range f.geofences {
		out = append(out, g)
	}
	return out, nil
}
func (f *fakeAdminStore) CreateCircleGeofence(_ context.Context, name string, lat, lon, radiusM float64, tariffPlanID *int64) (int64, error) {
	id := f.nextID
	f.nextID++
	f.geofences[id] = storage.GeofenceRecord{ID: id, Name: name, Kind: "circle", CenterLat: lat, CenterLon: lon, RadiusMeters: radiusM, TariffPlanID: tariffPlanID}
	return id, nil
}
func (f *fakeAdminStore) UpdateGeofence(_ context.Context, id int64, name string, lat, lon, radiusM float64, tariffPlanID *int64) error {
	f.geofences[id] = storage.GeofenceRecord{ID: id, Name: name, Kind: "circle", CenterLat: lat, CenterLon: lon, RadiusMeters: radiusM, TariffPlanID: tariffPlanID}
	return nil
}
func (f *fakeAdminStore) DeleteGeofence(_ context.Context, id int64) error {
	delete(f.geofences, id)
	return nil
}
func (f *fakeAdminStore) ListTariffPlans(_ context.Context) ([]storage.TariffPlanRecord, error) {
	var out []storage.TariffPlanRecord
	for _, p := range f.tariffs {
		out = append(out, p)
	}
	return out, nil
}
func (f *fakeAdminStore) CreateTariffPlan(_ context.Context, name, currency, description string) (int64, error) {
	id := f.nextID
	f.nextID++
	f.tariffs[id] = storage.TariffPlanRecord{ID: id, Name: name, Currency: currency, Description: description}
	return id, nil
}
func (f *fakeAdminStore) AddTariffPeriod(_ context.Context, planID int64, label string, dayMask, startMin, endMin int, pricePerKWh float64) (int64, error) {
	p := f.tariffs[planID]
	id := f.nextID
	f.nextID++
	p.Periods = append(p.Periods, storage.TariffPeriodRecord{ID: id, PlanID: planID, Label: label, DayMask: dayMask, StartMinute: startMin, EndMinute: endMin, PricePerKWh: pricePerKWh})
	f.tariffs[planID] = p
	return id, nil
}
func (f *fakeAdminStore) DeleteTariffPeriod(_ context.Context, periodID int64) error {
	for pid, p := range f.tariffs {
		var next []storage.TariffPeriodRecord
		for _, pr := range p.Periods {
			if pr.ID != periodID {
				next = append(next, pr)
			}
		}
		p.Periods = next
		f.tariffs[pid] = p
	}
	return nil
}
func (f *fakeAdminStore) SaveTariffPlan(_ context.Context, plan storage.TariffPlanRecord) (int64, error) {
	id := plan.ID
	if id <= 0 {
		id = f.nextID
		f.nextID++
	}
	plan.ID = id
	for i := range plan.Periods {
		plan.Periods[i].ID = f.nextID
		plan.Periods[i].PlanID = id
		f.nextID++
	}
	for i := range plan.AnnualTiers {
		plan.AnnualTiers[i].ID = f.nextID
		plan.AnnualTiers[i].PlanID = id
		f.nextID++
	}
	f.tariffs[id] = plan
	return id, nil
}
func (f *fakeAdminStore) DeleteTariffPlan(_ context.Context, id int64) error {
	delete(f.tariffs, id)
	return nil
}
func (f *fakeAdminStore) UpdateTariffAnnualBase(_ context.Context, planID int64, baseKWh float64) error {
	p := f.tariffs[planID]
	p.AnnualTierBaseKWh = baseKWh
	f.tariffs[planID] = p
	return nil
}
func (f *fakeAdminStore) AddTariffAnnualTier(_ context.Context, planID int64, tierIndex int, label string, minKWh float64, maxKWh *float64, priceMode string, rate float64) (int64, error) {
	p := f.tariffs[planID]
	id := f.nextID
	f.nextID++
	p.AnnualTiers = append(p.AnnualTiers, storage.TariffAnnualTierRecord{ID: id, PlanID: planID, TierIndex: tierIndex, Label: label, MinKWh: minKWh, MaxKWh: maxKWh, PriceMode: priceMode, Rate: rate})
	f.tariffs[planID] = p
	return id, nil
}
func (f *fakeAdminStore) DeleteTariffAnnualTier(_ context.Context, tierID int64) error {
	for pid, p := range f.tariffs {
		var next []storage.TariffAnnualTierRecord
		for _, tr := range p.AnnualTiers {
			if tr.ID != tierID {
				next = append(next, tr)
			}
		}
		p.AnnualTiers = next
		f.tariffs[pid] = p
	}
	return nil
}
func (f *fakeAdminStore) ListHomeChargersAdmin(_ context.Context) ([]storage.HomeChargerAdminRecord, error) {
	return f.homeChargers, nil
}
func (f *fakeAdminStore) BindHomeChargerTariff(_ context.Context, chargerID int64, tariffPlanID *int64) error {
	for i := range f.homeChargers {
		if f.homeChargers[i].ID == chargerID {
			f.homeChargers[i].TariffPlanID = tariffPlanID
		}
	}
	return nil
}
func (f *fakeAdminStore) UpdateChargeManualCost(_ context.Context, chargeID int64, manualCost float64, pointsUsed bool) error {
	f.chargeID = chargeID
	f.chargeFee = manualCost
	f.points = pointsUsed
	return nil
}
func (f *fakeAdminStore) RecalculateEnrichment(_ context.Context) (storage.EnrichmentReport, error) {
	f.recalcCount++
	return storage.EnrichmentReport{TripsEnriched: 2, ChargesPriced: 1}, nil
}
func (f *fakeAdminStore) ListAccountsSummary(_ context.Context) ([]storage.AccountHealthRecord, error) {
	return f.accounts, nil
}
func (f *fakeAdminStore) DeleteAccount(_ context.Context, id int64) error {
	var next []storage.AccountHealthRecord
	for _, a := range f.accounts {
		if a.ID != id {
			next = append(next, a)
		}
	}
	f.accounts = next
	return nil
}
func (f *fakeAdminStore) UpdateVehicleSettings(_ context.Context, _ int64, displayName string, batteryCapacityKWh *float64, enabled bool) error {
	f.vehName = displayName
	if batteryCapacityKWh != nil {
		f.vehCap = *batteryCapacityKWh
	}
	f.vehEnabled = enabled
	return nil
}

func extractCSRF(t *testing.T, html string) string {
	t.Helper()
	re := regexp.MustCompile(`name="csrf_token" value="([a-f0-9]+)"`)
	m := re.FindStringSubmatch(html)
	if len(m) < 2 {
		t.Fatalf("csrf_token not found in HTML")
	}
	return m[1]
}

func TestAdminGeofenceTariffManualCostCSRF(t *testing.T) {
	sched := engine.NewSleepSafeScheduler(engine.DefaultConfig())
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), sched)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	admin := newFakeAdminStore()
	now := time.Now().UTC()
	admin.accounts = []storage.AccountHealthRecord{{ID: 1, Label: "MainAcct", LoginMode: "master", Status: "active", LastRenewedAt: &now}}
	syncCalled := make(chan struct{}, 1)
	srv.SetAdminStore(admin, func(_ context.Context) {
		select {
		case syncCalled <- struct{}{}:
		default:
		}
	})
	notifyCalls := 0
	srv.SetTestNotifier(func(_ context.Context) error {
		notifyCalls++
		return nil
	})
	h := srv.Handler()

	// 1. Unauthenticated POST must return 401.
	rwUnauth := httptest.NewRecorder()
	reqUnauth := httptest.NewRequest(http.MethodPost, "/admin/geofences", strings.NewReader("name=Home&center_lat=39.9&center_lon=116.3&radius_meters=150"))
	reqUnauth.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rwUnauth, reqUnauth)
	if rwUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated admin POST, got %d", rwUnauth.Code)
	}

	// 2. GET /login -> POST /login -> capture session cookie & index CSRF token.
	rwLoginGet := httptest.NewRecorder()
	h.ServeHTTP(rwLoginGet, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLoginGet.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLoginGet.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	loginForm := url.Values{
		"csrf_token": {loginCSRF},
		"username":   {"admin"},
		"password":   {"strong-password-123"},
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(loginForm.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLoginPost := httptest.NewRecorder()
	h.ServeHTTP(rwLoginPost, reqLogin)
	if rwLoginPost.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on login, got %d", rwLoginPost.Code)
	}
	var sessCookie *http.Cookie
	for _, c := range rwLoginPost.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatal("missing session cookie")
	}

	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.AddCookie(sessCookie)
	rwIdx := httptest.NewRecorder()
	h.ServeHTTP(rwIdx, reqIdx)
	if rwIdx.Code != http.StatusOK || !strings.Contains(rwIdx.Body.String(), "地理围栏") || !strings.Contains(rwIdx.Body.String(), "MainAcct") {
		t.Fatalf("expected admin index HTML with accounts & geofences, got %d", rwIdx.Code)
	}
	csrf := extractCSRF(t, rwIdx.Body.String())

	postForm := func(path string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(sessCookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		return rw
	}

	// 3. Invalid CSRF must return 403.
	if rw := postForm("/admin/geofences", url.Values{"csrf_token": {"bad"}, "name": {"Home"}, "center_lat": {"39.9"}, "center_lon": {"116.3"}, "radius_meters": {"150"}}); rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF, got %d", rw.Code)
	}

	// 4. Create tariff plan -> add period -> create geofence -> update manual charge cost -> trigger sync.
	if rw := postForm("/admin/tariffs", url.Values{"csrf_token": {csrf}, "name": {"Home TOU"}, "currency": {"CNY"}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("create tariff failed: %d %s", rw.Code, rw.Body.String())
	}
	if len(admin.tariffs) != 1 {
		t.Fatalf("expected 1 tariff plan, got %d", len(admin.tariffs))
	}
	if rw := postForm("/admin/tariffs/1/periods", url.Values{"csrf_token": {csrf}, "label": {"valley"}, "day_mask": {"127"}, "start_time": {"00:00"}, "end_time": {"07:00"}, "price_per_kwh": {"0.30"}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("add period failed: %d %s", rw.Code, rw.Body.String())
	}
	if len(admin.tariffs[1].Periods) != 1 || admin.tariffs[1].Periods[0].EndMinute != 420 {
		t.Fatalf("unexpected tariff periods: %+v", admin.tariffs[1].Periods)
	}
	if rw := postForm("/admin/geofences", url.Values{"csrf_token": {csrf}, "name": {"Home"}, "center_lat": {"39.9"}, "center_lon": {"116.3"}, "radius_meters": {"150"}, "tariff_plan_id": {"1"}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("create geofence failed: %d %s", rw.Code, rw.Body.String())
	}
	if len(admin.geofences) != 1 {
		t.Fatalf("expected 1 geofence, got %d", len(admin.geofences))
	}
	if rw := postForm("/admin/charges/99/cost", url.Values{"csrf_token": {csrf}, "manual_cost": {"48.75"}, "points_used": {"on"}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("update charge cost failed: %d %s", rw.Code, rw.Body.String())
	}
	if admin.chargeID != 99 || admin.chargeFee != 48.75 || !admin.points {
		t.Fatalf("unexpected manual charge cost state: id=%d fee=%v points=%v", admin.chargeID, admin.chargeFee, admin.points)
	}
	if rw := postForm("/admin/sync", url.Values{"csrf_token": {csrf}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("trigger sync failed: %d", rw.Code)
	}
	select {
	case <-syncCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for admin sync trigger")
	}

	// 5. CSRF-protected recalculate enrichment endpoint.
	if rw := postForm("/admin/recalculate", url.Values{"csrf_token": {"bad"}}); rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF on recalculate, got %d", rw.Code)
	}
	if rw := postForm("/admin/recalculate", url.Values{"csrf_token": {csrf}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("recalculate failed: %d %s", rw.Code, rw.Body.String())
	}
	if admin.recalcCount != 1 {
		t.Fatalf("expected recalcCount=1, got %d", admin.recalcCount)
	}

	// 6. CSRF-protected one-click test notification endpoint.
	if rw := postForm("/admin/notify-test", url.Values{"csrf_token": {"bad"}}); rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF on notify-test, got %d", rw.Code)
	}
	if rw := postForm("/admin/notify-test", url.Values{"csrf_token": {csrf}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("notify-test failed: %d %s", rw.Code, rw.Body.String())
	}
	if notifyCalls != 1 {
		t.Fatalf("expected notifyCalls=1, got %d", notifyCalls)
	}

	// 7. CSRF-protected vehicle settings update.
	if rw := postForm("/admin/vehicles/1/settings", url.Values{"csrf_token": {"bad"}, "display_name": {"X"}}); rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF on vehicle settings, got %d", rw.Code)
	}
	if rw := postForm("/admin/vehicles/1/settings", url.Values{"csrf_token": {csrf}, "display_name": {"YU7 Max"}, "battery_capacity_kwh": {"101.7"}, "enabled": {"on"}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("update vehicle settings failed: %d %s", rw.Code, rw.Body.String())
	}
	if admin.vehName != "YU7 Max" || admin.vehCap != 101.7 || !admin.vehEnabled {
		t.Fatalf("unexpected vehicle settings state: name=%q cap=%v enabled=%v", admin.vehName, admin.vehCap, admin.vehEnabled)
	}

	// 8. CSRF-protected account deletion.
	if rw := postForm("/admin/accounts/1/delete", url.Values{"csrf_token": {"bad"}}); rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF on delete account, got %d", rw.Code)
	}
	if rw := postForm("/admin/accounts/1/delete", url.Values{"csrf_token": {csrf}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("delete account failed: %d", rw.Code)
	}
	if len(admin.accounts) != 0 {
		t.Fatalf("expected account removed, remaining=%d", len(admin.accounts))
	}
}

func TestV05ReadOnlyAPIEndpoints(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
		APIToken:      "ro-token",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/v1/maintenance", "CABIN_AIR_FILTER"},
		{"/api/v1/home-chargers", "Demo Home Wallbox"},
		{"/api/v1/ad-progress", "total_mileage_km"},
		{"/api/v1/events", "OTA 1.20.0"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("Authorization", "Bearer ro-token")
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), tc.want) {
			t.Fatalf("GET %s: code=%d body=%s", tc.path, rw.Code, rw.Body.String())
		}
	}
}

type fakeOnboarder struct {
	startedUser    string
	startedProfile string
	verifiedCID    string
	verifiedSMS    string
	importedUID    string
	importedProf   string
	qrStarted      bool
	qrMobileID     string
	qrStatus       provider.QRLoginStatus
}

func (f *fakeOnboarder) StartQRLogin(_ context.Context, _, _, deviceProfile, _, mobileID string) (provider.QRLoginStatus, error) {
	f.qrStarted = true
	f.startedProfile = deviceProfile
	f.qrMobileID = mobileID
	f.qrStatus = provider.QRLoginStatus{
		ID:        "qr_test_1",
		Status:    "pending",
		QRDataURI: "data:image/png;base64,iVBORw0KGgo=",
		Tips:      "scan me",
	}
	return f.qrStatus, nil
}
func (f *fakeOnboarder) GetQRLoginStatus(id string) (provider.QRLoginStatus, bool) {
	if id != f.qrStatus.ID {
		return provider.QRLoginStatus{}, false
	}
	return f.qrStatus, true
}
func (f *fakeOnboarder) StartSMSLogin(_ context.Context, username, _, _, _, deviceProfile string) (string, bool, int, error) {
	f.startedUser = username
	f.startedProfile = deviceProfile
	return "cid_abc123", true, 0, nil
}
func (f *fakeOnboarder) VerifySMSLogin(_ context.Context, challengeID, smsCode string) (int, error) {
	f.verifiedCID = challengeID
	f.verifiedSMS = smsCode
	return 1, nil
}
func (f *fakeOnboarder) ImportCredentials(_ context.Context, _, _, deviceProfile, userID, _, _, _, _ string) (int, error) {
	f.importedUID = userID
	f.importedProf = deviceProfile
	return 2, nil
}

func TestAdminAccountOnboardingSMSAndImportCSRF(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ob := &fakeOnboarder{}
	srv.SetAdminStore(newFakeAdminStore(), nil)
	srv.SetAccountOnboarder(ob)
	h := srv.Handler()

	// Login to obtain session cookie & CSRF.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	if !strings.Contains(rwLG.Body.String(), "/assets/app.css?v="+srv.assetVer) || !strings.Contains(rwLG.Body.String(), "/assets/app.js?v="+srv.assetVer) {
		t.Fatalf("expected cache-busted asset URLs with ?v=%s in login.html", srv.assetVer)
	}
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}

	getIndex := func() string {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(sessCookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		return rw.Body.String()
	}
	postForm := func(path string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(sessCookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		return rw
	}

	indexHTML := getIndex()
	if !strings.Contains(indexHTML, "/assets/app.css?v="+srv.assetVer) || !strings.Contains(indexHTML, "/assets/theme.js?v="+srv.assetVer) {
		t.Fatalf("expected cache-busted asset URLs with ?v=%s in index.html", srv.assetVer)
	}
	if strings.Contains(indexHTML, `fieldset class="field form-grid-wide group"`) {
		t.Fatal("regression: fieldset must not carry .field class inside .form-grid (causes overlap)")
	}
	csrf := extractCSRF(t, indexHTML)

	// Reject bad CSRF.
	if rw := postForm("/admin/accounts/login-start", url.Values{"csrf_token": {"bad"}, "username": {"u"}, "password": {"p"}}); rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF on login-start, got %d", rw.Code)
	}

	// Step 1: start SMS login -> session gains PendingLoginID and UI shows SMS verify form.
	if rw := postForm("/admin/accounts/login-start", url.Values{"csrf_token": {csrf}, "username": {"13800138000"}, "password": {"pw"}, "label": {"Car"}, "login_mode": {"master"}, "device_profile": {"ipad"}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("login-start failed: %d", rw.Code)
	}
	if ob.startedUser != "13800138000" || ob.startedProfile != "ipad" {
		t.Fatalf("expected startedUser/profile recorded, got %q/%q", ob.startedUser, ob.startedProfile)
	}
	if !strings.Contains(getIndex(), "cid_abc123") {
		t.Fatal("expected pending challenge id rendered in index HTML")
	}

	// Step 2: verify SMS code.
	if rw := postForm("/admin/accounts/login-verify", url.Values{"csrf_token": {csrf}, "challenge_id": {"cid_abc123"}, "sms_code": {"654321"}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("login-verify failed: %d", rw.Code)
	}
	if ob.verifiedCID != "cid_abc123" || ob.verifiedSMS != "654321" {
		t.Fatalf("unexpected verify call: cid=%q code=%q", ob.verifiedCID, ob.verifiedSMS)
	}

	// Step 3: direct credential import.
	if rw := postForm("/admin/accounts/import", url.Values{"csrf_token": {csrf}, "user_id": {"u999"}, "pass_token": {"pt_xyz"}, "device_profile": {"ios"}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("accounts/import failed: %d", rw.Code)
	}
	if ob.importedUID != "u999" || ob.importedProf != "ios" {
		t.Fatalf("expected importedUID=u999 profile=ios, got %q/%q", ob.importedUID, ob.importedProf)
	}

	// Step 4: official QR login start + status endpoint.
	if rw := postForm("/admin/accounts/qr-start", url.Values{"csrf_token": {"bad"}}); rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF on qr-start, got %d", rw.Code)
	}
	if rw := postForm("/admin/accounts/qr-start", url.Values{"csrf_token": {csrf}, "label": {"QR"}, "login_mode": {"master"}, "device_profile": {"android"}, "mobile_id": {"MID-SLOT"}}); rw.Code != http.StatusSeeOther {
		t.Fatalf("accounts/qr-start failed: %d", rw.Code)
	}
	if !ob.qrStarted || ob.qrMobileID != "MID-SLOT" {
		t.Fatalf("expected qrStarted=true mobileId=MID-SLOT, got %v/%q", ob.qrStarted, ob.qrMobileID)
	}
	if !strings.Contains(getIndex(), "data:image/png;base64,iVBORw0KGgo=") {
		t.Fatal("expected QR PNG data URI rendered in index HTML")
	}
	reqQS := httptest.NewRequest(http.MethodGet, "/admin/accounts/qr-status?id=qr_test_1", nil)
	reqQS.AddCookie(sessCookie)
	rwQS := httptest.NewRecorder()
	h.ServeHTTP(rwQS, reqQS)
	if rwQS.Code != http.StatusOK || !strings.Contains(rwQS.Body.String(), `"status":"pending"`) {
		t.Fatalf("unexpected qr-status response: %d %s", rwQS.Code, rwQS.Body.String())
	}
}

type fakeSettingsManager struct {
	cur     storage.RuntimeSettings
	lastUpd storage.RuntimeSettingsUpdate
	calls   int
	setURL  func(string)
}

func (f *fakeSettingsManager) LoadSettings(_ context.Context) (storage.RuntimeSettings, error) {
	return f.cur.Redacted(), nil
}

func (f *fakeSettingsManager) SaveAndApplySettings(_ context.Context, upd storage.RuntimeSettingsUpdate) ([]string, error) {
	f.calls++
	f.lastUpd = upd
	f.cur = upd.Settings
	if f.setURL != nil && upd.Settings.GrafanaURL != "" {
		f.setURL(upd.Settings.GrafanaURL)
	}
	if upd.ClearBarkURL {
		f.cur.BarkURL = ""
	}
	if upd.ClearWebhookSecret {
		f.cur.WebhookSecret = ""
	}
	if upd.ClearMQTTPassword {
		f.cur.MQTTPassword = ""
	}
	if upd.ClearAPIToken {
		f.cur.APIToken = ""
	}
	if upd.ClearWakeToken {
		f.cur.WakeToken = ""
	}
	f.cur.HasBarkURL = f.cur.BarkURL != ""
	f.cur.HasWebhookSecret = f.cur.WebhookSecret != ""
	f.cur.HasMQTTPassword = f.cur.MQTTPassword != ""
	f.cur.HasAPIToken = f.cur.APIToken != ""
	f.cur.HasWakeToken = f.cur.WakeToken != ""
	return nil, nil
}

func TestAdminSettingsCSRFAndHotApply(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
		GrafanaURL:    "http://old-grafana:3000",
	}, query.NewMockQuerier(), engine.NewSleepSafeScheduler(engine.DefaultConfig()))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	fsm := &fakeSettingsManager{
		cur: storage.RuntimeSettings{
			GrafanaURL:          "http://old-grafana:3000",
			IdleToSleepMinutes:  5,
			SleepPendingMinutes: 12,
			BarkURL:             "https://api.day.app/bark-secret-key",
			WebhookSecret:       "wh-super-secret",
			MQTTPassword:        "mqtt-super-pass",
			HasBarkURL:          true,
			HasWebhookSecret:    true,
			HasMQTTPassword:     true,
		},
		setURL: srv.SetGrafanaURL,
	}
	srv.SetAdminStore(newFakeAdminStore(), nil)
	srv.SetSettingsManager(fsm)
	h := srv.Handler()

	// Unauthenticated POST must return 401.
	rwUnauth := httptest.NewRecorder()
	h.ServeHTTP(rwUnauth, httptest.NewRequest(http.MethodPost, "/admin/settings", nil))
	if rwUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without session, got %d", rwUnauth.Code)
	}

	// Authenticate.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}

	getIndex := func() string {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(sessCookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		return rw.Body.String()
	}
	body := getIndex()
	// Secrets MUST NEVER be echoed in rendered HTML.
	for _, secret := range []string{"bark-secret-key", "wh-super-secret", "mqtt-super-pass"} {
		if strings.Contains(body, secret) {
			t.Fatalf("rendered admin HTML leaked secret %q", secret)
		}
	}
	csrf := extractCSRF(t, body)

	postForm := func(vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/admin/settings", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(sessCookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		return rw
	}

	// Bad CSRF rejected with 403.
	if rw := postForm(url.Values{"csrf_token": {"bad"}}); rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid CSRF, got %d", rw.Code)
	}

	// Valid settings update hot-applies Grafana URL and flags without exposing secrets.
	rw := postForm(url.Values{
		"csrf_token":              {csrf},
		"grafana_url":             {"http://nas.local:3000"},
		"quiet_hours":             {"00:00-06:00"},
		"safe_fallback_minutes":   {"0"},
		"idle_to_sleep_minutes":   {"4"},
		"sleep_pending_minutes":   {"10"},
		"mqtt_broker":             {"tcp://mqtt.local:1883"},
		"enable_climate_control":  {"on"},
		"enable_charging_control": {"on"},
		"bark_url":                {"https://api.day.app/new-bark-secret"},
		"bark_icon":               {"https://example.com/mimate.png"},
		"webhook_secret":          {"new-wh-secret"},
		"mqtt_password":           {"new-mqtt-pass"},
		"wake_token":              {"new-wake-secret"},
	})
	if rw.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on valid settings POST, got %d", rw.Code)
	}
	if fsm.calls != 1 || fsm.lastUpd.Settings.QuietHours != "00:00-06:00" || !fsm.lastUpd.Settings.EnableClimateControl || !fsm.lastUpd.Settings.EnableChargingControl {
		t.Fatalf("unexpected settings update: calls=%d upd=%+v", fsm.calls, fsm.lastUpd)
	}
	if fsm.lastUpd.Settings.BarkIcon != "https://example.com/mimate.png" || fsm.lastUpd.Settings.WakeToken != "new-wake-secret" {
		t.Fatalf("expected bark_icon & wake_token preserved in update, got icon=%q wake=%q", fsm.lastUpd.Settings.BarkIcon, fsm.lastUpd.Settings.WakeToken)
	}

	after := getIndex()
	if !strings.Contains(after, "http://nas.local:3000") || !strings.Contains(after, "https://example.com/mimate.png") {
		t.Fatal("expected updated Grafana URL & BarkIcon reflected immediately in GET /")
	}
	for _, secret := range []string{"new-bark-secret", "new-wh-secret", "new-mqtt-pass", "new-wake-secret"} {
		if strings.Contains(after, secret) {
			t.Fatalf("rendered HTML leaked updated secret %q", secret)
		}
	}

	// Generate one-click Wake Token via CSRF-protected POST and verify dynamic clear.
	reqGen := httptest.NewRequest(http.MethodPost, "/admin/wake-token/generate", strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
	reqGen.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqGen.AddCookie(sessCookie)
	rwGen := httptest.NewRecorder()
	h.ServeHTTP(rwGen, reqGen)
	if rwGen.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on wake-token generate, got %d", rwGen.Code)
	}
	genTok := srv.wakeToken()
	if genTok == "" || !strings.Contains(getIndex(), genTok) {
		t.Fatal("expected newly generated wake token displayed once on GET /")
	}
	srv.SetWakeToken("")
	reqWakeCleared := httptest.NewRequest(http.MethodPost, "/api/v1/vehicles/1/wake-hint", nil)
	reqWakeCleared.Header.Set("Authorization", "Bearer "+genTok)
	rwWakeCleared := httptest.NewRecorder()
	h.ServeHTTP(rwWakeCleared, reqWakeCleared)
	if rwWakeCleared.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 after clearing wake token, got %d", rwWakeCleared.Code)
	}
}

func TestEmbeddedAssetsAndStrictCSP(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()

	cases := []struct {
		path string
		want string
	}{
		{"/assets/app.css", "text/css"},
		{"/assets/theme.js", "text/javascript"},
		{"/assets/app.js", "text/javascript"},
	}
	for _, tc := range cases {
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rw.Code != http.StatusOK || !strings.Contains(rw.Header().Get("Content-Type"), tc.want) {
			t.Fatalf("asset %s failed: code=%d ct=%q", tc.path, rw.Code, rw.Header().Get("Content-Type"))
		}
	}

	// Unknown asset path must 404.
	rw404 := httptest.NewRecorder()
	h.ServeHTTP(rw404, httptest.NewRequest(http.MethodGet, "/assets/secret.txt", nil))
	if rw404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown asset, got %d", rw404.Code)
	}

	// Strict CSP without unsafe-inline + color-scheme meta on /login.
	rwLogin := httptest.NewRecorder()
	h.ServeHTTP(rwLogin, httptest.NewRequest(http.MethodGet, "/login", nil))
	csp := rwLogin.Header().Get("Content-Security-Policy")
	if strings.Contains(csp, "unsafe-inline") || !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "img-src 'self' data:;") || strings.Contains(csp, "openstreetmap.org") {
		t.Fatalf("expected strict same-origin CSP without unsafe-inline or external tile hosts, got %q", csp)
	}
	if !strings.Contains(rwLogin.Body.String(), `<meta name="color-scheme" content="light dark">`) {
		t.Fatal("missing color-scheme meta tag on /login")
	}
}

func TestGeofenceMapPickerAndChargeShortcut(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.SetAdminStore(newFakeAdminStore(), nil)
	sm := &fakeSettingsManager{cur: storage.RuntimeSettings{GeocodingEnabled: true, NominatimURL: "https://nominatim.openstreetmap.org"}}
	srv.SetSettingsManager(sm)
	h := srv.Handler()

	// Login to obtain session cookie & CSRF.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatal("missing session cookie")
	}

	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.AddCookie(sessCookie)
	rwIdx := httptest.NewRecorder()
	h.ServeHTTP(rwIdx, reqIdx)
	body := rwIdx.Body.String()
	for _, want := range []string{`id="geofence-map"`, `data-map-init=`, `data-pick-geofence`, `name="geocoding_enabled"`, `name="nominatim_url"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %s in GET / HTML", want)
		}
	}
	csrf := extractCSRF(t, body)

	reqSave := httptest.NewRequest(http.MethodPost, "/admin/settings", strings.NewReader(url.Values{
		"csrf_token":        {csrf},
		"geocoding_enabled": {"on"},
		"nominatim_url":     {"http://192.168.1.50:8080"},
	}.Encode()))
	reqSave.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqSave.AddCookie(sessCookie)
	rwSave := httptest.NewRecorder()
	h.ServeHTTP(rwSave, reqSave)
	if rwSave.Code != http.StatusSeeOther || !sm.lastUpd.Settings.GeocodingEnabled || sm.lastUpd.Settings.NominatimURL != "http://192.168.1.50:8080" {
		t.Fatalf("unexpected geocoding settings save: code=%d enabled=%v url=%q", rwSave.Code, sm.lastUpd.Settings.GeocodingEnabled, sm.lastUpd.Settings.NominatimURL)
	}
}

func TestAdminLogsEndpointAndLevelCSRF(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	rb := logging.NewRingBuffer(50, slog.LevelInfo)
	rb.Append(logging.Entry{
		Time:    "2026-12-22 12:30:00",
		Level:   "INFO",
		Module:  "onboard",
		Message: "onboard_qr_start",
		Attrs:   map[string]string{"profile": "android", "pass_token": "[REDACTED]"},
	})
	srv.SetLogBuffer(rb)
	h := srv.Handler()

	// 1. Unauthenticated GET /admin/logs must return 401.
	rwUnauth := httptest.NewRecorder()
	h.ServeHTTP(rwUnauth, httptest.NewRequest(http.MethodGet, "/admin/logs", nil))
	if rwUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without session, got %d", rwUnauth.Code)
	}

	// 2. Login to obtain session cookie & CSRF.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatal("missing session cookie")
	}

	// 3. GET / renders tab-logs and 运行日志.
	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.AddCookie(sessCookie)
	rwIdx := httptest.NewRecorder()
	h.ServeHTTP(rwIdx, reqIdx)
	if rwIdx.Code != http.StatusOK || !strings.Contains(rwIdx.Body.String(), "tab-logs") || !strings.Contains(rwIdx.Body.String(), "运行日志") {
		t.Fatalf("expected tab-logs and 运行日志 in GET /, got %d", rwIdx.Code)
	}
	csrf := extractCSRF(t, rwIdx.Body.String())

	// 4. Authenticated GET /admin/logs returns redacted entries.
	reqLogs := httptest.NewRequest(http.MethodGet, "/admin/logs?level=all&limit=50", nil)
	reqLogs.AddCookie(sessCookie)
	rwLogs := httptest.NewRecorder()
	h.ServeHTTP(rwLogs, reqLogs)
	if rwLogs.Code != http.StatusOK || !strings.Contains(rwLogs.Body.String(), "onboard_qr_start") || !strings.Contains(rwLogs.Body.String(), "[REDACTED]") {
		t.Fatalf("unexpected /admin/logs response: %d %s", rwLogs.Code, rwLogs.Body.String())
	}

	// 5. POST /admin/logs/level rejects missing/bad CSRF and accepts valid CSRF.
	reqBad := httptest.NewRequest(http.MethodPost, "/admin/logs/level", strings.NewReader(url.Values{
		"csrf_token": {"bad"}, "level": {"debug"},
	}.Encode()))
	reqBad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqBad.AddCookie(sessCookie)
	rwBad := httptest.NewRecorder()
	h.ServeHTTP(rwBad, reqBad)
	if rwBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF on /admin/logs/level, got %d", rwBad.Code)
	}

	reqOK := httptest.NewRequest(http.MethodPost, "/admin/logs/level", strings.NewReader(url.Values{
		"csrf_token": {csrf}, "level": {"debug"},
	}.Encode()))
	reqOK.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqOK.AddCookie(sessCookie)
	rwOK := httptest.NewRecorder()
	h.ServeHTTP(rwOK, reqOK)
	if rwOK.Code != http.StatusSeeOther || rb.Level() != "debug" {
		t.Fatalf("expected 303 and level=debug, got code=%d level=%q", rwOK.Code, rb.Level())
	}
}

type fakePhotoProvider struct{}

func (fakePhotoProvider) ListVehicleParkingPhotos(_ context.Context, _ int64) ([]provider.ParkingPhoto, error) {
	return []provider.ParkingPhoto{
		{PictureType: "OVERHEAD", ObjectName: "obj-1", OriginFileSize: 12345, Timestamp: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)},
		{PictureType: "REAR", ObjectName: "obj-2", OriginFileSize: 23456, Timestamp: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)},
	}, nil
}

func (fakePhotoProvider) FetchDecryptedParkingPhoto(_ context.Context, _ int64, picType string) ([]byte, error) {
	if picType == "OVERHEAD" || picType == "REAR" {
		return []byte{0xFF, 0xD8, 0xFF, 0xE0}, nil
	}
	return nil, errors.New("not found")
}

func TestV17APIsPhotosReportAndHATabs(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
		APIToken:      "test-api-token",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.SetParkingPhotoProvider(fakePhotoProvider{})
	h := srv.Handler()

	// 1. Read-only Bearer APIs return 200 with expected JSON tokens.
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/v1/daily-ad", "ad_mileage_km"},
		{"/api/v1/care", "rem-demo-1"},
		{"/api/v1/configs", "config_1"},
		{"/api/v1/report", "estimated_savings_rmb"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("Authorization", "Bearer test-api-token")
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), tc.want) {
			t.Fatalf("%s failed: code=%d body=%s", tc.path, rw.Code, rw.Body.String())
		}
	}

	// 2. Authenticate session and inspect /, photo list, and JPEG preview.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}

	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.AddCookie(sessCookie)
	rwIdx := httptest.NewRecorder()
	h.ServeHTTP(rwIdx, reqIdx)
	body := rwIdx.Body.String()
	for _, want := range []string{"tab-report", "用车报告", "tab-ha", "HA 集成", "data-load-photos=", "photo-gallery-shell", `id="photo-lightbox"`, `closedby="any"`, "ha-lovelace-yaml", "report-md"} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in GET / HTML", want)
		}
	}
	if strings.Contains(body, "onclick=") || strings.Contains(body, `style="`) {
		t.Fatal("GET / HTML must not contain inline onclick/style attributes (strict CSP)")
	}

	reqList := httptest.NewRequest(http.MethodGet, "/admin/vehicles/1/parking-photos", nil)
	reqList.AddCookie(sessCookie)
	rwList := httptest.NewRecorder()
	h.ServeHTTP(rwList, reqList)
	if rwList.Code != http.StatusOK || !strings.Contains(rwList.Body.String(), "OVERHEAD") {
		t.Fatalf("parking photo list failed: %d %s", rwList.Code, rwList.Body.String())
	}
	if strings.Contains(strings.ToLower(rwList.Body.String()), "secret") || strings.Contains(strings.ToLower(rwList.Body.String()), "download_uri") {
		t.Fatalf("secret or signed URL leaked in parking photo list: %s", rwList.Body.String())
	}

	for _, picType := range []string{"OVERHEAD", "REAR"} {
		reqImg := httptest.NewRequest(http.MethodGet, "/admin/vehicles/1/parking-photos/"+picType, nil)
		reqImg.AddCookie(sessCookie)
		rwImg := httptest.NewRecorder()
		h.ServeHTTP(rwImg, reqImg)
		if rwImg.Code != http.StatusOK || rwImg.Header().Get("Content-Type") != "image/jpeg" || !strings.Contains(rwImg.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("parking photo %s failed: code=%d ct=%q cc=%q", picType, rwImg.Code, rwImg.Header().Get("Content-Type"), rwImg.Header().Get("Cache-Control"))
		}
	}
}

func TestAdminMapTileProxyAndCaching(t *testing.T) {
	hits := 0
	var gotUA string
	fakeOSM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A})
	}))
	defer fakeOSM.Close()

	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.tileBaseURL = fakeOSM.URL
	h := srv.Handler()

	// Unauthenticated request rejected.
	rw401 := httptest.NewRecorder()
	h.ServeHTTP(rw401, httptest.NewRequest(http.MethodGet, "/admin/map-tiles/15/26980/12412.png", nil))
	if rw401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without session, got %d", rw401.Code)
	}

	// Login to get session cookie.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}

	// First request -> MISS from upstream with compliant User-Agent.
	req1 := httptest.NewRequest(http.MethodGet, "/admin/map-tiles/15/26980/12412.png", nil)
	req1.AddCookie(sessCookie)
	rw1 := httptest.NewRecorder()
	h.ServeHTTP(rw1, req1)
	if rw1.Code != http.StatusOK || rw1.Header().Get("X-Tile-Cache") != "MISS" || !strings.Contains(gotUA, "MiMate/") {
		t.Fatalf("unexpected first tile response: code=%d cache=%q ua=%q", rw1.Code, rw1.Header().Get("X-Tile-Cache"), gotUA)
	}

	// Second request -> HIT from memory cache.
	req2 := httptest.NewRequest(http.MethodGet, "/admin/map-tiles/15/26980/12412.png", nil)
	req2.AddCookie(sessCookie)
	rw2 := httptest.NewRecorder()
	h.ServeHTTP(rw2, req2)
	if rw2.Code != http.StatusOK || rw2.Header().Get("X-Tile-Cache") != "HIT" || hits != 1 {
		t.Fatalf("expected cache HIT with 1 upstream fetch, got code=%d cache=%q hits=%d", rw2.Code, rw2.Header().Get("X-Tile-Cache"), hits)
	}

	// Out-of-range zoom rejected.
	reqBad := httptest.NewRequest(http.MethodGet, "/admin/map-tiles/99/0/0.png", nil)
	reqBad.AddCookie(sessCookie)
	rwBad := httptest.NewRecorder()
	h.ServeHTTP(rwBad, reqBad)
	if rwBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid zoom, got %d", rwBad.Code)
	}
}

func TestAdminAnnualTiersAndWallboxTariffCSRF(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	admin := newFakeAdminStore()
	pid, _ := admin.CreateTariffPlan(context.Background(), "Home TOU", "CNY", "")
	admin.homeChargers = []storage.HomeChargerAdminRecord{{ID: 9, Name: "Wallbox", Model: "7kW"}}
	srv.SetAdminStore(admin, nil)
	h := srv.Handler()

	// Login.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}

	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.AddCookie(sessCookie)
	rwIdx := httptest.NewRecorder()
	h.ServeHTTP(rwIdx, reqIdx)
	csrf := extractCSRF(t, rwIdx.Body.String())

	// Bind wallbox tariff.
	reqBind := httptest.NewRequest(http.MethodPost, "/admin/home-chargers/9/tariff", strings.NewReader(url.Values{
		"csrf_token": {csrf}, "tariff_plan_id": {strconv.FormatInt(pid, 10)},
	}.Encode()))
	reqBind.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqBind.AddCookie(sessCookie)
	rwBind := httptest.NewRecorder()
	h.ServeHTTP(rwBind, reqBind)
	if rwBind.Code != http.StatusSeeOther || admin.homeChargers[0].TariffPlanID == nil || *admin.homeChargers[0].TariffPlanID != pid {
		t.Fatalf("bind wallbox tariff failed: code=%d got=%v", rwBind.Code, admin.homeChargers[0].TariffPlanID)
	}

	// Update annual base kWh.
	reqBase := httptest.NewRequest(http.MethodPost, "/admin/tariffs/"+strconv.FormatInt(pid, 10)+"/base-kwh", strings.NewReader(url.Values{
		"csrf_token": {csrf}, "annual_tier_base_kwh": {"1200"},
	}.Encode()))
	reqBase.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqBase.AddCookie(sessCookie)
	rwBase := httptest.NewRecorder()
	h.ServeHTTP(rwBase, reqBase)
	if rwBase.Code != http.StatusSeeOther || admin.tariffs[pid].AnnualTierBaseKWh != 1200 {
		t.Fatalf("update annual base failed: code=%d got=%v", rwBase.Code, admin.tariffs[pid].AnnualTierBaseKWh)
	}

	// Add annual tier.
	reqTier := httptest.NewRequest(http.MethodPost, "/admin/tariffs/"+strconv.FormatInt(pid, 10)+"/tiers", strings.NewReader(url.Values{
		"csrf_token": {csrf}, "tier_index": {"2"}, "label": {"第二档"}, "min_kwh": {"2160"}, "max_kwh": {"4200"}, "price_mode": {"surcharge"}, "rate": {"0.05"},
	}.Encode()))
	reqTier.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqTier.AddCookie(sessCookie)
	rwTier := httptest.NewRecorder()
	h.ServeHTTP(rwTier, reqTier)
	if rwTier.Code != http.StatusSeeOther || len(admin.tariffs[pid].AnnualTiers) != 1 {
		t.Fatalf("add annual tier failed: code=%d tiers=%d", rwTier.Code, len(admin.tariffs[pid].AnnualTiers))
	}

	// Verify tariff plan & annual tier appear in GET / HTML and direct delete works.
	tid := admin.tariffs[pid].AnnualTiers[0].ID
	wantAction := "/admin/tariffs/" + strconv.FormatInt(pid, 10) + "/tiers/" + strconv.FormatInt(tid, 10) + "/delete"
	reqIdx2 := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx2.AddCookie(sessCookie)
	rwIdx2 := httptest.NewRecorder()
	h.ServeHTTP(rwIdx2, reqIdx2)
	if !strings.Contains(rwIdx2.Body.String(), "第二档") || !strings.Contains(rwIdx2.Body.String(), "data-edit-tariff=") {
		t.Fatalf("expected tariff modal edit payload in GET / HTML")
	}
	reqDel := httptest.NewRequest(http.MethodPost, wantAction, strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
	reqDel.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqDel.AddCookie(sessCookie)
	rwDel := httptest.NewRecorder()
	h.ServeHTTP(rwDel, reqDel)
	if rwDel.Code != http.StatusSeeOther || len(admin.tariffs[pid].AnnualTiers) != 0 {
		t.Fatalf("delete annual tier failed: code=%d tiers=%d", rwDel.Code, len(admin.tariffs[pid].AnnualTiers))
	}
}

func TestAdminModalsSaveTariffAndGeofenceCSRF(t *testing.T) {
	fakeAdmin := newFakeAdminStore()
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
		APIToken:      "tok",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.SetAdminStore(fakeAdmin, nil)
	h := srv.Handler()

	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}
	reqHome := httptest.NewRequest(http.MethodGet, "/", nil)
	reqHome.AddCookie(sessCookie)
	rwHome := httptest.NewRecorder()
	h.ServeHTTP(rwHome, reqHome)
	csrf := extractCSRF(t, rwHome.Body.String())

	// 1. Create tariff via modal save payload (23:00-00:00 -> 1380..1440, weekday mask=31).
	createPayload := `{"name":"家用峰谷","currency":"CNY","description":"测试","annual_tier_base_kwh":100,"periods":[{"label":"谷","day_mask":31,"start_time":"23:00","end_time":"00:00","price_per_kwh":0.30},{"label":"平","day_mask":96,"start_time":"00:00","end_time":"00:00","price_per_kwh":0.50}],"annual_tiers":[{"tier_index":1,"label":"第一档","min_kwh":0,"max_kwh":2160,"price_mode":"surcharge","rate":0}]}`
	reqBad := httptest.NewRequest(http.MethodPost, "/admin/tariffs/save", strings.NewReader(url.Values{"payload": {createPayload}}.Encode()))
	reqBad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqBad.AddCookie(sessCookie)
	rwBad := httptest.NewRecorder()
	h.ServeHTTP(rwBad, reqBad)
	if rwBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF on tariffs/save, got %d", rwBad.Code)
	}

	reqSave := httptest.NewRequest(http.MethodPost, "/admin/tariffs/save", strings.NewReader(url.Values{"csrf_token": {csrf}, "payload": {createPayload}}.Encode()))
	reqSave.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqSave.AddCookie(sessCookie)
	rwSave := httptest.NewRecorder()
	h.ServeHTTP(rwSave, reqSave)
	if rwSave.Code != http.StatusSeeOther || len(fakeAdmin.tariffs) != 1 {
		t.Fatalf("tariffs/save create failed: code=%d body=%s", rwSave.Code, rwSave.Body.String())
	}
	var pid int64
	for id, p := range fakeAdmin.tariffs {
		pid = id
		if len(p.Periods) != 2 || p.Periods[0].StartMinute != 1380 || p.Periods[0].EndMinute != 1440 || p.Periods[1].StartMinute != 0 || p.Periods[1].EndMinute != 1440 {
			t.Fatalf("unexpected parsed period windows: %+v", p.Periods)
		}
		if p.Periods[0].DayMask != 31 || p.Periods[1].DayMask != 96 {
			t.Fatalf("unexpected weekday masks: %+v", p.Periods)
		}
	}

	// 2. Edit tariff via modal save payload (replace periods & clear tiers).
	editPayload := `{"id":` + strconv.FormatInt(pid, 10) + `,"name":"家用峰谷已改","currency":"CNY","description":"","annual_tier_base_kwh":0,"periods":[{"label":"峰","day_mask":127,"start_time":"07:00","end_time":"23:00","price_per_kwh":0.65}],"annual_tiers":[]}`
	reqEdit := httptest.NewRequest(http.MethodPost, "/admin/tariffs/save", strings.NewReader(url.Values{"csrf_token": {csrf}, "payload": {editPayload}}.Encode()))
	reqEdit.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqEdit.AddCookie(sessCookie)
	rwEdit := httptest.NewRecorder()
	h.ServeHTTP(rwEdit, reqEdit)
	if rwEdit.Code != http.StatusSeeOther || fakeAdmin.tariffs[pid].Name != "家用峰谷已改" || len(fakeAdmin.tariffs[pid].Periods) != 1 || len(fakeAdmin.tariffs[pid].AnnualTiers) != 0 {
		t.Fatalf("tariffs/save edit failed: code=%d plan=%+v", rwEdit.Code, fakeAdmin.tariffs[pid])
	}

	// 3. Delete single tariff period.
	periodID := fakeAdmin.tariffs[pid].Periods[0].ID
	reqDelP := httptest.NewRequest(http.MethodPost, "/admin/tariffs/"+strconv.FormatInt(pid, 10)+"/periods/"+strconv.FormatInt(periodID, 10)+"/delete", strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
	reqDelP.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqDelP.AddCookie(sessCookie)
	rwDelP := httptest.NewRecorder()
	h.ServeHTTP(rwDelP, reqDelP)
	if rwDelP.Code != http.StatusSeeOther || len(fakeAdmin.tariffs[pid].Periods) != 0 {
		t.Fatalf("delete period failed: code=%d periods=%d", rwDelP.Code, len(fakeAdmin.tariffs[pid].Periods))
	}

	// 4. Create & update geofence via modal endpoint.
	reqGF := httptest.NewRequest(http.MethodPost, "/admin/geofences/save", strings.NewReader(url.Values{
		"csrf_token": {csrf}, "name": {"家"}, "center_lat": {"39.90"}, "center_lon": {"116.40"}, "radius_meters": {"150"},
	}.Encode()))
	reqGF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqGF.AddCookie(sessCookie)
	rwGF := httptest.NewRecorder()
	h.ServeHTTP(rwGF, reqGF)
	if rwGF.Code != http.StatusSeeOther || len(fakeAdmin.geofences) != 1 {
		t.Fatalf("geofences/save create failed: code=%d", rwGF.Code)
	}
	var gid int64
	for id := range fakeAdmin.geofences {
		gid = id
	}
	reqGFEdit := httptest.NewRequest(http.MethodPost, "/admin/geofences/save", strings.NewReader(url.Values{
		"csrf_token": {csrf}, "id": {strconv.FormatInt(gid, 10)}, "name": {"家里车位"}, "center_lat": {"39.91"}, "center_lon": {"116.41"}, "radius_meters": {"200"}, "tariff_plan_id": {strconv.FormatInt(pid, 10)},
	}.Encode()))
	reqGFEdit.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqGFEdit.AddCookie(sessCookie)
	rwGFEdit := httptest.NewRecorder()
	h.ServeHTTP(rwGFEdit, reqGFEdit)
	g := fakeAdmin.geofences[gid]
	if rwGFEdit.Code != http.StatusSeeOther || g.Name != "家里车位" || g.RadiusMeters != 200 || g.TariffPlanID == nil || *g.TariffPlanID != pid {
		t.Fatalf("geofences/save edit failed: code=%d fence=%+v", rwGFEdit.Code, g)
	}
}

type fakeStationProvider struct {
	summaries []provider.ChargingStationSummary
	detail    provider.ChargingStationDetail
}

func (f fakeStationProvider) SearchNearbyStations(_ context.Context, _, _ float64, _ string) ([]provider.ChargingStationSummary, error) {
	return f.summaries, nil
}
func (f fakeStationProvider) GetStationDetail(_ context.Context, _ string) (provider.ChargingStationDetail, error) {
	return f.detail, nil
}

func TestAdminStationsNearbyDetailAndFromStationCSRF(t *testing.T) {
	fakeAdmin := newFakeAdminStore()
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
		APIToken:      "tok",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.SetAdminStore(fakeAdmin, nil)
	srv.SetStationProvider(fakeStationProvider{
		summaries: []provider.ChargingStationSummary{{
			StationID:      "ST-SUPER-1",
			StationName:    "测试超充站",
			WGS84Lat:       39.8277,
			WGS84Lon:       116.2976,
			IsSupercharger: true,
			SuperMaxPower:  480,
		}},
		detail: provider.ChargingStationDetail{
			StationID:      "ST-SUPER-1",
			StationName:    "测试超充站",
			Operator:       "测试运营商",
			WGS84Lat:       39.8277,
			WGS84Lon:       116.2976,
			IsSupercharger: true,
			PricePeriods: []provider.StationPricePeriod{
				{Label: "谷", StartMinute: 0, EndMinute: 480, StartTime: "00:00", EndTime: "08:00", ElecFee: 0.4, ServiceFee: 0.2, TotalPrice: 0.6},
				{Label: "峰", StartMinute: 480, EndMinute: 1440, StartTime: "08:00", EndTime: "24:00", ElecFee: 0.9, ServiceFee: 0.3, TotalPrice: 1.2},
			},
		},
	})
	h := srv.Handler()

	// Unauthenticated request rejected.
	rwUnauth := httptest.NewRecorder()
	h.ServeHTTP(rwUnauth, httptest.NewRequest(http.MethodGet, "/admin/stations/nearby?lat=39.82&lon=116.29", nil))
	if rwUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth, got %d", rwUnauth.Code)
	}

	// Authenticate.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}
	reqHome := httptest.NewRequest(http.MethodGet, "/", nil)
	reqHome.AddCookie(sessCookie)
	rwHome := httptest.NewRecorder()
	h.ServeHTTP(rwHome, reqHome)
	csrf := extractCSRF(t, rwHome.Body.String())

	// 1. Nearby stations JSON.
	reqNear := httptest.NewRequest(http.MethodGet, "/admin/stations/nearby?lat=39.8277&lon=116.2976", nil)
	reqNear.AddCookie(sessCookie)
	rwNear := httptest.NewRecorder()
	h.ServeHTTP(rwNear, reqNear)
	if rwNear.Code != http.StatusOK || !strings.Contains(rwNear.Body.String(), "ST-SUPER-1") {
		t.Fatalf("nearby failed: code=%d body=%s", rwNear.Code, rwNear.Body.String())
	}

	// 2. Station detail JSON.
	reqDet := httptest.NewRequest(http.MethodGet, "/admin/stations/ST-SUPER-1/detail", nil)
	reqDet.AddCookie(sessCookie)
	rwDet := httptest.NewRecorder()
	h.ServeHTTP(rwDet, reqDet)
	if rwDet.Code != http.StatusOK || !strings.Contains(rwDet.Body.String(), `"total_price":1.2`) {
		t.Fatalf("detail failed: code=%d body=%s", rwDet.Code, rwDet.Body.String())
	}

	// 3. Create geofence + auto tariff without CSRF -> 403.
	reqBad := httptest.NewRequest(http.MethodPost, "/admin/geofences/from-station", strings.NewReader(url.Values{
		"station_id": {"ST-SUPER-1"},
	}.Encode()))
	reqBad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqBad.AddCookie(sessCookie)
	rwBad := httptest.NewRecorder()
	h.ServeHTTP(rwBad, reqBad)
	if rwBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", rwBad.Code)
	}

	// 4. Create geofence + auto tariff with CSRF -> 303 + creates plan, 2 periods, and geofence.
	reqCreate := httptest.NewRequest(http.MethodPost, "/admin/geofences/from-station", strings.NewReader(url.Values{
		"csrf_token":    {csrf},
		"station_id":    {"ST-SUPER-1"},
		"radius_meters": {"180"},
		"import_tariff": {"true"},
	}.Encode()))
	reqCreate.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqCreate.AddCookie(sessCookie)
	rwCreate := httptest.NewRecorder()
	h.ServeHTTP(rwCreate, reqCreate)
	if rwCreate.Code != http.StatusSeeOther {
		t.Fatalf("from-station expected 303, got %d: %s", rwCreate.Code, rwCreate.Body.String())
	}
	if len(fakeAdmin.tariffs) != 1 || len(fakeAdmin.geofences) != 1 {
		t.Fatalf("expected 1 tariff plan and 1 geofence, got tariffs=%+v fences=%+v", fakeAdmin.tariffs, fakeAdmin.geofences)
	}
	var plan storage.TariffPlanRecord
	for _, p := range fakeAdmin.tariffs {
		plan = p
	}
	if len(plan.Periods) != 2 {
		t.Fatalf("expected 2 tariff periods, got %+v", plan.Periods)
	}
	var fence storage.GeofenceRecord
	for _, g := range fakeAdmin.geofences {
		fence = g
	}
	if fence.TariffPlanID == nil || *fence.TariffPlanID != plan.ID {
		t.Fatalf("expected geofence bound to created tariff plan id=%d, got %v", plan.ID, fence.TariffPlanID)
	}
}

func TestAdminGenerateAPITokenAndDynamicBearerAuth(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), engine.NewSleepSafeScheduler(engine.DefaultConfig()))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	fsm := &fakeSettingsManager{}
	srv.SetAdminStore(newFakeAdminStore(), nil)
	srv.SetSettingsManager(fsm)
	h := srv.Handler()

	// Before generating token, /api/v1/vehicles returns 503.
	rwBefore := httptest.NewRecorder()
	h.ServeHTTP(rwBefore, httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil))
	if rwBefore.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 before token configured, got %d", rwBefore.Code)
	}

	// Authenticate admin session.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}

	rwIdx := httptest.NewRecorder()
	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.AddCookie(sessCookie)
	h.ServeHTTP(rwIdx, reqIdx)
	csrf := extractCSRF(t, rwIdx.Body.String())

	// Missing CSRF returns 403.
	reqNoCSRF := httptest.NewRequest(http.MethodPost, "/admin/api-token/generate", nil)
	reqNoCSRF.AddCookie(sessCookie)
	rwNoCSRF := httptest.NewRecorder()
	h.ServeHTTP(rwNoCSRF, reqNoCSRF)
	if rwNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", rwNoCSRF.Code)
	}

	// Generate token with CSRF.
	reqGen := httptest.NewRequest(http.MethodPost, "/admin/api-token/generate", strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
	reqGen.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqGen.AddCookie(sessCookie)
	rwGen := httptest.NewRecorder()
	h.ServeHTTP(rwGen, reqGen)
	if rwGen.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on token generation, got %d", rwGen.Code)
	}
	tok := fsm.cur.APIToken
	if tok == "" {
		t.Fatal("expected generated API token saved in settings")
	}

	// Token appears once on next GET /, then disappears on subsequent GET /.
	rwOnce := httptest.NewRecorder()
	reqOnce := httptest.NewRequest(http.MethodGet, "/", nil)
	reqOnce.AddCookie(sessCookie)
	h.ServeHTTP(rwOnce, reqOnce)
	if !strings.Contains(rwOnce.Body.String(), tok) {
		t.Fatal("expected generated API token rendered once on index")
	}
	rwTwice := httptest.NewRecorder()
	reqTwice := httptest.NewRequest(http.MethodGet, "/", nil)
	reqTwice.AddCookie(sessCookie)
	h.ServeHTTP(rwTwice, reqTwice)
	if strings.Contains(rwTwice.Body.String(), tok) {
		t.Fatal("expected generated API token cleared after single display")
	}

	// Dynamic Bearer auth accepts new token and rejects wrong token.
	reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil)
	reqBad.Header.Set("Authorization", "Bearer wrong")
	rwBad := httptest.NewRecorder()
	h.ServeHTTP(rwBad, reqBad)
	if rwBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d", rwBad.Code)
	}
	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil)
	reqOK.Header.Set("Authorization", "Bearer "+tok)
	rwOK := httptest.NewRecorder()
	h.ServeHTTP(rwOK, reqOK)
	if rwOK.Code != http.StatusOK {
		t.Fatalf("expected 200 with generated token, got %d", rwOK.Code)
	}
}

func TestAdminLoginRateLimit(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), engine.NewSleepSafeScheduler(engine.DefaultConfig()))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()

	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}

	attempt := func(ip, pass string) int {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
			"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {pass},
		}.Encode()))
		req.RemoteAddr = ip + ":12345"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(preCookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		return rw.Code
	}

	for i := 0; i < maxLoginFailures; i++ {
		if code := attempt("192.0.2.10", "wrong"); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, code)
		}
	}
	// 9th attempt from locked IP returns 429 even with correct password.
	if code := attempt("192.0.2.10", "strong-password-123"); code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after max failures, got %d", code)
	}
	// Separate IP can still log in cleanly.
	if code := attempt("192.0.2.20", "strong-password-123"); code != http.StatusSeeOther {
		t.Fatalf("expected separate IP login to succeed (303), got %d", code)
	}
}

func TestAdminSyncAndBackfillDeduplication(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), engine.NewSleepSafeScheduler(engine.DefaultConfig()))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	syncStarted := make(chan struct{})
	syncRelease := make(chan struct{})
	syncCalls := 0
	var callsMu sync.Mutex
	srv.SetAdminStore(newFakeAdminStore(), func(_ context.Context) {
		callsMu.Lock()
		syncCalls++
		callsMu.Unlock()
		close(syncStarted)
		<-syncRelease
	})
	bfStarted := make(chan struct{})
	bfRelease := make(chan struct{})
	bfCalls := 0
	srv.SetBackfillFunc(func(_ context.Context) {
		callsMu.Lock()
		bfCalls++
		callsMu.Unlock()
		close(bfStarted)
		<-bfRelease
	})
	h := srv.Handler()

	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, rwLG.Body.String())
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}
	rwIdx := httptest.NewRecorder()
	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.AddCookie(sessCookie)
	h.ServeHTTP(rwIdx, reqIdx)
	csrf := extractCSRF(t, rwIdx.Body.String())

	postAction := func(path string) string {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(sessCookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		if rw.Code != http.StatusSeeOther {
			t.Fatalf("%s expected 303, got %d", path, rw.Code)
		}
		loc, _ := url.QueryUnescape(rw.Header().Get("Location"))
		return loc
	}

	_ = postAction("/admin/sync")
	<-syncStarted
	locDupSync := postAction("/admin/sync")
	if !strings.Contains(locDupSync, "正在进行中") {
		t.Fatalf("expected overlapping sync message, got %q", locDupSync)
	}
	locCrossBF := postAction("/admin/backfill")
	if !strings.Contains(locCrossBF, "正在进行中") {
		t.Fatalf("expected backfill blocked while sync active, got %q", locCrossBF)
	}
	close(syncRelease)
	// Wait briefly for sync goroutine deferred unlock before starting backfill.
	for i := 0; i < 50 && srv.historyJobRunning.Load(); i++ {
		time.Sleep(5 * time.Millisecond)
	}

	_ = postAction("/admin/backfill")
	<-bfStarted
	locDupBF := postAction("/admin/backfill")
	if !strings.Contains(locDupBF, "正在进行中") {
		t.Fatalf("expected overlapping backfill message, got %q", locDupBF)
	}
	locCrossSync := postAction("/admin/sync")
	if !strings.Contains(locCrossSync, "正在进行中") {
		t.Fatalf("expected sync blocked while backfill active, got %q", locCrossSync)
	}
	close(bfRelease)

	callsMu.Lock()
	defer callsMu.Unlock()
	if syncCalls != 1 || bfCalls != 1 {
		t.Fatalf("expected single concurrent sync/backfill execution, got sync=%d backfill=%d", syncCalls, bfCalls)
	}
}

func TestAPITokenClearAndWakeTokenStrictSeparation(t *testing.T) {
	sched := engine.NewSleepSafeScheduler(engine.DefaultConfig())
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
		APIToken:      "boot-ro-token",
		// Intentionally omit WakeToken to verify strict separation.
		EnableHTTPMCP: true,
	}, query.NewMockQuerier(), sched)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()

	// 1. Initial boot token works for read-only endpoints.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil)
	req.Header.Set("Authorization", "Bearer boot-ro-token")
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	if rw.Code != http.StatusOK {
		t.Fatalf("expected 200 with boot token, got %d", rw.Code)
	}

	// 2. Wake-hint MUST return 503 when WakeToken is empty (never falls back to APIToken).
	reqWake := httptest.NewRequest(http.MethodPost, "/api/v1/vehicles/1/wake-hint", nil)
	reqWake.Header.Set("Authorization", "Bearer boot-ro-token")
	rwWake := httptest.NewRecorder()
	h.ServeHTTP(rwWake, reqWake)
	if rwWake.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for wake-hint without WakeToken, got %d: %s", rwWake.Code, rwWake.Body.String())
	}

	// 3. Clearing dynamic APIToken MUST disable read-only endpoints (never reverts to boot token).
	srv.SetAPIToken("dynamic-token-1")
	reqDyn := httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil)
	reqDyn.Header.Set("Authorization", "Bearer dynamic-token-1")
	rwDyn := httptest.NewRecorder()
	h.ServeHTTP(rwDyn, reqDyn)
	if rwDyn.Code != http.StatusOK {
		t.Fatalf("expected 200 with dynamic token, got %d", rwDyn.Code)
	}

	srv.SetAPIToken("")
	reqAfterClear := httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil)
	reqAfterClear.Header.Set("Authorization", "Bearer boot-ro-token")
	rwAfterClear := httptest.NewRecorder()
	h.ServeHTTP(rwAfterClear, reqAfterClear)
	if rwAfterClear.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 after clearing APIToken (must not fall back to boot token), got %d", rwAfterClear.Code)
	}

	// 4. New /api/v1/efficiency and /api/v1/footprint endpoints return JSON when token is set.
	srv.SetAPIToken("tok-ok")
	for _, path := range []string{"/api/v1/efficiency", "/api/v1/footprint"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer tok-ok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "[") {
			t.Fatalf("GET %s expected 200 JSON array, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestNavigationLinksOnLoginAndAdminIndex(t *testing.T) {
	const customGrafana = "https://grafana.example.com"
	const githubURL = "https://github.com/MakeDieOrz/mimate"

	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
		GrafanaURL:    customGrafana,
	}, query.NewMockQuerier(), engine.NewSleepSafeScheduler(engine.DefaultConfig()))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()

	// Login page must include both GrafanaURL and GitHub repo links.
	rwLG := httptest.NewRecorder()
	h.ServeHTTP(rwLG, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rwLG.Code != http.StatusOK {
		t.Fatalf("GET /login expected 200, got %d", rwLG.Code)
	}
	loginHTML := rwLG.Body.String()
	for _, want := range []string{customGrafana, githubURL} {
		if !strings.Contains(loginHTML, want) {
			t.Fatalf("login page missing link %q", want)
		}
	}
	loginCSRF := extractCSRF(t, loginHTML)
	var preCookie *http.Cookie
	for _, c := range rwLG.Result().Cookies() {
		if c.Name == "mimate_csrf" {
			preCookie = c
		}
	}

	reqLogin := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"csrf_token": {loginCSRF}, "username": {"admin"}, "password": {"strong-password-123"},
	}.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLogin.AddCookie(preCookie)
	rwLP := httptest.NewRecorder()
	h.ServeHTTP(rwLP, reqLogin)
	var sessCookie *http.Cookie
	for _, c := range rwLP.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}

	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.AddCookie(sessCookie)
	rwIdx := httptest.NewRecorder()
	h.ServeHTTP(rwIdx, reqIdx)
	if rwIdx.Code != http.StatusOK {
		t.Fatalf("GET / expected 200, got %d", rwIdx.Code)
	}
	idxHTML := rwIdx.Body.String()
	for _, want := range []string{customGrafana, githubURL} {
		if !strings.Contains(idxHTML, want) {
			t.Fatalf("admin index page missing link %q", want)
		}
	}
}
