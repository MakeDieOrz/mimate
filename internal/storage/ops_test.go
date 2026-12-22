package storage

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mimate/mimate/internal/query"
)

func TestBuildExportBundleZeroSecret(t *testing.T) {
	geofences := []GeofenceRecord{{ID: 1, Name: "Home", Kind: "circle", CenterLat: 31.23, CenterLon: 121.47, RadiusMeters: 150}}
	tariffs := []TariffPlanRecord{{ID: 1, Name: "TOU", Currency: "CNY"}}

	bundle, err := BuildExportBundle(context.Background(), query.NewMockQuerier(), geofences, tariffs)
	if err != nil {
		t.Fatalf("BuildExportBundle: %v", err)
	}
	if bundle.SchemaVersion != "1" {
		t.Fatalf("expected schema_version=1, got %q", bundle.SchemaVersion)
	}
	if len(bundle.Vehicles) == 0 || len(bundle.Trips) == 0 || len(bundle.Charges) == 0 || len(bundle.Maintenance) == 0 || len(bundle.HomeChargers) == 0 {
		t.Fatalf("expected populated export bundle, got %+v", bundle)
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("marshal export bundle: %v", err)
	}
	lower := strings.ToLower(string(raw))
	for _, forbidden := range []string{"pass_token", "service_token", "ssecurity", "passtoken", "servicetoken"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("export bundle leaked secret field %q", forbidden)
		}
	}
}

func TestImportExportBundleIdempotentAndRemapsTariffIDs(t *testing.T) {
	oldPlanID := int64(42)
	bundle := ExportBundle{
		SchemaVersion: "1",
		TariffPlans: []TariffPlanRecord{
			{
				ID: oldPlanID, Name: "Home TOU", Currency: "CNY",
				Periods: []TariffPeriodRecord{
					{Label: "valley", DayMask: 127, StartMinute: 1380, EndMinute: 420, PricePerKWh: 0.30},
					{Label: "peak", DayMask: 127, StartMinute: 420, EndMinute: 1380, PricePerKWh: 0.90},
				},
			},
		},
		Geofences: []GeofenceRecord{
			{Name: "Home", Kind: "circle", CenterLat: 39.90, CenterLon: 116.40, RadiusMeters: 150, TariffPlanID: &oldPlanID},
		},
	}

	target := NewMemoryImportTarget()
	rep1, err := ImportExportBundle(context.Background(), target, bundle)
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if rep1.TariffPlansImported != 1 || rep1.TariffPeriodsImported != 2 || rep1.GeofencesImported != 1 {
		t.Fatalf("unexpected first import report: %+v", rep1)
	}
	if target.Geofences[0].TariffPlanID == nil || *target.Geofences[0].TariffPlanID != target.Plans[0].ID {
		t.Fatalf("expected geofence TariffPlanID remapped to %d, got %v", target.Plans[0].ID, target.Geofences[0].TariffPlanID)
	}

	// Second import must be a complete no-op.
	rep2, err := ImportExportBundle(context.Background(), target, bundle)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if rep2.TariffPlansImported != 0 || rep2.TariffPeriodsImported != 0 || rep2.GeofencesImported != 0 {
		t.Fatalf("expected idempotent zero second import, got %+v", rep2)
	}
	if _, err := ImportExportBundle(context.Background(), target, ExportBundle{SchemaVersion: "99"}); err == nil {
		t.Fatal("expected error for unsupported schema_version")
	}
}

func TestParseDSNIdentity(t *testing.T) {
	u, p, db, err := ParseDSNIdentity("postgres://mimate_grafana_ro:Sup3rS3cret!@postgres:5432/mimate_prod?sslmode=disable")
	if err != nil {
		t.Fatalf("ParseDSNIdentity: %v", err)
	}
	if u != "mimate_grafana_ro" || p != "Sup3rS3cret!" || db != "mimate_prod" {
		t.Fatalf("unexpected identity: user=%q db=%q", u, db)
	}
	_, _, _, err = ParseDSNIdentity("://bad-dsn-with-SECRET123")
	if err == nil {
		t.Fatal("expected error for invalid DSN")
	}
	if strings.Contains(err.Error(), "SECRET123") {
		t.Fatalf("error leaked secret: %q", err.Error())
	}
}

