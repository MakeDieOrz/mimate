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
