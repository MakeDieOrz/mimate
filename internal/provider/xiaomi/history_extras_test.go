package xiaomi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mimate/mimate/internal/provider"
)

func TestTripMonthsAndMonthStats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case EndpointTripQueryMonths:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"list": []map[string]interface{}{
						{"year": "2026", "months": []string{"01", "02", "11"}},
					},
				},
			})
		case EndpointTripMonthStats:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"commonStats": map[string]interface{}{"monthMileage": "1135.2", "availDays": 24},
					"dayStats": map[string]interface{}{
						"dayMileages":     []map[string]interface{}{{"date": "20261101", "mileage": "42.5"}},
						"maxTripMileage":  "74.2",
						"maxTripDuration": 4500000,
					},
					"energyStats": map[string]interface{}{
						"totalEnergyConsumption": "228.6",
						"avgEnergyConsumption":   "19.5",
						"bestEnergyConsumption":  "14.7",
						"drivingEnergyPercent":   "80",
						"tempCtrlEnergyPercent":  "12",
						"deviceEnergyPercent":    "4",
						"otherEnergyPercent":     "4",
					},
					"noaStats": map[string]interface{}{
						"adMileage":   "255",
						"adDuration":  28000000,
						"hnoaMileage": "247",
						"cnoaMileage": "8",
						"apaCnt":      6,
						"avpCnt":      23,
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

	months, err := c.FetchTripMonths(context.Background(), sess, "VID1")
	if err != nil || len(months) != 1 || months[0].Year != "2026" || len(months[0].Months) != 3 {
		t.Fatalf("unexpected trip months: %+v err=%v", months, err)
	}
	stats, err := c.FetchTripMonthStats(context.Background(), sess, "VID1", "202611")
	if err != nil {
		t.Fatalf("FetchTripMonthStats error: %v", err)
	}
	if stats.AvailDays != 24 || stats.MaxTripDurationSec != 4500 || stats.ADDurationSec != 28000 || stats.AVPCount != 23 {
		t.Fatalf("unexpected trip month stats: %+v", stats)
	}
	if len(stats.DailyMileages) != 1 || math.Abs(stats.TotalMileageKM-1135.2) > 1e-6 {
		t.Fatalf("unexpected daily mileage/total: %+v", stats)
	}
}

func TestChargeMonthsStatsYearAndPrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case EndpointChargeQueryMonths:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{"beginYear": "2026", "beginMonth": "8", "endYear": "2026", "endMonth": "12"},
			})
		case EndpointChargeMonthStats:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"totalChargeEnergy": "247.5",
					"totalPrice":        "99.00",
					"totalAcEnergy":     "247.5",
					"totalDcEnergy":     "0",
					"dayDetails":        []map[string]interface{}{{"day": 20261201, "acEnergy": "20.5", "dcEnergy": nil}},
				},
			})
		case EndpointChargeYearStats:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"totalChargeEnergy": "1342.6",
					"totalPrice":        "560.98",
					"totalAcEnergy":     "1302.7",
					"totalDcEnergy":     "39.9",
					"monthDetails":      []map[string]interface{}{{"month": 202612, "acEnergy": "247.5", "dcEnergy": "0"}},
				},
			})
		case EndpointChargePrice:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"defaultDcPrice":   "1.00",
					"defaultAcPrice":   "0.40",
					"useCustomAcPrice": true,
					"useCustomDcPrice": false,
					"customAcPrice":    "0.35",
					"customDcPrice":    "1.00",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}

	rng, err := c.FetchChargeMonthRange(context.Background(), sess, "VID1")
	if err != nil || rng.BeginYear != 2026 || rng.BeginMonth != 8 || rng.EndMonth != 12 {
		t.Fatalf("unexpected charge range: %+v err=%v", rng, err)
	}
	ms, err := c.FetchChargeMonthStats(context.Background(), sess, "VID1", "202612")
	if err != nil || ms.TotalPriceRMB != 99.0 || len(ms.DayDetails) != 1 || ms.DayDetails[0].ACEnergyKWh == nil || *ms.DayDetails[0].ACEnergyKWh != 20.5 {
		t.Fatalf("unexpected month stats: %+v err=%v", ms, err)
	}
	ys, err := c.FetchChargeYearStats(context.Background(), sess, "VID1", "2026")
	if err != nil || math.Abs(ys.TotalEnergyKWh-1342.6) > 1e-6 || len(ys.MonthDetails) != 1 {
		t.Fatalf("unexpected year stats: %+v err=%v", ys, err)
	}
	pc, err := c.FetchChargePriceConfig(context.Background(), sess, "VID1")
	if err != nil || !pc.UseCustomACPrice || pc.CustomACPrice != 0.35 || pc.DefaultDCPrice != 1.0 {
		t.Fatalf("unexpected price config: %+v err=%v", pc, err)
	}
}

