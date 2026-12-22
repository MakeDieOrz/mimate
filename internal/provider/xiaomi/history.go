package xiaomi

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mimate/mimate/internal/geo"
	"github.com/mimate/mimate/internal/provider"
)

var _ provider.HistoryProvider = (*Client)(nil)

// Fixed CST (+08:00) avoids requiring /usr/share/zoneinfo in FROM scratch containers.
var chinaTZ = time.FixedZone("CST", 8*3600)

func (c *Client) deviceBodyMap() map[string]interface{} {
	return map[string]interface{}{
		"deviceOsType":     c.deviceHeader["deviceostype"],
		"deviceOsVersion":  c.deviceHeader["deviceosversion"],
		"deviceAppVersion": c.deviceHeader["deviceappversion"],
		"deviceModel":      c.deviceHeader["devicemodel"],
		"deviceVendor":     c.deviceHeader["devicevendor"],
	}
}

func parseXiaomiTime(v interface{}) time.Time {
	if v == nil {
		return time.Time{}
	}
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return time.Time{}
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return unixAuto(n)
		}
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", s, chinaTZ); err == nil {
			return t.UTC()
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC()
		}
		return time.Time{}
	}
	if f := asFloatPtr(v); f != nil && *f > 0 {
		return unixAuto(int64(*f))
	}
	return time.Time{}
}

func unixAuto(n int64) time.Time {
	if n > 1e12 {
		return time.UnixMilli(n).UTC()
	}
	if n > 1e9 {
		return time.Unix(n, 0).UTC()
	}
	return time.Time{}
}

func checkMobileOK(endpoint string, code int) error {
	if code != 0 && code != 200 {
		return fmt.Errorf("%w: %s code %d", ErrInvalidResponse, endpoint, code)
	}
	return nil
}

