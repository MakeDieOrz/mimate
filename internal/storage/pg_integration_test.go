//go:build integration

package storage

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/query"
	"github.com/mimate/mimate/internal/vault"
)

func testKey(t *testing.T, keyID string) string {
	t.Helper()
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return keyID + ":" + base64.StdEncoding.EncodeToString(buf)
}

func TestPostgresIntegrationAuditSuite(t *testing.T) {
	rwDSN := strings.TrimSpace(os.Getenv("MIMATE_TEST_DATABASE_URL"))
	if rwDSN == "" {
		t.Skip("MIMATE_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()

	pool, err := OpenPool(ctx, rwDSN)
	if err != nil {
		t.Fatalf("OpenPool: %v", err)
	}
	defer pool.Close()

	// 1. Run all embedded migrations twice (must be idempotent).
	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("first RunMigrations: %v", err)
	}
	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("second RunMigrations: %v", err)
	}

	// 2. Provision read-only role and verify schema isolation.
	roDSN := strings.TrimSpace(os.Getenv("MIMATE_TEST_RO_DATABASE_URL"))
	if roDSN != "" {
		if err := EnsureReadOnlyRoleFromDSN(ctx, pool, rwDSN, roDSN); err != nil {
			t.Fatalf("EnsureReadOnlyRoleFromDSN: %v", err)
		}
		roPool, err := OpenPool(ctx, roDSN)
		if err != nil {
			t.Fatalf("open roPool: %v", err)
		}
		defer roPool.Close()
		var cnt int
		if err := roPool.QueryRow(ctx, `SELECT COUNT(*) FROM analytics.v_vehicles`).Scan(&cnt); err != nil {
			t.Fatalf("ro role must read analytics.v_vehicles: %v", err)
		}
		if _, err := roPool.Exec(ctx, `SELECT id FROM vault.account_credentials LIMIT 1`); err == nil {
			t.Fatal("ro role must be denied access to vault.account_credentials")
		}
		if _, err := roPool.Exec(ctx, `SELECT id FROM core.vehicles LIMIT 1`); err == nil {
			t.Fatal("ro role must be denied access to core.vehicles")
		}
	}

	// Prepare clean keyring k1.
	k1Spec := testKey(t, "k1")
	kr1, err := vault.ParseKeyRing(k1Spec)
	if err != nil {
		t.Fatalf("ParseKeyRing(k1): %v", err)
	}
	repo := NewPGRepo(pool, kr1)

	// Seed account + vehicle.
	acctID, err := repo.UpsertAccountWithCredentials(ctx, AccountRecord{
		Label:     "IntegrationAcct",
		LoginMode: "shared",
		DeviceID:  "dev-int-1",
	}, provider.AccountCredentials{
		UserID:    "u-int-1",
		PassToken: "pt-int-secret",
		DeviceID:  "dev-int-1",
	}, &provider.ServiceSession{
		ServiceToken: "st-int-secret",
		CUserID:      "cu-int-1",
	})
	if err != nil {
		t.Fatalf("UpsertAccountWithCredentials: %v", err)
	}
	vehID, err := repo.UpsertVehicle(ctx, acctID, provider.Vehicle{
		VID:   "VID_INTEGRATION_1",
		Name:  "Int Car",
		Model: "Xiaomi YU7",
	})
	if err != nil {
		t.Fatalf("UpsertVehicle: %v", err)
	}

	// 3. Audit #01 exact repro: vehicle + trip + trip_positions + same-coord charging + 200m geofence.
	// Beijing Chaoyang coords: 39.9219, 116.4436
	const lat, lon = 39.9219, 116.4436
	tStart := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	tEnd := tStart.Add(30 * time.Minute)
	tripID, _, err := repo.UpsertTrip(ctx, vehID, provider.TripRecord{
		ExternalID:  "INT_TRIP_1",
		StartedAt:   tStart,
		EndedAt:     tEnd,
		DistanceKM:  12.5,
		DurationSec: 1800,
	}, nil)
	if err != nil {
		t.Fatalf("UpsertTrip: %v", err)
	}
	if err := repo.ReplaceTripPositions(ctx, tripID, vehID, []provider.TripTrackPoint{
		{Timestamp: tStart, WGS84Lat: lat, WGS84Lon: lon},
		{Timestamp: tEnd, WGS84Lat: lat, WGS84Lon: lon},
	}); err != nil {
		t.Fatalf("ReplaceTripPositions: %v", err)
	}

	chargeID, err := repo.UpsertChargeSession(ctx, vehID, provider.ChargeRecord{
		ExternalID:     "INT_CHG_1",
		StartedAt:      tEnd.Add(10 * time.Minute),
		DurationSec:    3600,
		ChargeType:     "AC",
		EnergyInputKWh: 10.0,
	})
	if err != nil {
		t.Fatalf("UpsertChargeSession: %v", err)
	}
	_, err = pool.Exec(ctx, `UPDATE core.charging_sessions SET wgs84_lat = $2, wgs84_lon = $3 WHERE id = $1`, chargeID, lat, lon)
	if err != nil {
		t.Fatalf("seed charging coords: %v", err)
	}

	maxT1 := 200.0
	planID, err := repo.SaveTariffPlan(ctx, TariffPlanRecord{
		Name:              "Int Home Tiered",
		Currency:          "CNY",
		Description:       "integration test plan",
		AnnualTierBaseKWh: 100.0,
		Periods: []TariffPeriodRecord{
			{Label: "flat", DayMask: 127, StartMinute: 0, EndMinute: 1440, PricePerKWh: 0.50},
		},
		AnnualTiers: []TariffAnnualTierRecord{
			{TierIndex: 1, Label: "Tier 1", MinKWh: 0, MaxKWh: &maxT1, PriceMode: "override", Rate: 0.50},
			{TierIndex: 2, Label: "Tier 2", MinKWh: 200, MaxKWh: nil, PriceMode: "override", Rate: 0.80},
		},
	})
	if err != nil {
		t.Fatalf("SaveTariffPlan: %v", err)
	}
	if _, err := repo.CreateCircleGeofence(ctx, "Int Home", lat, lon, 200.0, &planID); err != nil {
		t.Fatalf("CreateCircleGeofence: %v", err)
	}

	rep1, err := repo.RecalculateOfflineEnrichment(ctx)
	if err != nil {
		t.Fatalf("first RecalculateOfflineEnrichment: %v", err)
	}
	if rep1.TripsEnriched != 1 || rep1.ChargesGeofenced != 1 || rep1.ChargesPriced != 1 || rep1.Errors != 0 {
		t.Fatalf("Audit #01 failed: expected TripsEnriched=1 ChargesGeofenced=1 ChargesPriced=1 Errors=0, got %+v", rep1)
	}
	var endDistrict string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(end_district, '') FROM core.trips WHERE id = $1`, tripID).Scan(&endDistrict); err != nil {
		t.Fatalf("read end_district: %v", err)
	}
	if endDistrict == "" {
		t.Fatal("expected non-empty end_district after offline enrichment")
	}
	var estCost *float64
	if err := pool.QueryRow(ctx, `SELECT estimated_cost FROM core.charging_sessions WHERE id = $1`, chargeID).Scan(&estCost); err != nil {
		t.Fatalf("read estimated_cost: %v", err)
	}
	if estCost == nil || math.Abs(*estCost-5.0) > 1e-6 {
		t.Fatalf("expected estimated_cost=5.00 (10 kWh * 0.50), got %v", estCost)
	}

	// Second run must be idempotent (0 updates for trip & geofence).
	rep2, err := repo.RecalculateOfflineEnrichment(ctx)
	if err != nil {
		t.Fatalf("second RecalculateOfflineEnrichment: %v", err)
	}
	if rep2.TripsEnriched != 0 || rep2.ChargesGeofenced != 0 || rep2.Errors != 0 {
		t.Fatalf("expected idempotent 2nd enrichment, got %+v", rep2)
	}

	// 4. Audit #02 exact repro on real PostgreSQL: export -> wipe config -> import -> verify parity.
	geos, err := repo.ListGeofences(ctx)
	if err != nil {
		t.Fatalf("ListGeofences: %v", err)
	}
	plans, err := repo.ListTariffPlans(ctx)
	if err != nil {
		t.Fatalf("ListTariffPlans: %v", err)
	}
	bundle, err := BuildExportBundle(ctx, query.NewPGQuerier(pool), geos, plans)
	if err != nil {
		t.Fatalf("BuildExportBundle: %v", err)
	}
	if bundle.ExportScope == nil || !bundle.ExportScope.ConfigIncluded || len(bundle.TariffPlans) != 1 || len(bundle.TariffPlans[0].AnnualTiers) != 2 {
		t.Fatalf("unexpected export bundle scope/tariffs: scope=%+v tariffs=%+v", bundle.ExportScope, bundle.TariffPlans)
	}

	if _, err := pool.Exec(ctx, `UPDATE core.charging_sessions SET geofence_id = NULL, estimated_cost = NULL WHERE id = $1`, chargeID); err != nil {
		t.Fatalf("reset charging session: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM core.geofences`); err != nil {
		t.Fatalf("wipe geofences: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM core.tariff_plans`); err != nil {
		t.Fatalf("wipe tariff_plans: %v", err)
	}
	impRep, err := ImportExportBundleWithOptions(ctx, repo, bundle, ImportOptions{ConflictPolicy: "error"})
	if err != nil {
		t.Fatalf("ImportExportBundleWithOptions: %v", err)
	}
	if impRep.TariffPlansImported != 1 || impRep.AnnualTiersImported != 2 || impRep.GeofencesImported != 1 {
		t.Fatalf("unexpected import report: %+v", impRep)
	}
	gotPlans, err := repo.ListTariffPlans(ctx)
	if err != nil || len(gotPlans) != 1 {
		t.Fatalf("read back tariff plans: err=%v len=%d", err, len(gotPlans))
	}
	if gotPlans[0].AnnualTierBaseKWh != 100.0 || len(gotPlans[0].AnnualTiers) != 2 {
		t.Fatalf("Audit #02 failed on PG: base=%v tiers=%d", gotPlans[0].AnnualTierBaseKWh, len(gotPlans[0].AnnualTiers))
	}
	if _, err := repo.RecalculateOfflineEnrichment(ctx); err != nil {
		t.Fatalf("post-import RecalculateOfflineEnrichment: %v", err)
	}
	estCost = nil
	if err := pool.QueryRow(ctx, `SELECT estimated_cost FROM core.charging_sessions WHERE id = $1`, chargeID).Scan(&estCost); err != nil {
		t.Fatalf("read post-import estimated_cost: %v", err)
	}
	if estCost == nil || math.Abs(*estCost-5.0) > 1e-6 {
		t.Fatalf("expected post-import estimated_cost=5.00, got %v", estCost)
	}

	// 5. Vault key rotation (k1 -> k2) under FOR UPDATE row locks.
	k2Spec := testKey(t, "k2")
	kr2, err := vault.ParseKeyRing(fmt.Sprintf("%s,%s", k2Spec, k1Spec))
	if err != nil {
		t.Fatalf("ParseKeyRing(k2,k1): %v", err)
	}
	repo2 := NewPGRepo(pool, kr2)
	rotRep, err := repo2.RotateVaultCredentials(ctx)
	if err != nil {
		t.Fatalf("RotateVaultCredentials: %v", err)
	}
	if rotRep.CurrentKeyID != "k2" || rotRep.Rotated == 0 {
		t.Fatalf("unexpected rotate report: %+v", rotRep)
	}
	creds, _, err := repo2.LoadAccountAuth(ctx, acctID)
	if err != nil || creds.PassToken != "pt-int-secret" {
		t.Fatalf("LoadAccountAuth after rotation failed: err=%v pass=%q", err, creds.PassToken)
	}

	// 6. Live telemetry speed/SOC curve view + trip backfill.
	f64 := func(v float64) *float64 { return &v }
	if err := repo2.InsertTelemetrySample(ctx, vehID, provider.TelemetrySnapshot{
		ObservedAt: tStart.Add(2 * time.Minute),
		ReceivedAt: tStart.Add(2 * time.Minute),
		Source:     "telemetry",
		Quality:    "live",
		SOCPercent: f64(82.0),
		SpeedKMH:   f64(45.0),
	}); err != nil {
		t.Fatalf("InsertTelemetrySample 1: %v", err)
	}
	if err := repo2.InsertTelemetrySample(ctx, vehID, provider.TelemetrySnapshot{
		ObservedAt: tEnd.Add(-2 * time.Minute),
		ReceivedAt: tEnd.Add(-2 * time.Minute),
		Source:     "telemetry",
		Quality:    "live",
		SOCPercent: f64(78.0),
		SpeedKMH:   f64(68.0),
	}); err != nil {
		t.Fatalf("InsertTelemetrySample 2: %v", err)
	}
	if _, err := repo2.RecalculateOfflineEnrichment(ctx); err != nil {
		t.Fatalf("RecalculateOfflineEnrichment telemetry backfill: %v", err)
	}
	var sSOC, eSOC, maxSpd *float64
	if err := pool.QueryRow(ctx, `SELECT start_soc, end_soc, max_speed_kmh FROM core.trips WHERE id = $1`, tripID).Scan(&sSOC, &eSOC, &maxSpd); err != nil {
		t.Fatalf("read backfilled trip SOC/speed: %v", err)
	}
	if sSOC == nil || *sSOC != 82.0 || eSOC == nil || *eSOC != 78.0 || maxSpd == nil || *maxSpd != 68.0 {
		t.Fatalf("expected backfilled start_soc=82 end_soc=78 max_speed=68, got %v/%v/%v", sSOC, eSOC, maxSpd)
	}
	if roDSN != "" {
		roPool, err := OpenPool(ctx, roDSN)
		if err != nil {
			t.Fatalf("re-open roPool for v_drive_telemetry: %v", err)
		}
		defer roPool.Close()
		var cnt int
		if err := roPool.QueryRow(ctx, `SELECT COUNT(*) FROM analytics.v_drive_telemetry WHERE trip_id = $1`, tripID).Scan(&cnt); err != nil || cnt != 2 {
			t.Fatalf("expected ro role to read 2 rows from analytics.v_drive_telemetry, err=%v cnt=%d", err, cnt)
		}
		rows, err := roPool.Query(ctx, `SELECT (EXTRACT(EPOCH FROM (observed_at - MIN(observed_at) OVER ())) / 60.0)::double precision FROM analytics.v_drive_telemetry WHERE trip_id = $1 ORDER BY observed_at`, tripID)
		if err != nil {
			t.Fatalf("elapsed-minute query on analytics.v_drive_telemetry failed: %v", err)
		}
		var elapsed []float64
		for rows.Next() {
			var m float64
			if err := rows.Scan(&m); err != nil {
				rows.Close()
				t.Fatalf("scan elapsed minute: %v", err)
			}
			elapsed = append(elapsed, m)
		}
		rows.Close()
		if len(elapsed) != 2 || elapsed[0] != 0 || elapsed[1] <= 0 {
			t.Fatalf("expected elapsed minutes [0, >0], got %v", elapsed)
		}
	}

	// 7. Merge live telemetry charging session into overlapping cloud_history record.
	chgStart := tEnd.Add(12 * time.Minute)
	if err := repo2.RecordChargingObservation(ctx, vehID, true, provider.TelemetrySnapshot{
		ObservedAt:       chgStart,
		ReceivedAt:       chgStart,
		SOCPercent:       f64(50.0),
		RangeKM:          f64(300.0),
		ChargingPowerKW:  f64(7.2),
		ChargingVoltageV: f64(220.0),
		ChargingCurrentA: f64(32.0),
	}); err != nil {
		t.Fatalf("RecordChargingObservation start: %v", err)
	}
	if err := repo2.RecordChargingObservation(ctx, vehID, true, provider.TelemetrySnapshot{
		ObservedAt:       chgStart.Add(30 * time.Minute),
		ReceivedAt:       chgStart.Add(30 * time.Minute),
		SOCPercent:       f64(60.0),
		RangeKM:          f64(350.0),
		ChargingPowerKW:  f64(11.0),
		ChargingVoltageV: f64(221.0),
		ChargingCurrentA: f64(31.5),
	}); err != nil {
		t.Fatalf("RecordChargingObservation update: %v", err)
	}
	if err := repo2.RecordChargingObservation(ctx, vehID, false, provider.TelemetrySnapshot{
		ObservedAt: chgStart.Add(55 * time.Minute),
		ReceivedAt: chgStart.Add(55 * time.Minute),
		SOCPercent: f64(65.0),
		RangeKM:    f64(380.0),
	}); err != nil {
		t.Fatalf("RecordChargingObservation end: %v", err)
	}
	merged, err := repo2.MergeTelemetryChargingSessions(ctx, vehID)
	if err != nil || merged != 1 {
		t.Fatalf("expected 1 merged charging session, err=%v merged=%d", err, merged)
	}
	var sessionCnt, sampleCnt int
	var maxPwr, cStartSOC, cEndSOC *float64
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM core.charging_sessions WHERE vehicle_id = $1`, vehID).Scan(&sessionCnt); err != nil || sessionCnt != 1 {
		t.Fatalf("expected exactly 1 charging session after merge, err=%v cnt=%d", err, sessionCnt)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM core.charging_samples WHERE session_id = $1`, chargeID).Scan(&sampleCnt); err != nil || sampleCnt != 2 {
		t.Fatalf("expected 2 charging_samples migrated to cloud session %d, err=%v cnt=%d", chargeID, err, sampleCnt)
	}
	if err := pool.QueryRow(ctx, `SELECT max_power_kw, start_soc, end_soc FROM core.charging_sessions WHERE id = $1`, chargeID).Scan(&maxPwr, &cStartSOC, &cEndSOC); err != nil {
		t.Fatalf("read merged charging metadata: %v", err)
	}
	if maxPwr == nil || *maxPwr != 11.0 || cStartSOC == nil || *cStartSOC != 50.0 || cEndSOC == nil || *cEndSOC != 65.0 {
		t.Fatalf("unexpected merged charging metadata: maxPwr=%v startSOC=%v endSOC=%v", maxPwr, cStartSOC, cEndSOC)
	}

	// 8. Migration 0016 analytics audit fixes: weighted consumption when one trip lacks energy data,
	// energy_used_kwh exposed in v_efficiency_correlation, and RO SELECT across every analytics view.
	t2Start := time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)
	if _, _, err := repo2.UpsertTrip(ctx, vehID, provider.TripRecord{
		ExternalID:  "INT_TRIP_EFF_1",
		StartedAt:   t2Start,
		EndedAt:     t2Start.Add(30 * time.Minute),
		DistanceKM:  20.0,
		DurationSec: 1800,
	}, &provider.TripDetail{
		TotalPowerKWh:                f64(4.0),
		EnergyConsumptionKWhPer100KM: f64(20.0),
		AvgSpeedKMH:                  f64(40.0),
	}); err != nil {
		t.Fatalf("UpsertTrip eff1: %v", err)
	}
	if _, _, err := repo2.UpsertTrip(ctx, vehID, provider.TripRecord{
		ExternalID:  "INT_TRIP_EFF_NO_ENERGY",
		StartedAt:   t2Start.Add(2 * time.Hour),
		EndedAt:     t2Start.Add(3 * time.Hour),
		DistanceKM:  30.0,
		DurationSec: 3600,
		// EnergyUsedKWh intentionally 0/missing; must NOT dilute monthly avg_kwh_per_100km.
	}, nil); err != nil {
		t.Fatalf("UpsertTrip eff2: %v", err)
	}
	var julAvg *float64
	if err := pool.QueryRow(ctx, `SELECT avg_kwh_per_100km FROM analytics.v_efficiency WHERE vehicle_id = $1 AND month_label = '2026-07'`, vehID).Scan(&julAvg); err != nil {
		t.Fatalf("query july v_efficiency: %v", err)
	}
	if julAvg == nil || math.Abs(*julAvg-20.0) > 1e-6 {
		t.Fatalf("expected weighted avg_kwh_per_100km=20.0 (not diluted by zero-energy trip), got %v", julAvg)
	}
	if roDSN != "" {
		roPool, err := OpenPool(ctx, roDSN)
		if err != nil {
			t.Fatalf("re-open roPool for all views check: %v", err)
		}
		defer roPool.Close()
		var corrEnergy *float64
		if err := roPool.QueryRow(ctx, `SELECT energy_used_kwh FROM analytics.v_efficiency_correlation WHERE vehicle_id = $1 LIMIT 1`, vehID).Scan(&corrEnergy); err != nil {
			t.Fatalf("ro query v_efficiency_correlation.energy_used_kwh: %v", err)
		}
		if corrEnergy == nil || math.Abs(*corrEnergy-4.0) > 1e-6 {
			t.Fatalf("expected v_efficiency_correlation.energy_used_kwh=4.0, got %v", corrEnergy)
		}
		rows, err := roPool.Query(ctx, `SELECT table_name FROM information_schema.views WHERE table_schema = 'analytics' ORDER BY table_name`)
		if err != nil {
			t.Fatalf("list analytics views: %v", err)
		}
		var views []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				t.Fatalf("scan view name: %v", err)
			}
			views = append(views, name)
		}
		rows.Close()
		if len(views) < 10 {
			t.Fatalf("expected at least 10 analytics views, got %d (%v)", len(views), views)
		}
		for _, v := range views {
			var cnt int
			if err := roPool.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM analytics.%s`, v)).Scan(&cnt); err != nil {
				t.Fatalf("ro role failed SELECT on analytics.%s: %v", v, err)
			}
		}
	}
}