func TestADPeriodDataAndEVADCodeCheck(t *testing.T) {
	code := 100000
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != EndpointEVADPeriod {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("sid") != ServiceID || r.Header.Get("serviceid") != "idcp-manage" || r.Header.Get("vid") != "VID1" {
			http.Error(w, "missing EVAD headers", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"code": code,
			"data": map[string]interface{}{
				"vid":         "VID1",
				"dayAdData":   []map[string]interface{}{{"date": "12.01", "humanMileage": "10", "adMileage": "5", "totalMileage": "15", "adMileagePercent": "33"}},
				"weekAdData":  []map[string]interface{}{{"date": "2026.12", "humanMileage": "100", "adMileage": "20", "totalMileage": "120", "adMileagePercent": "17"}},
				"monthAdData": []map[string]interface{}{{"date": "2026.11", "humanMileage": "800", "adMileage": "200", "totalMileage": "1000", "adMileagePercent": "20"}},
			},
		})
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL), WithExtraBaseURLs(srv.URL, srv.URL, srv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}

	pd, err := c.FetchADPeriodData(context.Background(), sess, "VID1")
	if err != nil || len(pd.DayData) != 1 || len(pd.WeekData) != 1 || len(pd.MonthData) != 1 {
		t.Fatalf("unexpected AD period data: %+v err=%v", pd, err)
	}
	code = 200
	if _, err := c.FetchADPeriodData(context.Background(), sess, "VID1"); err == nil {
		t.Fatal("expected error when EVAD period endpoint returns code != 100000")
	}
}

func TestVehicleConfigsOTADetailsSentryAndChargerVehicles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case EndpointCarConfigs:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"configItems": []map[string]interface{}{
						{"number": 1, "value": "0x02", "desc": "AWD All wheel drive", "chineseDesc": nil},
					},
				},
			})
		case EndpointOTAVersion:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{"displayVersion": "1.20.5", "swbPackageName": "SWB_1"},
			})
		case EndpointOTAUpgradeDesc:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{"shortDescription": "Release notes", "detailedDescription": "https://example.invalid/notes.html"},
			})
		case EndpointOTAUpgradeTask:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": nil,
			})
		case EndpointSentryEventTotal:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{"count": 3, "dayCount": 1},
			})
		case EndpointHomePileCarList:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"carList": []map[string]interface{}{
						{"vid": "VID1", "vin": "VIN1", "name": "Car1", "carPlate": "PLATE1", "status": 1},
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

	cfgs, err := c.FetchVehicleConfigs(context.Background(), sess, "VID1")
	if err != nil || len(cfgs) != 1 || cfgs[0].Value != "0x02" {
		t.Fatalf("unexpected configs: %+v err=%v", cfgs, err)
	}
	ota, err := c.FetchOTADetails(context.Background(), sess, "VID1")
	if err != nil || ota.DisplayVersion != "1.20.5" || ota.ShortDescription != "Release notes" || ota.HasPendingTask {
		t.Fatalf("unexpected ota details: %+v err=%v", ota, err)
	}
	sentry, err := c.FetchSentryEventTotal(context.Background(), sess, "VID1")
	if err != nil || sentry.TotalCount != 3 || sentry.DayCount != 1 {
		t.Fatalf("unexpected sentry total: %+v err=%v", sentry, err)
	}
	cars, err := c.ListHomeChargerVehicles(context.Background(), sess, "EQ1")
	if err != nil || len(cars) != 1 || cars[0].VID != "VID1" {
		t.Fatalf("unexpected charger vehicles: %+v err=%v", cars, err)
	}
}

