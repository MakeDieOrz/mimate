package query

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPQuerierAllMethodsAndAuth(t *testing.T) {
	mock := NewMockQuerier()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/vehicles":
			_ = json.NewEncoder(w).Encode(mock.Vehicles)
		case "/api/v1/vehicles/1/status":
			_ = json.NewEncoder(w).Encode(mock.Statuses[0])
		case "/api/v1/vehicles/999/status":
			http.Error(w, "not found", http.StatusNotFound)
		case "/api/v1/trips":
			_ = json.NewEncoder(w).Encode(mock.Trips)
		case "/api/v1/charges":
			_ = json.NewEncoder(w).Encode(mock.Charges)
		case "/api/v1/efficiency":
			_ = json.NewEncoder(w).Encode(mock.Efficiency)
		case "/api/v1/drain":
			_ = json.NewEncoder(w).Encode(mock.Drain)
		case "/api/v1/footprint":
			_ = json.NewEncoder(w).Encode(mock.Footprint)
		case "/api/v1/maintenance":
			_ = json.NewEncoder(w).Encode(mock.Maintenance)
		case "/api/v1/home-chargers":
			_ = json.NewEncoder(w).Encode(mock.HomeChargers)
		case "/api/v1/ad-progress":
			_ = json.NewEncoder(w).Encode(mock.ADProgress)
		case "/api/v1/daily-ad":
			_ = json.NewEncoder(w).Encode(mock.DailyAD)
		case "/api/v1/care":
			_ = json.NewEncoder(w).Encode(mock.Care)
		case "/api/v1/configs":
			_ = json.NewEncoder(w).Encode(mock.VehicleConfigs)
		case "/api/v1/report":
			_ = json.NewEncoder(w).Encode(mock.MonthlyReports)
		case "/api/v1/events":
			_ = json.NewEncoder(w).Encode(mock.Events)
		case "/api/v1/health":
			_ = json.NewEncoder(w).Encode(mock.Health)
		default:
			http.Error(w, "unknown path "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if _, err := NewHTTPQuerier(srv.URL, ""); err == nil {
		t.Fatal("expected error for empty token")
	}
	hq, err := NewHTTPQuerier(srv.URL, "test-secret")
	if err != nil {
		t.Fatalf("NewHTTPQuerier: %v", err)
	}
	ctx := context.Background()

	if vs, err := hq.ListVehicles(ctx); err != nil || len(vs) != 1 {
		t.Fatalf("ListVehicles: %v len=%d", err, len(vs))
	}
	if st, err := hq.GetLatestStatus(ctx, 0); err != nil || st.VehicleID != 1 {
		t.Fatalf("GetLatestStatus(0): %v %+v", err, st)
	}
	if _, err := hq.GetLatestStatus(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for 999, got %v", err)
	}
	if tr, err := hq.QueryTrips(ctx, TripFilter{VehicleID: 1, Limit: 5}); err != nil || len(tr) != 1 {
		t.Fatalf("QueryTrips: %v", err)
	}
	if ch, err := hq.QueryCharges(ctx, ChargeFilter{VehicleID: 1, Geofence: "Home", Limit: 5}); err != nil || len(ch) != 1 {
		t.Fatalf("QueryCharges: %v", err)
	}
	if ef, err := hq.GetEfficiencyStats(ctx, 1, 6); err != nil || len(ef) != 1 {
		t.Fatalf("GetEfficiencyStats: %v", err)
	}
	if dr, err := hq.GetParkingDrain(ctx, 1, 30); err != nil || len(dr) != 1 {
		t.Fatalf("GetParkingDrain: %v", err)
	}
	if fp, err := hq.GetFootprintSummary(ctx, 1); err != nil || len(fp) != 1 {
		t.Fatalf("GetFootprintSummary: %v", err)
	}
	if m, err := hq.GetMaintenance(ctx, 1); err != nil || len(m) != 1 {
		t.Fatalf("GetMaintenance: %v", err)
	}
	if hc, err := hq.ListHomeChargers(ctx); err != nil || len(hc) != 1 {
		t.Fatalf("ListHomeChargers: %v", err)
	}
	if ad, err := hq.GetADProgress(ctx, 1, 10); err != nil || len(ad) != 1 {
		t.Fatalf("GetADProgress: %v", err)
	}
	if dad, err := hq.GetDailyADStats(ctx, 1, 10); err != nil || len(dad) != 1 {
		t.Fatalf("GetDailyADStats: %v", err)
	}
	if care, err := hq.GetVehicleCare(ctx, 1); err != nil || len(care.Reminders) != 1 {
		t.Fatalf("GetVehicleCare: %v", err)
	}
	if cfg, err := hq.GetVehicleConfigs(ctx, 1); err != nil || len(cfg) != 1 {
		t.Fatalf("GetVehicleConfigs: %v", err)
	}
	if rep, err := hq.GetMonthlyReports(ctx, 1, 6); err != nil || len(rep) != 1 {
		t.Fatalf("GetMonthlyReports: %v", err)
	}
	if ev, err := hq.QueryVehicleEvents(ctx, 1, 10); err != nil || len(ev) != 1 {
		t.Fatalf("QueryVehicleEvents: %v", err)
	}
	if h, err := hq.GetSystemHealth(ctx); err != nil || h.TotalRunsLast24h != 48 {
		t.Fatalf("GetSystemHealth: %v %+v", err, h)
	}
}
