package xiaomi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

func TestHistoryTripsAndTracks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case EndpointTripList:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": []map[string]interface{}{
					{
						"dayStr": "20261221",
						"carTripList": []map[string]interface{}{
							{
								"tripId":          "trip_001",
								"tripStartTime":   "2026-12-21 08:00:00",
								"tripEndTime":     "2026-12-21 08:30:00",
								"drivingMileage":  18500,
								"drivingDuration": 1800000,
								"startLocation":   "Origin",
								"endLocation":     "Destination",
							},
						},
					},
				},
			})
		case EndpointTripDetail:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"tripId":                "trip_001",
					"tripStartTime":         "2026-12-21 08:00:00",
					"tripEndTime":           "2026-12-21 08:30:00",
					"drivingMileage":        18500,
					"drivingDuration":       1800000,
					"tripStartLongitude":    "116.3000",
					"tripStartLatitude":     "39.9000",
					"tripEndLongitude":      "116.4000",
					"tripEndLatitude":       "39.9500",
					"tripGpsType":           2,
					"avgSpeed":              "37.0",
					"maxSpeed":              102,
					"tripEnergyConsumption": "16.4",
					"totalPowerConsumption": "3.1",
					"idlePowerConsumption":  "0.1",
					"drivingPerformance":    []map[string]interface{}{{"item": "safety", "score": 96}},
					"energyPerformance":     []map[string]interface{}{{"item": "drive", "score": 88}},
				},
			})
		case EndpointTripTrack:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"locationType": 2,
					"locationTrack": []map[string]interface{}{
						{"times": "2026-12-21 08:00:00", "longitude": 116.3974, "latitude": 39.9093},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}

	trips, err := c.ListTrips(context.Background(), sess, "VID1", "20261221")
	if err != nil {
		t.Fatalf("ListTrips error: %v", err)
	}
	if len(trips) != 1 || math.Abs(trips[0].DistanceKM-18.5) > 1e-6 || trips[0].DurationSec != 1800 {
		t.Fatalf("unexpected trip record: %+v", trips)
	}
	if trips[0].StartedAt.UTC().Hour() != 0 {
		t.Fatalf("expected 08:00 CST -> 00:00 UTC, got %s", trips[0].StartedAt.UTC())
	}

	detail, err := c.GetTripDetail(context.Background(), sess, "VID1", "trip_001")
	if err != nil {
		t.Fatalf("GetTripDetail error: %v", err)
	}
	if detail.AvgSpeedKMH == nil || *detail.AvgSpeedKMH != 37.0 || detail.TotalPowerKWh == nil || *detail.TotalPowerKWh != 3.1 {
		t.Fatalf("unexpected trip detail: %+v", detail)
	}
	if len(detail.DrivingScores) != 1 || len(detail.EnergyBreakdown) != 1 {
		t.Fatalf("expected scores & energy breakdown, got %+v", detail)
	}

	pts, err := c.GetTripTrack(context.Background(), sess, "VID1", "trip_001")
	if err != nil {
		t.Fatalf("GetTripTrack error: %v", err)
	}
	if len(pts) != 1 {
		t.Fatalf("expected 1 point, got %d", len(pts))
	}
	if pts[0].WGS84Lat == pts[0].RawLat || pts[0].WGS84Lon == pts[0].RawLon {
		t.Fatalf("expected GCJ-02 -> WGS-84 conversion for locationType=2, got %+v", pts[0])
	}
}

func TestGetTripTrackLocationTypeZeroGCJ02Converted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != EndpointTripTrack {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"code": 200,
			"data": map[string]interface{}{
				"locationType": 0,
				"locationTrack": []map[string]interface{}{
					{"times": "2026-12-21 08:00:00", "longitude": 116.195104, "latitude": 39.807737},
				},
			},
		})
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}
	pts, err := c.GetTripTrack(context.Background(), sess, "VID1", "trip_002")
	if err != nil {
		t.Fatalf("GetTripTrack error: %v", err)
	}
	if len(pts) != 1 || pts[0].WGS84Lat == pts[0].RawLat || pts[0].WGS84Lon == pts[0].RawLon {
		t.Fatalf("expected GCJ-02 -> WGS-84 conversion for locationType=0 inside China, got %+v", pts)
	}
}

