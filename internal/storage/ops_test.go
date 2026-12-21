package storage

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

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