func TestImportPreservesAnnualTiers(t *testing.T) {
	oldPlanID := int64(77)
	max1 := 2160.0
	bundle := ExportBundle{
		SchemaVersion: "1",
		TariffPlans: []TariffPlanRecord{
			{
				ID:                oldPlanID,
				Name:              "Home Tiered",
				Currency:          "CNY",
				Description:       "annual tiered",
				AnnualTierBaseKWh: 100.0,
				Periods: []TariffPeriodRecord{
					{Label: "valley", DayMask: 127, StartMinute: 0, EndMinute: 1440, PricePerKWh: 0.30},
				},
				AnnualTiers: []TariffAnnualTierRecord{
					{TierIndex: 1, Label: "T1", MinKWh: 0, MaxKWh: &max1, PriceMode: "surcharge", Rate: 0.10},
				},
			},
		},
		Geofences: []GeofenceRecord{
			{Name: "Home", Kind: "circle", CenterLat: 39.90, CenterLon: 116.40, RadiusMeters: 150, TariffPlanID: &oldPlanID},
		},
	}

	target := NewMemoryImportTarget()
	rep, err := ImportExportBundle(context.Background(), target, bundle)
	if err != nil {
		t.Fatalf("ImportExportBundle: %v", err)
	}
	if rep.TariffPlansImported != 1 || rep.AnnualTiersImported != 1 || rep.GeofencesImported != 1 {
		t.Fatalf("unexpected import report: %+v", rep)
	}
	plans, _ := target.ListTariffPlans(context.Background())
	if len(plans) != 1 || math.Abs(plans[0].AnnualTierBaseKWh-100.0) > 1e-6 || len(plans[0].AnnualTiers) != 1 {
		t.Fatalf("annual tiers/base kWh lost after import: %+v", plans)
	}

	// Verify billing agrees before/after import.
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 6, 1, 1, 0, 0, 0, loc)
	bdOrig, ok1 := ComputeChargeCost(start, start.Add(time.Hour), 3600, 10.0, nil, bundle.TariffPlans[0], bundle.TariffPlans[0].AnnualTierBaseKWh, loc)
	bdImp, ok2 := ComputeChargeCost(start, start.Add(time.Hour), 3600, 10.0, nil, plans[0], plans[0].AnnualTierBaseKWh, loc)
	if !ok1 || !ok2 || math.Abs(bdOrig.TotalCost-bdImp.TotalCost) > 1e-4 {
		t.Fatalf("billing mismatch after import: orig=%+v imp=%+v", bdOrig, bdImp)
	}

	// Same-name price conflict: skip keeps old price and records conflict; error fails; overwrite updates price.
	conflictBundle := bundle
	conflictBundle.TariffPlans = []TariffPlanRecord{bundle.TariffPlans[0]}
	conflictBundle.TariffPlans[0].Periods = []TariffPeriodRecord{
		{Label: "valley", DayMask: 127, StartMinute: 0, EndMinute: 1440, PricePerKWh: 0.45},
	}
	repSkip, err := ImportExportBundleWithOptions(context.Background(), target, conflictBundle, ImportOptions{ConflictPolicy: "skip"})
	if err != nil || len(repSkip.Conflicts) != 1 || repSkip.Conflicts[0].Action != "skipped" {
		t.Fatalf("expected skipped conflict report, got err=%v rep=%+v", err, repSkip)
	}
	if target.Plans[0].Periods[0].PricePerKWh != 0.30 {
		t.Fatalf("skip policy mutated price to %v", target.Plans[0].Periods[0].PricePerKWh)
	}
	if _, err := ImportExportBundleWithOptions(context.Background(), target, conflictBundle, ImportOptions{ConflictPolicy: "error"}); err == nil {
		t.Fatal("expected error policy to reject same-name price conflict")
	}
	repOW, err := ImportExportBundleWithOptions(context.Background(), target, conflictBundle, ImportOptions{ConflictPolicy: "overwrite"})
	if err != nil || len(repOW.Conflicts) != 1 || repOW.Conflicts[0].Action != "overwritten" {
		t.Fatalf("expected overwritten conflict report, got err=%v rep=%+v", err, repOW)
	}
	if math.Abs(target.Plans[0].Periods[0].PricePerKWh-0.45) > 1e-6 {
		t.Fatalf("overwrite policy failed to update price: %v", target.Plans[0].Periods[0].PricePerKWh)
	}
}