func TestHistoryChargesHomeWallboxAndPublicOrders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case EndpointChargeList:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": []map[string]interface{}{
					{
						"month": "202612",
						"list": []map[string]interface{}{
							{
								"chargeId":      "chg_1",
								"startTime":     1700000000000,
								"duration":      3600,
								"type":          "AC",
								"energy":        "20.0",
								"batteryEnergy": "18.0",
							},
						},
					},
				},
			})
		case EndpointHomePileList:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"piles": []map[string]interface{}{
						{"equipmentId": "EQ1", "name": "HomeWallbox", "onlineStatus": 1, "bindStatus": 1, "upgrade": 0},
					},
				},
			})
		case EndpointHomePileInfo:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"equipmentModel":  "XM-A07",
					"firmwareVersion": "1.2.8",
					"equipmentStatus": 1,
					"signalLevel":     4,
					"chargingPower":   "",
					"clockCharge":     map[string]interface{}{"status": 2},
				},
			})
		case EndpointHomePileStats:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"monthChargingQuantity": "123.4567",
					"yearChargingQuantity":  "1200.5000",
				},
			})
		case EndpointHomePileHistory:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"list": []map[string]interface{}{
						{
							"tradeId":           10001,
							"chargingStartTime": 1700010000000,
							"chargingEndTime":   1700031600000,
							"chargingQuantity":  "42.1250",
							"time":              360,
							"errorCode":         "",
						},
					},
				},
			})
		case EndpointPublicOrderList:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"list": []map[string]interface{}{
						{
							"orderId":     "ORD1",
							"stationName": "Station A",
							"createTime":  1700050000000,
							"energy":      "30.500",
							"fee":         "45.75",
							"orderStatus": 50,
							"points":      map[string]interface{}{"pointsCount": 10},
							"card":        map[string]interface{}{"cardDeductAmount": "5.00"},
						},
						{
							"orderId":     "ORD2",
							"stationName": "Station B",
							"createTime":  1700050000000,
							"energy":      nil,
							"fee":         "0",
							"orderStatus": 60,
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}

	charges, err := c.ListCharges(context.Background(), sess, "VID1", "202612")
	if err != nil {
		t.Fatalf("ListCharges error: %v", err)
	}
	if len(charges) != 1 || charges[0].LossPercent == nil || math.Abs(*charges[0].LossPercent-10.0) > 1e-6 {
		t.Fatalf("expected 10%% charging loss, got %+v", charges)
	}

	piles, err := c.ListHomeChargers(context.Background(), sess)
	if err != nil || len(piles) != 1 || piles[0].FirmwareVersion != "1.2.8" || piles[0].ClockChargeStatus == nil || *piles[0].ClockChargeStatus != 2 {
		t.Fatalf("unexpected piles: %+v err=%v", piles, err)
	}

	stats, err := c.GetHomeChargerStats(context.Background(), sess, "EQ1", time.Now())
	if err != nil || math.Abs(stats.MonthKWh-123.4567) > 1e-6 {
		t.Fatalf("unexpected stats: %+v err=%v", stats, err)
	}

	hist, err := c.ListHomeChargerHistory(context.Background(), sess, "EQ1", time.Time{}, time.Time{})
	if err != nil || len(hist) != 1 || hist[0].ActiveMinutes != 360 || math.Abs(hist[0].MeterEnergyKWh-42.125) > 1e-6 {
		t.Fatalf("unexpected history: %+v err=%v", hist, err)
	}

	orders, err := c.ListPublicChargeOrders(context.Background(), sess, 1, 20)
	if err != nil || len(orders) != 2 {
		t.Fatalf("unexpected orders: %+v err=%v", orders, err)
	}
	if !orders[0].Completed || orders[0].FeeRMB != 45.75 || orders[0].CardDeductRMB != 5.0 {
		t.Fatalf("unexpected completed order: %+v", orders[0])
	}
	if orders[1].Completed || orders[1].EnergyKWh != nil {
		t.Fatalf("expected cancelled order with nil energy, got %+v", orders[1])
	}
}

