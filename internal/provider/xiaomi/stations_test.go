package xiaomi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mimate/mimate/internal/geo"
	"github.com/mimate/mimate/internal/provider"
)

func TestNormalizeStationPricePeriodsOverlapAndTiers(t *testing.T) {
	// Real overlapping capture pattern: 17:00-22:00 wraps 17:00-18:00, 18:00-21:00, 21:00-22:00.
	raw := []rawStationPrice{
		{FeeTime: "00:00-07:00", ElectricityFee: 0.4586, ServiceFee: 0.25},
		{FeeTime: "07:00-10:00", ElectricityFee: 0.6943, ServiceFee: 0.32},
		{FeeTime: "10:00-13:00", ElectricityFee: 0.93, ServiceFee: 0.32},
		{FeeTime: "13:00-17:00", ElectricityFee: 0.6943, ServiceFee: 0.32},
		{FeeTime: "17:00-18:00", ElectricityFee: 0.93, ServiceFee: 0.32},
		{FeeTime: "17:00-22:00", ElectricityFee: 0.90, ServiceFee: 0.30},
		{FeeTime: "18:00-21:00", ElectricityFee: 1.0557, ServiceFee: 0.32},
		{FeeTime: "21:00-22:00", ElectricityFee: 0.93, ServiceFee: 0.32},
		{FeeTime: "22:00-23:00", ElectricityFee: 0.6943, ServiceFee: 0.32},
		{FeeTime: "23:00-24:00", ElectricityFee: 0.4586, ServiceFee: 0.25},
	}

	got := NormalizeStationPricePeriods(raw)
	if len(got) != 9 {
		t.Fatalf("expected 9 non-overlapping periods, got %d: %+v", len(got), got)
	}
	// Verify full 24h coverage with zero gaps and zero overlaps.
	totalMin := 0
	for i, p := range got {
		if i > 0 && p.StartMinute != got[i-1].EndMinute {
			t.Fatalf("gap or overlap between %+v and %+v", got[i-1], p)
		}
		totalMin += p.EndMinute - p.StartMinute
	}
	if totalMin != 1440 {
		t.Fatalf("expected 1440 minutes covered, got %d", totalMin)
	}
	// 18:00-21:00 must override 17:00-22:00 with 尖 (1.3757).
	foundSpike := false
	for _, p := range got {
		if p.StartTime == "18:00" && p.EndTime == "21:00" {
			foundSpike = true
			if p.Label != "尖" || math.Abs(p.TotalPrice-1.3757) > 1e-4 {
				t.Fatalf("unexpected spike period: %+v", p)
			}
		}
		if p.StartTime == "00:00" && p.EndTime == "07:00" {
			if p.Label != "谷" || math.Abs(p.TotalPrice-0.7086) > 1e-4 {
				t.Fatalf("unexpected valley period: %+v", p)
			}
		}
		if p.StartTime == "17:00" && p.EndTime == "18:00" {
			if p.Label != "峰" || math.Abs(p.TotalPrice-1.25) > 1e-4 {
				t.Fatalf("expected specific 17:00-18:00 to override 17:00-22:00, got %+v", p)
			}
		}
	}
	if !foundSpike {
		t.Fatalf("expected 18:00-21:00 spike period in %+v", got)
	}
}

func TestNormalizeStationPricePeriodsOvernightWrap(t *testing.T) {
	got := NormalizeStationPricePeriods([]rawStationPrice{
		{FeeTime: "22:00-06:00", ElectricityFee: 0.30, ServiceFee: 0.10},
		{FeeTime: "06:00-22:00", ElectricityFee: 0.80, ServiceFee: 0.20},
	})
	if len(got) != 3 {
		t.Fatalf("expected 3 segments after midnight split, got %d: %+v", len(got), got)
	}
	if got[0].StartTime != "00:00" || got[0].EndTime != "06:00" || got[0].Label != "谷" {
		t.Fatalf("unexpected first segment: %+v", got[0])
	}
	if got[1].StartTime != "06:00" || got[1].EndTime != "22:00" || got[1].Label != "峰" {
		t.Fatalf("unexpected second segment: %+v", got[1])
	}
	if got[2].StartTime != "22:00" || got[2].EndTime != "24:00" || got[2].Label != "谷" {
		t.Fatalf("unexpected third segment: %+v", got[2])
	}
}

func TestSearchNearbyStationsAndDetail(t *testing.T) {
	wLat, wLon := 39.8277, 116.2976
	gLat, gLon := geo.WGS84ToGCJ02(wLat, wLon)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, EndpointStationSearch):
			var req map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["keyword"] != "超充" {
				t.Errorf("expected keyword=超充, got %v", req["keyword"])
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"stationList": []map[string]interface{}{
						{
							"stationId":     "ST001",
							"stationName":   "示例测试超充站",
							"address":       "测试路 1 号",
							"brand":         "示例运营商",
							"longitude":     gLon,
							"latitude":      gLat,
							"distance":      420,
							"busineHours":   "00:00-24:00",
							"superTotal":    6,
							"superFree":     4,
							"superMaxPower": 600.0,
							"fastTotal":     12,
							"fastFree":      8,
							"fastMaxPower":  250.0,
							"priceInfo":     map[string]interface{}{"totalFee": "1.25"},
						},
					},
				},
			})
		case strings.HasSuffix(r.URL.Path, EndpointStationDetail):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"stationInfo": map[string]interface{}{
						"stationId":         "ST001",
						"stationName":       "示例测试超充站",
						"operatorName":      "示例运营商",
						"address":           "测试路 1 号",
						"stationLng":        gLon,
						"stationLat":        gLat,
						"superEquipmentNum": 6,
						"fastEquipmentNum":  12,
						"parkFee":           "免费停车 1.5 小时",
						"busineHours":       "00:00-24:00",
						"priceChargingInfo": []map[string]interface{}{
							{"feeTime": "00:00-08:00", "electricityFee": 0.40, "serviceFee": 0.20},
							{"feeTime": "08:00-24:00", "electricityFee": 0.90, "serviceFee": 0.30},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewClient(WithBaseURLs(srv.URL, srv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", DeviceProfile: "ios"}

	stations, err := client.SearchNearbyStations(context.Background(), sess, "VID1", wLat, wLon, "超充")
	if err != nil {
		t.Fatalf("SearchNearbyStations failed: %v", err)
	}
	if len(stations) != 1 || !stations[0].IsSupercharger || stations[0].StationID != "ST001" {
		t.Fatalf("unexpected stations: %+v", stations)
	}
	if math.Abs(stations[0].WGS84Lat-wLat) > 1e-4 || math.Abs(stations[0].WGS84Lon-wLon) > 1e-4 {
		t.Fatalf("expected GCJ-02 -> WGS-84 round-trip near (%f,%f), got (%f,%f)", wLat, wLon, stations[0].WGS84Lat, stations[0].WGS84Lon)
	}
	if math.Abs(stations[0].TotalFee-1.25) > 1e-4 {
		t.Fatalf("expected TotalFee=1.25, got %v", stations[0].TotalFee)
	}

	detail, err := client.GetStationDetail(context.Background(), sess, "ST001")
	if err != nil {
		t.Fatalf("GetStationDetail failed: %v", err)
	}
	if !detail.IsSupercharger || len(detail.PricePeriods) != 2 || detail.ParkFee != "免费停车 1.5 小时" {
		t.Fatalf("unexpected station detail: %+v", detail)
	}
	if detail.PricePeriods[0].Label != "谷" || detail.PricePeriods[1].Label != "峰" {
		t.Fatalf("unexpected labels: %+v", detail.PricePeriods)
	}
}