// ListTrips queries official cloud trip summaries starting backward from beginDate (YYYYMMDD).
// Upstream units: drivingMileage is meters, drivingDuration is milliseconds.
func (c *Client) ListTrips(ctx context.Context, sess provider.ServiceSession, vid, beginDate string) ([]provider.TripRecord, error) {
	if vid == "" {
		return nil, ErrInvalidInput
	}
	if beginDate == "" {
		beginDate = time.Now().In(chinaTZ).Format("20060102")
	}
	body := map[string]interface{}{
		"vid":       vid,
		"direction": 1,
		"beginDate": beginDate,
	}
	var env struct {
		Code int `json:"code"`
		Data []struct {
			DayStr      string `json:"dayStr"`
			CarTripList []struct {
				TripID          string      `json:"tripId"`
				TripStartTime   interface{} `json:"tripStartTime"`
				TripEndTime     interface{} `json:"tripEndTime"`
				DrivingMileage  interface{} `json:"drivingMileage"`
				DrivingDuration interface{} `json:"drivingDuration"`
				StartLocation   string      `json:"startLocation"`
				EndLocation     string      `json:"endLocation"`
			} `json:"carTripList"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointTripList, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointTripList, env.Code); err != nil {
		return nil, err
	}

	var out []provider.TripRecord
	for _, day := range env.Data {
		for _, item := range day.CarTripList {
			if item.TripID == "" {
				continue
			}
			var distKM float64
			if m := asFloatPtr(item.DrivingMileage); m != nil {
				distKM = *m / 1000.0
			}
			var durSec int64
			if ms := asFloatPtr(item.DrivingDuration); ms != nil {
				durSec = int64(*ms / 1000.0)
			}
			out = append(out, provider.TripRecord{
				ExternalID:    item.TripID,
				StartedAt:     parseXiaomiTime(item.TripStartTime),
				EndedAt:       parseXiaomiTime(item.TripEndTime),
				DurationSec:   durSec,
				DistanceKM:    distKM,
				StartLocation: item.StartLocation,
				EndLocation:   item.EndLocation,
				DayStr:        day.DayStr,
			})
		}
	}
	return out, nil
}

// GetTripDetail retrieves detailed metrics, scores, and energy breakdown for a single trip.
func (c *Client) GetTripDetail(ctx context.Context, sess provider.ServiceSession, vid, tripID string) (provider.TripDetail, error) {
	if vid == "" || tripID == "" {
		return provider.TripDetail{}, ErrInvalidInput
	}
	body := map[string]interface{}{
		"vid":    vid,
		"tripId": tripID,
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			TripID                string      `json:"tripId"`
			TripStartTime         interface{} `json:"tripStartTime"`
			TripEndTime           interface{} `json:"tripEndTime"`
			DrivingDuration       interface{} `json:"drivingDuration"`
			DrivingMileage        interface{} `json:"drivingMileage"`
			TripStartLongitude    interface{} `json:"tripStartLongitude"`
			TripStartLatitude     interface{} `json:"tripStartLatitude"`
			TripEndLongitude      interface{} `json:"tripEndLongitude"`
			TripEndLatitude       interface{} `json:"tripEndLatitude"`
			TripGPSType           int         `json:"tripGpsType"`
			TripStartLocation     string      `json:"tripStartLocation"`
			TripEndLocation       string      `json:"tripEndLocation"`
			AvgSpeed              interface{} `json:"avgSpeed"`
			MaxSpeed              interface{} `json:"maxSpeed"`
			NOAMileage            interface{} `json:"noaMileage"`
			LCCAccMileage         interface{} `json:"lccAccMileage"`
			TripEnergyConsumption interface{} `json:"tripEnergyConsumption"`
			TotalPowerConsumption interface{} `json:"totalPowerConsumption"`
			IdlePowerConsumption  interface{} `json:"idlePowerConsumption"`
			DrivingPerformance    []struct {
				Item  string      `json:"item"`
				Score interface{} `json:"score"`
			} `json:"drivingPerformance"`
			EnergyPerformance []struct {
				Item  string      `json:"item"`
				Score interface{} `json:"score"`
			} `json:"energyPerformance"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointTripDetail, sess, body, &env); err != nil {
		return provider.TripDetail{}, err
	}
	if err := checkMobileOK(EndpointTripDetail, env.Code); err != nil {
		return provider.TripDetail{}, err
	}

	d := env.Data
	var distKM float64
	if m := asFloatPtr(d.DrivingMileage); m != nil {
		distKM = *m / 1000.0
	}
	var durSec int64
	if ms := asFloatPtr(d.DrivingDuration); ms != nil {
		durSec = int64(*ms / 1000.0)
	}
	detail := provider.TripDetail{
		TripRecord: provider.TripRecord{
			ExternalID:    d.TripID,
			StartedAt:     parseXiaomiTime(d.TripStartTime),
			EndedAt:       parseXiaomiTime(d.TripEndTime),
			DurationSec:   durSec,
			DistanceKM:    distKM,
			StartLocation: d.TripStartLocation,
			EndLocation:   d.TripEndLocation,
		},
		AvgSpeedKMH:                  asFloatPtr(d.AvgSpeed),
		MaxSpeedKMH:                  asFloatPtr(d.MaxSpeed),
		EnergyConsumptionKWhPer100KM: asFloatPtr(d.TripEnergyConsumption),
		TotalPowerKWh:                asFloatPtr(d.TotalPowerConsumption),
		IdlePowerKWh:                 asFloatPtr(d.IdlePowerConsumption),
		NOAMileageKM:                 asFloatPtr(d.NOAMileage),
		LCCMileageKM:                 asFloatPtr(d.LCCAccMileage),
		StartLat:                     asFloatPtr(d.TripStartLatitude),
		StartLon:                     asFloatPtr(d.TripStartLongitude),
		EndLat:                       asFloatPtr(d.TripEndLatitude),
		EndLon:                       asFloatPtr(d.TripEndLongitude),
		GPSType:                      d.TripGPSType,
	}
	for _, s := range d.DrivingPerformance {
		if sc := asFloatPtr(s.Score); sc != nil {
			detail.DrivingScores = append(detail.DrivingScores, provider.TripScoreItem{Item: s.Item, Score: *sc})
		}
	}
	for _, s := range d.EnergyPerformance {
		if sc := asFloatPtr(s.Score); sc != nil {
			detail.EnergyBreakdown = append(detail.EnergyBreakdown, provider.TripScoreItem{Item: s.Item, Score: *sc})
		}
	}
	return detail, nil
}

// GetTripTrack fetches timestamped GPS points for a trip and normalizes GCJ-02 to WGS-84.
func (c *Client) GetTripTrack(ctx context.Context, sess provider.ServiceSession, vid, tripID string) ([]provider.TripTrackPoint, error) {
	if vid == "" || tripID == "" {
		return nil, ErrInvalidInput
	}
	body := map[string]interface{}{
		"vid":    vid,
		"tripId": tripID,
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			LocationType  int `json:"locationType"`
			LocationTrack []struct {
				Times     interface{} `json:"times"`
				Longitude interface{} `json:"longitude"`
				Latitude  interface{} `json:"latitude"`
			} `json:"locationTrack"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointTripTrack, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointTripTrack, env.Code); err != nil {
		return nil, err
	}

	locType := env.Data.LocationType
	out := make([]provider.TripTrackPoint, 0, len(env.Data.LocationTrack))
	for _, p := range env.Data.LocationTrack {
		lat := asFloatPtr(p.Latitude)
		lon := asFloatPtr(p.Longitude)
		if lat == nil || lon == nil {
			continue
		}
		wLat, wLon := *lat, *lon
		// Xiaomi trip track API returns GCJ-02 coordinates with locationType 0 (or 2).
		if (locType == 0 || locType == 2) && !geo.OutOfChina(*lat, *lon) {
			wLat, wLon = geo.GCJ02ToWGS84(*lat, *lon)
		}
		out = append(out, provider.TripTrackPoint{
			Timestamp: parseXiaomiTime(p.Times),
			RawLat:    *lat,
			RawLon:    *lon,
			WGS84Lat:  wLat,
			WGS84Lon:  wLon,
			CoordType: locType,
		})
	}
	return out, nil
}

// ListCharges queries the official vehicle charging ledger starting backward from beginMonth (YYYYMM).
func (c *Client) ListCharges(ctx context.Context, sess provider.ServiceSession, vid, beginMonth string) ([]provider.ChargeRecord, error) {
	if vid == "" {
		return nil, ErrInvalidInput
	}
	if beginMonth == "" {
		beginMonth = time.Now().In(chinaTZ).Format("200601")
	}
	body := map[string]interface{}{
		"vid":        vid,
		"direction":  1,
		"beginMonth": beginMonth,
	}
	var env struct {
		Code int `json:"code"`
		Data []struct {
			Month string `json:"month"`
			List  []struct {
				ChargeID      interface{} `json:"chargeId"`
				StartTime     interface{} `json:"startTime"`
				Duration      interface{} `json:"duration"`
				Type          string      `json:"type"`
				Energy        interface{} `json:"energy"`
				BatteryEnergy interface{} `json:"batteryEnergy"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointChargeList, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointChargeList, env.Code); err != nil {
		return nil, err
	}

	var out []provider.ChargeRecord
	for _, group := range env.Data {
		for _, item := range group.List {
			cid := stringifyScalar(item.ChargeID)
			var durSec int64
			if d := asFloatPtr(item.Duration); d != nil {
				durSec = int64(*d)
			}
			var inKWh, batKWh float64
			if e := asFloatPtr(item.Energy); e != nil {
				inKWh = *e
			}
			if b := asFloatPtr(item.BatteryEnergy); b != nil {
				batKWh = *b
			}
			var lossPtr *float64
			if inKWh > 0 && batKWh > 0 && batKWh <= inKWh {
				loss := (1.0 - batKWh/inKWh) * 100.0
				lossPtr = &loss
			}
			out = append(out, provider.ChargeRecord{
				ExternalID:       cid,
				Month:            group.Month,
				StartedAt:        parseXiaomiTime(item.StartTime),
				DurationSec:      durSec,
				ChargeType:       item.Type,
				EnergyInputKWh:   inKWh,
				BatteryEnergyKWh: batKWh,
				LossPercent:      lossPtr,
			})
		}
	}
	return out, nil
}

// ListHomeChargers lists bound Xiaomi residential wallbox chargers and enriches each with pile-info (best-effort).
func (c *Client) ListHomeChargers(ctx context.Context, sess provider.ServiceSession) ([]provider.HomeCharger, error) {
	var env struct {
		Code int `json:"code"`
		Data struct {
			Piles []struct {
				EquipmentID  string `json:"equipmentId"`
				Name         string `json:"name"`
				OnlineStatus int    `json:"onlineStatus"`
				BindStatus   int    `json:"bindStatus"`
				Upgrade      int    `json:"upgrade"`
			} `json:"piles"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointHomePileList, sess, ProfileFor(sess.DeviceProfile).BodyMap(), &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointHomePileList, env.Code); err != nil {
		return nil, err
	}

	out := make([]provider.HomeCharger, 0, len(env.Data.Piles))
	for _, p := range env.Data.Piles {
		hc := provider.HomeCharger{
			EquipmentID:      p.EquipmentID,
			Name:             p.Name,
			OnlineStatus:     p.OnlineStatus,
			BindStatus:       p.BindStatus,
			UpgradeAvailable: p.Upgrade != 0,
		}
		if p.EquipmentID != "" {
			infoBody := ProfileFor(sess.DeviceProfile).BodyMap()
			infoBody["equipmentId"] = p.EquipmentID
			var infoEnv struct {
				Code int `json:"code"`
				Data struct {
					EquipmentModel  string      `json:"equipmentModel"`
					FirmwareVersion string      `json:"firmwareVersion"`
					EquipmentStatus int         `json:"equipmentStatus"`
					SignalLevel     int         `json:"signalLevel"`
					ChargingPower   interface{} `json:"chargingPower"`
					ClockCharge     *struct {
						Status int `json:"status"`
					} `json:"clockCharge"`
				} `json:"data"`
			}
			if err := c.postMobile(ctx, EndpointHomePileInfo, sess, infoBody, &infoEnv); err == nil && (infoEnv.Code == 0 || infoEnv.Code == 200) {
				hc.Model = infoEnv.Data.EquipmentModel
				hc.FirmwareVersion = infoEnv.Data.FirmwareVersion
				hc.EquipmentStatus = infoEnv.Data.EquipmentStatus
				hc.SignalLevel = infoEnv.Data.SignalLevel
				if pw := asFloatPtr(infoEnv.Data.ChargingPower); pw != nil {
					hc.ChargingPowerKW = pw
				}
				if infoEnv.Data.ClockCharge != nil {
					st := infoEnv.Data.ClockCharge.Status
					hc.ClockChargeStatus = &st
				}
			}
		}
		out = append(out, hc)
	}
	return out, nil
}

// GetHomeChargerStats returns monthly and yearly metered energy totals for a Xiaomi wallbox charger.
func (c *Client) GetHomeChargerStats(ctx context.Context, sess provider.ServiceSession, equipmentID string, at time.Time) (provider.HomeChargerStats, error) {
	if equipmentID == "" {
		return provider.HomeChargerStats{}, ErrInvalidInput
	}
	if at.IsZero() {
		at = time.Now()
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["equipmentId"] = equipmentID
	body["time"] = at.UnixMilli()

	var env struct {
		Code int `json:"code"`
		Data struct {
			MonthChargingQuantity interface{} `json:"monthChargingQuantity"`
			YearChargingQuantity  interface{} `json:"yearChargingQuantity"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointHomePileStats, sess, body, &env); err != nil {
		return provider.HomeChargerStats{}, err
	}
	if err := checkMobileOK(EndpointHomePileStats, env.Code); err != nil {
		return provider.HomeChargerStats{}, err
	}
	stats := provider.HomeChargerStats{EquipmentID: equipmentID}
	if m := asFloatPtr(env.Data.MonthChargingQuantity); m != nil {
		stats.MonthKWh = *m
	}
	if y := asFloatPtr(env.Data.YearChargingQuantity); y != nil {
		stats.YearKWh = *y
	}
	return stats, nil
}

// ListHomeChargerHistory fetches wallbox metered charging records in [start, end].
// Note: chargingEndTime - chargingStartTime is the total plug-in window; time is active minutes.
func (c *Client) ListHomeChargerHistory(ctx context.Context, sess provider.ServiceSession, equipmentID string, start, end time.Time) ([]provider.HomeChargerSession, error) {
	if equipmentID == "" {
		return nil, ErrInvalidInput
	}
	if end.IsZero() {
		end = time.Now()
	}
	if start.IsZero() {
		start = end.AddDate(0, 0, -30)
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["equipmentId"] = equipmentID
	body["startTime"] = start.UnixMilli()
	body["endTime"] = end.UnixMilli()
	body["pageNum"] = nil
	body["pageSize"] = nil

	var env struct {
		Code int `json:"code"`
		Data struct {
			List []struct {
				TradeID           interface{} `json:"tradeId"`
				ChargingStartTime interface{} `json:"chargingStartTime"`
				ChargingEndTime   interface{} `json:"chargingEndTime"`
				ChargingQuantity  interface{} `json:"chargingQuantity"`
				Time              interface{} `json:"time"`
				ErrorCode         string      `json:"errorCode"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointHomePileHistory, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointHomePileHistory, env.Code); err != nil {
		return nil, err
	}

	out := make([]provider.HomeChargerSession, 0, len(env.Data.List))
	for _, item := range env.Data.List {
		sessRec := provider.HomeChargerSession{
			TradeID:     stringifyScalar(item.TradeID),
			PlugStartAt: parseXiaomiTime(item.ChargingStartTime),
			PlugEndAt:   parseXiaomiTime(item.ChargingEndTime),
			ErrorCode:   item.ErrorCode,
		}
		if mins, ok := asInt(item.Time); ok {
			sessRec.ActiveMinutes = mins
		}
		if q := asFloatPtr(item.ChargingQuantity); q != nil {
			sessRec.MeterEnergyKWh = *q
		}
		out = append(out, sessRec)
	}
	return out, nil
}

// ListPublicChargeOrders fetches public supercharging and partner fast-charging orders.
// Completed normal orders have OrderStatus == 50 (Completed=true); 60 indicates cancelled/zero-kWh.
func (c *Client) ListPublicChargeOrders(ctx context.Context, sess provider.ServiceSession, pageNum, pageSize int) ([]provider.PublicChargeOrder, error) {
	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["pageNum"] = pageNum
	body["pageSize"] = pageSize

	var env struct {
		Code int `json:"code"`
		Data struct {
			List []struct {
				OrderID     string      `json:"orderId"`
				StationName string      `json:"stationName"`
				CreateTime  interface{} `json:"createTime"`
				Energy      interface{} `json:"energy"`
				Fee         interface{} `json:"fee"`
				OrderStatus int         `json:"orderStatus"`
				Points      *struct {
					PointsCount interface{} `json:"pointsCount"`
				} `json:"points"`
				Card *struct {
					CardDeductAmount interface{} `json:"cardDeductAmount"`
				} `json:"card"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointPublicOrderList, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointPublicOrderList, env.Code); err != nil {
		return nil, err
	}

	out := make([]provider.PublicChargeOrder, 0, len(env.Data.List))
	for _, item := range env.Data.List {
		order := provider.PublicChargeOrder{
			OrderID:     item.OrderID,
			StationName: item.StationName,
			CreatedAt:   parseXiaomiTime(item.CreateTime),
			EnergyKWh:   asFloatPtr(item.Energy),
			OrderStatus: item.OrderStatus,
			Completed:   item.OrderStatus == 50,
		}
		if f := asFloatPtr(item.Fee); f != nil {
			order.FeeRMB = *f
		}
		if item.Points != nil {
			if pts, ok := asInt(item.Points.PointsCount); ok {
				order.PointsCount = pts
			}
		}
		if item.Card != nil {
			if cd := asFloatPtr(item.Card.CardDeductAmount); cd != nil {
				order.CardDeductRMB = *cd
			}
		}
		out = append(out, order)
	}
	return out, nil
}

// FetchADSummary fetches personal assisted-driving stats and cumulative odometry from cloud.evad.xiaomi.com.
// EVAD endpoints signal success with code == 100000.
func (c *Client) FetchADSummary(ctx context.Context, sess provider.ServiceSession, vid string) (provider.ADSummary, error) {
	if vid == "" {
		return provider.ADSummary{}, ErrInvalidInput
	}
	reqBody := map[string]string{"vid": vid}

	var personalEnv struct {
		Code int `json:"code"`
		Data struct {
			VID          string      `json:"vid"`
			Date         string      `json:"date"`
			ADActiveDays interface{} `json:"adActiveDays"`
			ADMileage    interface{} `json:"adMileage"`
			HNOAMileage  interface{} `json:"hnoaMileage"`
			CNOAMileage  interface{} `json:"cnoaMileage"`
			ParkingCnt   interface{} `json:"parkingCnt"`
		} `json:"data"`
	}
	if err := c.postEVAD(ctx, EndpointEVADPersonal, vid, sess, reqBody, &personalEnv); err != nil {
		return provider.ADSummary{}, err
	}
	if personalEnv.Code != 100000 {
		return provider.ADSummary{}, fmt.Errorf("%w: %s code %d", ErrInvalidResponse, EndpointEVADPersonal, personalEnv.Code)
	}

	var odoEnv struct {
		Code int `json:"code"`
		Data struct {
			Odometry []struct {
				VID string      `json:"vid"`
				LCC interface{} `json:"lcc"`
				ACC interface{} `json:"acc"`
				NOA interface{} `json:"noa"`
			} `json:"odometry"`
		} `json:"data"`
	}
	if err := c.postEVAD(ctx, EndpointEVADOdometry, vid, sess, reqBody, &odoEnv); err != nil {
		return provider.ADSummary{}, err
	}
	if odoEnv.Code != 100000 {
		return provider.ADSummary{}, fmt.Errorf("%w: %s code %d", ErrInvalidResponse, EndpointEVADOdometry, odoEnv.Code)
	}

	summary := provider.ADSummary{
		VID:  vid,
		Date: personalEnv.Data.Date,
	}
	if d, ok := asInt(personalEnv.Data.ADActiveDays); ok {
		summary.ActiveDays = d
	}
	if f := asFloatPtr(personalEnv.Data.ADMileage); f != nil {
		summary.TotalMileageKM = *f
	}
	if f := asFloatPtr(personalEnv.Data.HNOAMileage); f != nil {
		summary.HNOAMileageKM = *f
	}
	if f := asFloatPtr(personalEnv.Data.CNOAMileage); f != nil {
		summary.CNOAMileageKM = *f
	}
	if p, ok := asInt(personalEnv.Data.ParkingCnt); ok {
		summary.ParkingCount = p
	}

	idx := -1
	for i, o := range odoEnv.Data.Odometry {
		if o.VID == vid {
			idx = i
			break
		}
	}
	if idx == -1 && len(odoEnv.Data.Odometry) == 1 {
		idx = 0
	}
	if idx >= 0 {
		o := odoEnv.Data.Odometry[idx]
		if f := asFloatPtr(o.NOA); f != nil {
			summary.NOAMileageKM = *f
		}
		if f := asFloatPtr(o.LCC); f != nil {
			summary.LCCMileageKM = *f
		}
		if f := asFloatPtr(o.ACC); f != nil {
			summary.ACCMileageKM = *f
		}
	}
	return summary, nil
}

// FetchMaintenancePlan reads vehicle consumable life percentages from the strictly allowlisted carshop read-only path.
func (c *Client) FetchMaintenancePlan(ctx context.Context, sess provider.ServiceSession, vid string) ([]provider.MaintenanceItem, error) {
	if vid == "" {
		return nil, ErrInvalidInput
	}
	body := []map[string]string{{"vid": vid}}
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			ServiceFloor []struct {
				Code            string      `json:"code"`
				Name            string      `json:"name"`
				ProcessPercent  interface{} `json:"processPercent"`
				NeedMaintenance bool        `json:"needMaintenance"`
				WarningTip      string      `json:"warningTip"`
				ResetMode       string      `json:"resetMode"`
			} `json:"serviceFloor"`
		} `json:"data"`
	}
	if err := c.postCarshopReadOnly(ctx, EndpointMaintenancePlan, sess, body, &env); err != nil {
		return nil, err
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("%w: %s code %d (%s)", ErrInvalidResponse, EndpointMaintenancePlan, env.Code, env.Message)
	}

	out := make([]provider.MaintenanceItem, 0, len(env.Data.ServiceFloor))
	for _, s := range env.Data.ServiceFloor {
		item := provider.MaintenanceItem{
			Code:            s.Code,
			Name:            s.Name,
			NeedMaintenance: s.NeedMaintenance,
			WarningTip:      s.WarningTip,
			ResetMode:       s.ResetMode,
		}
		if pct := asFloatPtr(s.ProcessPercent); pct != nil {
			item.RemainingPct = *pct
		}
		out = append(out, item)
	}
	return out, nil
}

// FetchTrafficQuota reads the vehicle network package balance from the strictly allowlisted retail read-only path.
func (c *Client) FetchTrafficQuota(ctx context.Context, sess provider.ServiceSession, vid string) (provider.TrafficQuota, error) {
	if vid == "" {
		return provider.TrafficQuota{}, ErrInvalidInput
	}
	body := []map[string]string{{"vid": vid}}
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Content struct {
				CurrentPackageName string      `json:"currentPackageName"`
				Surplus            interface{} `json:"surplus"`
				Total              interface{} `json:"total"`
				Unit               string      `json:"unit"`
			} `json:"content"`
		} `json:"data"`
	}
	if err := c.postRetailReadOnly(ctx, EndpointTrafficCard, sess, body, &env); err != nil {
		return provider.TrafficQuota{}, err
	}
	if env.Code != 0 {
		return provider.TrafficQuota{}, fmt.Errorf("%w: %s code %d (%s)", ErrInvalidResponse, EndpointTrafficCard, env.Code, env.Message)
	}
	q := provider.TrafficQuota{
		PackageName: env.Data.Content.CurrentPackageName,
		Unit:        env.Data.Content.Unit,
	}
	if s := asFloatPtr(env.Data.Content.Surplus); s != nil {
		q.Surplus = *s
	}
	if t := asFloatPtr(env.Data.Content.Total); t != nil {
		q.Total = *t
	}
	return q, nil
}

// FetchOTAStatus retrieves the current vehicle firmware version metadata.
func (c *Client) FetchOTAStatus(ctx context.Context, sess provider.ServiceSession, vid string) (provider.OTAStatus, error) {
	if vid == "" {
		return provider.OTAStatus{}, ErrInvalidInput
	}
	prof := ProfileFor(sess.DeviceProfile)
	q := url.Values{}
	q.Set("vid", vid)
	q.Set("deviceOsType", prof.OS)
	q.Set("deviceOsVersion", prof.OSVersion)
	q.Set("deviceAppVersion", prof.AppVersion)
	q.Set("deviceModel", prof.Model)
	q.Set("deviceVendor", prof.Vendor)

	var env struct {
		Code int `json:"code"`
		Data struct {
			DisplayVersion string `json:"displayVersion"`
			SwbPackageName string `json:"swbPackageName"`
		} `json:"data"`
	}
	if err := c.getMobile(ctx, EndpointOTAVersion, q, sess, &env); err != nil {
		return provider.OTAStatus{}, err
	}
	if err := checkMobileOK(EndpointOTAVersion, env.Code); err != nil {
		return provider.OTAStatus{}, err
	}
	return provider.OTAStatus{
		DisplayVersion: env.Data.DisplayVersion,
		PackageName:    env.Data.SwbPackageName,
	}, nil
}

// FetchParkingTime returns the cloud-reported parking duration string for a vehicle.
func (c *Client) FetchParkingTime(ctx context.Context, sess provider.ServiceSession, vid string) (string, error) {
	if vid == "" {
		return "", ErrInvalidInput
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["vid"] = vid

	var env struct {
		Code int `json:"code"`
		Data struct {
			ParkingTime string `json:"parkingTime"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointParkingTime, sess, body, &env); err != nil {
		return "", err
	}
	if err := checkMobileOK(EndpointParkingTime, env.Code); err != nil {
		return "", err
	}
	return env.Data.ParkingTime, nil
}

// ListInboxMessages reads notification center messages without ever marking them as read.
func (c *Client) ListInboxMessages(ctx context.Context, sess provider.ServiceSession, tabType string, limit int) ([]provider.InboxMessage, error) {
	if limit <= 0 {
		limit = 20
	}
	body := map[string]interface{}{
		"limit":       limit,
		"offset":      "0",
		"tabType":     tabType,
		"historyFlag": false,
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			Messages []struct {
				MsgID      interface{} `json:"msgId"`
				TabType    string      `json:"tabType"`
				GroupType  string      `json:"groupType"`
				GroupName  string      `json:"groupName"`
				ReadStatus int         `json:"readStatus"`
				Timestamp  interface{} `json:"timestamp"`
				MsgContent struct {
					Title   string `json:"title"`
					Content string `json:"content"`
				} `json:"msgContent"`
			} `json:"messages"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointInboxMessages, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointInboxMessages, env.Code); err != nil {
		return nil, err
	}

	out := make([]provider.InboxMessage, 0, len(env.Data.Messages))
	for _, m := range env.Data.Messages {
		out = append(out, provider.InboxMessage{
			MsgID:      stringifyScalar(m.MsgID),
			TabType:    m.TabType,
			GroupType:  m.GroupType,
			GroupName:  m.GroupName,
			ReadStatus: m.ReadStatus,
			Timestamp:  parseXiaomiTime(m.Timestamp),
			Title:      m.MsgContent.Title,
			Content:    m.MsgContent.Content,
		})
	}
	return out, nil
}