func TestHistoryADStatsMaintenanceTrafficOTAInbox(t *testing.T) {
	evadCode := 100000
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case EndpointEVADPersonal:
			if r.Header.Get("sid") != ServiceID || r.Header.Get("serviceid") != "idcp-manage" || r.Header.Get("vid") != "VID1" || r.Header.Get("servicetoken") != "tok" {
				http.Error(w, "missing EVAD headers", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": evadCode,
				"data": map[string]interface{}{
					"vid":          "VID1",
					"date":         "2026-12-21",
					"adActiveDays": "120",
					"adMileage":    "1500",
					"hnoaMileage":  "1400",
					"cnoaMileage":  "100",
					"parkingCnt":   "50",
				},
			})
		case EndpointEVADOdometry:
			if r.Header.Get("sid") != ServiceID || r.Header.Get("serviceid") != "idcp-manage" || r.Header.Get("vid") != "VID1" || r.Header.Get("servicetoken") != "tok" {
				http.Error(w, "missing EVAD headers", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 100000,
				"data": map[string]interface{}{
					"odometry": []map[string]interface{}{
						{"vid": "VID1", "noa": 1495.1234, "lcc": 4.8766, "acc": 0.0},
					},
				},
			})
		case EndpointMaintenancePlan:
			if r.Header.Get("x-user-agent") != "channel/car platform/carlife.ios" {
				http.Error(w, "bad x-user-agent", http.StatusBadRequest)
				return
			}
			var arr []map[string]string
			if err := json.NewDecoder(r.Body).Decode(&arr); err != nil || len(arr) != 1 || arr[0]["vid"] != "VID1" {
				http.Error(w, "expected array body", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{
					"serviceFloor": []map[string]interface{}{
						{"code": "BRAKE_FLUID", "name": "Brake Fluid", "processPercent": 50.0, "needMaintenance": false, "warningTip": "ok", "resetMode": "mobile"},
						{"code": "ENGINE_COOLANT", "name": "Coolant", "processPercent": 70.0, "needMaintenance": false, "warningTip": "ok", "resetMode": "mobile"},
						{"code": "CABIN_AIR_FILTER", "name": "Cabin Filter", "processPercent": 40.0, "needMaintenance": false, "warningTip": "ok", "resetMode": "vehicle"},
						{"code": "HEPA_CABIN_FILTER", "name": "HEPA Filter", "processPercent": 40.0, "needMaintenance": false, "warningTip": "ok", "resetMode": "vehicle"},
					},
				},
			})
		case EndpointTrafficCard:
			if r.Header.Get("x-user-agent") != "channel/car platform/car.ios" {
				http.Error(w, "bad x-user-agent", http.StatusBadRequest)
				return
			}
			var arr []map[string]string
			if err := json.NewDecoder(r.Body).Decode(&arr); err != nil || len(arr) != 1 {
				http.Error(w, "expected array body", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{
					"content": map[string]interface{}{
						"currentPackageName": "Standard",
						"surplus":            "100",
						"total":              "365",
						"unit":               "d",
					},
				},
			})
		case EndpointOTAVersion:
			if r.Method != http.MethodGet || r.URL.Query().Get("vid") != "VID1" {
				http.Error(w, "bad ota request", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{"displayVersion": "1.20.5", "swbPackageName": "SWB_TEST"},
			})
		case EndpointParkingTime:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{"parkingTime": "47m"},
			})
		case EndpointInboxMessages:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"messages": []map[string]interface{}{
						{
							"msgId":      "999",
							"tabType":    "car",
							"groupType":  "charge_status",
							"groupName":  "Charging",
							"readStatus": 0,
							"timestamp":  1700060000000,
							"msgContent": map[string]string{"title": "Car", "content": "Done"},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL), WithExtraBaseURLs(srv.URL, srv.URL, srv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}

	ad, err := c.FetchADSummary(context.Background(), sess, "VID1")
	if err != nil {
		t.Fatalf("FetchADSummary error: %v", err)
	}
	if ad.ActiveDays != 120 || math.Abs(ad.NOAMileageKM-1495.1234) > 1e-6 {
		t.Fatalf("unexpected AD summary: %+v", ad)
	}

	evadCode = 200 // EVAD requires code == 100000, not 200.
	if _, err := c.FetchADSummary(context.Background(), sess, "VID1"); err == nil {
		t.Fatal("expected error when EVAD returns code != 100000")
	}

	maint, err := c.FetchMaintenancePlan(context.Background(), sess, "VID1")
	if err != nil || len(maint) != 4 || maint[0].Code != "BRAKE_FLUID" {
		t.Fatalf("unexpected maintenance plan: %+v err=%v", maint, err)
	}

	quota, err := c.FetchTrafficQuota(context.Background(), sess, "VID1")
	if err != nil || quota.Surplus != 100 || quota.Total != 365 {
		t.Fatalf("unexpected traffic quota: %+v err=%v", quota, err)
	}

	ota, err := c.FetchOTAStatus(context.Background(), sess, "VID1")
	if err != nil || ota.DisplayVersion != "1.20.5" {
		t.Fatalf("unexpected OTA status: %+v err=%v", ota, err)
	}

	ptime, err := c.FetchParkingTime(context.Background(), sess, "VID1")
	if err != nil || ptime != "47m" {
		t.Fatalf("unexpected parking time: %q err=%v", ptime, err)
	}

	msgs, err := c.ListInboxMessages(context.Background(), sess, "car", 10)
	if err != nil || len(msgs) != 1 || msgs[0].GroupType != "charge_status" {
		t.Fatalf("unexpected inbox messages: %+v err=%v", msgs, err)
	}
}

func TestRetailPathAllowlistBlocksCheckout(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL), WithExtraBaseURLs(srv.URL, srv.URL, srv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}
	var out map[string]interface{}

	if err := c.postCarshopReadOnly(context.Background(), "/mtop/order/create", sess, nil, &out); !errors.Is(err, ErrUntrustedHost) {
		t.Fatalf("expected ErrUntrustedHost for disallowed carshop path, got %v", err)
	}
	if err := c.postRetailReadOnly(context.Background(), "/mtop/cart/add", sess, nil, &out); !errors.Is(err, ErrUntrustedHost) {
		t.Fatalf("expected ErrUntrustedHost for disallowed retail path, got %v", err)
	}
	if err := c.postEVAD(context.Background(), "/admin/delete", "VID1", sess, nil, &out); !errors.Is(err, ErrUntrustedHost) {
		t.Fatalf("expected ErrUntrustedHost for disallowed EVAD path, got %v", err)
	}
	if hit {
		t.Fatal("disallowed path must never contact upstream server")
	}
}