func TestServiceRemindersRichTitleAndEquityPackages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case EndpointServiceTodoList:
			if r.Header.Get("x-user-agent") != "channel/car platform/carlife.ios" {
				http.Error(w, "bad x-user-agent", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{
					"records": []map[string]interface{}{
						{
							"reminderId": "R1",
							"time":       1735689600000,
							"hasUnread":  false,
							"content": map[string]interface{}{
								"title":       []map[string]interface{}{{"text": "PartA "}, {"text": "PartB"}},
								"description": "Active",
								"routerDesc":  "View",
							},
						},
					},
				},
			})
		case EndpointServiceReminders:
			if r.Header.Get("x-user-agent") != "channel/car platform/carlife.ios" {
				http.Error(w, "bad x-user-agent", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{
					"records": []map[string]interface{}{
						{
							"reminderId": "R1", // duplicate, must be deduped
							"time":       1735689600000,
							"content":    map[string]interface{}{"title": "Dup"},
						},
						{
							"reminderId": "R2",
							"time":       1735603200000,
							"content":    map[string]interface{}{"title": "PlainTitle", "description": "Desc2"},
						},
					},
				},
			})
		case EndpointEquityPackages:
			if r.Header.Get("x-user-agent") != "channel/car platform/car.ios" {
				http.Error(w, "bad x-user-agent", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{
					"baseBenefit": map[string]interface{}{
						"title": "Base", "statusText": "Active", "status": 2, "benefitType": "1",
						"benefitList": []map[string]string{{"a": "1"}, {"b": "2"}},
					},
					"servicePackageBenefit": []map[string]interface{}{
						{
							"benefitGroupId": "G1", "benefitType": "3", "title": "ServicePack",
							"startTime": 1704067200, "endTime": 1735689599, "status": 2, "statusText": "Active",
							"benefitList": []map[string]string{{"a": "1"}},
						},
					},
					"insureBenefit": []map[string]interface{}{
						{
							"benefitType": "6", "title": "Insurance",
							"startTime": 1704067200000, "endTime": 1735689599000, "status": 2, "statusText": "Active",
							"benefitList": []map[string]string{{"a": "1"}},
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

	rems, err := c.ListServiceReminders(context.Background(), sess, "VID1")
	if err != nil {
		t.Fatalf("ListServiceReminders error: %v", err)
	}
	if len(rems) != 2 || rems[0].Title != "PartA PartB" || rems[1].Title != "PlainTitle" {
		t.Fatalf("unexpected reminders: %+v", rems)
	}

	pkgs, err := c.ListEquityPackages(context.Background(), sess, "VID1")
	if err != nil {
		t.Fatalf("ListEquityPackages error: %v", err)
	}
	if len(pkgs) != 3 || pkgs[0].ItemCount != 2 {
		t.Fatalf("unexpected equity packages: %+v", pkgs)
	}
	if pkgs[1].StartedAt == nil || pkgs[2].StartedAt == nil {
		t.Fatalf("expected both second and millisecond timestamps parsed: %+v", pkgs)
	}
	if pkgs[1].StartedAt.Unix() != pkgs[2].StartedAt.Unix() {
		t.Fatalf("expected matching start timestamps (sec vs ms), got %v vs %v", pkgs[1].StartedAt, pkgs[2].StartedAt)
	}
}
