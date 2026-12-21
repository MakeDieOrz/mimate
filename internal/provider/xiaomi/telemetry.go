package xiaomi

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/mimate/mimate/internal/geo"
	"github.com/mimate/mimate/internal/provider"
)

// ReadOnlyIIDs lists the verified read-only Xiaomi EV property IIDs.
// Core intentionally contains NO write/control or camera/sentry IIDs.
var ReadOnlyIIDs = []string{
	"7.1.1",   // AC power
	"7.1.4",   // AC defrost status
	"7.2.3",   // Target cabin temp
	"7.2.1",   // Inside cabin temp
	"7.2.2",   // Outside ambient temp (first-party YU7 capture)
	"7.7.13",  // AC max cool
	"7.7.12",  // AC max heat
	"4.2.1",   // Charging run state / switch (0=idle, 1=charging, 2=stopped)
	"4.2.2",   // Charging detail enum (0=idle, 2=AC charging)
	"4.2.3",   // Charging minutes remaining to target SOC
	"4.2.4",   // Charging speed (dynamic range km/h)
	"4.2.7",   // Live charging current (A)
	"4.2.8",   // Live charging voltage (V)
	"4.2.10",  // AC max current limit (A, fallback)
	"4.2.11",  // Target charge limit SOC (%)
	"4.2.12",  // AC max current limit (A)
	"4.2.14",  // Live charging power (kW)
	"4.2.15",  // Charge gun connected (0=unplugged, 1=plugged)
	"4.2.37",  // Session energy added (kWh)
	"4.4.1",   // SOC (%)
	"4.4.3",   // Estimated/dynamic range (km)
	"4.4.18",  // Standard/CLTC range (km, first-party YU7 capture)
	"4.4.22",  // Charging speed (CLTC range km/h)
	"2.1.3",   // Door lock status (1=unlocked, 2=locked)
	"2.8.3",   // Electric trunk state
	"9.1.1",   // Tire pressure FL
	"9.2.1",   // Tire pressure FR
	"9.3.1",   // Tire pressure RL
	"9.4.1",   // Tire pressure RR
	"9.5.1",   // Tire pressure unit (0=kPa, 1=bar, 2=psi)
	"5.1.1",   // Window FL (%)
	"5.2.1",   // Window FR (%)
	"5.3.1",   // Window RL (%)
	"5.4.1",   // Window RR (%)
	"10.1.1",  // Sentry mode status (read-only, first-party YU7 capture)
	"13.1.8",  // Coordinate type (0=WGS-84, 2=GCJ-02)
	"13.1.9",  // Longitude
	"13.1.10", // Latitude
	"13.2.1",  // Odometer (km)
	"13.3.1",  // Speed (km/h, first-party YU7 capture)
	"13.6.1",  // Gear (0=P, 1=R, 2=N, 3=D)
	"13.11.4", // Remote boot status
	"13.11.5", // Remote boot last timestamp (ms)
}

// ChargingCandidateIIDs lists the 64 read-only siid=4 battery/charging properties
// discovered during first-party packet capture for live charging-state calibration.
var ChargingCandidateIIDs = []string{
	"4.1.10", "4.1.11", "4.1.12", "4.1.23", "4.1.3", "4.1.6", "4.1.7", "4.1.8",
	"4.2.1", "4.2.10", "4.2.11", "4.2.12", "4.2.14", "4.2.15", "4.2.16", "4.2.17",
	"4.2.19", "4.2.2", "4.2.20", "4.2.21", "4.2.29", "4.2.3", "4.2.30", "4.2.32",
	"4.2.37", "4.2.38", "4.2.4", "4.2.7", "4.2.70", "4.2.71", "4.2.73", "4.2.75",
	"4.2.76", "4.2.78", "4.2.8", "4.2.83", "4.2.9",
	"4.3.1", "4.3.11", "4.3.14", "4.3.16", "4.3.17", "4.3.2", "4.3.21", "4.3.3",
	"4.3.4", "4.3.5", "4.3.6", "4.3.7",
	"4.4.1", "4.4.11", "4.4.16", "4.4.17", "4.4.18", "4.4.2", "4.4.21", "4.4.22",
	"4.4.24", "4.4.25", "4.4.26", "4.4.29", "4.4.3", "4.4.4", "4.7.16",
}

// FetchRawProperties queries arbitrary read-only IIDs via subscriptions with
// ignoreSessionDurationLimit=false and returns non-nil iid -> value entries.
func (c *Client) FetchRawProperties(ctx context.Context, sess provider.ServiceSession, vid string, iids []string) (map[string]interface{}, error) {
	if vid == "" || len(iids) == 0 {
		return nil, ErrInvalidInput
	}
	body := map[string]interface{}{
		"ignoreSessionDurationLimit": false,
		"iids":                       iids,
		"mobileId":                   sess.MobileID,
		"subId":                      sess.MobileID + "carControl",
		"topics":                     []string{"naviReportRegular"},
		"vid":                        vid,
	}
	for k, v := range c.deviceHeader {
		body[k] = v
	}

	var env struct {
		Code int `json:"code"`
		Data struct {
			Properties []struct {
				IID   string      `json:"iid"`
				Value interface{} `json:"value"`
			} `json:"properties"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointSub, sess, body, &env); err != nil {
		return nil, err
	}
	if env.Code != 0 && env.Code != 200 {
		return nil, fmt.Errorf("%w: subscriptions code %d", ErrInvalidResponse, env.Code)
	}
	out := make(map[string]interface{}, len(env.Data.Properties))
	for _, p := range env.Data.Properties {
		if p.IID == "" || p.Value == nil {
			continue
		}
		out[p.IID] = p.Value
	}
	return out, nil
}

var gearLabels = map[int]string{
	0: "P",
	1: "R",
	2: "N",
	3: "D",
}

// FetchTelemetry queries the read-only subscriptions endpoint with
// ignoreSessionDurationLimit=false and normalizes coordinates & tire units.
func (c *Client) FetchTelemetry(ctx context.Context, sess provider.ServiceSession, vid string) (provider.TelemetrySnapshot, error) {
	if vid == "" {
		return provider.TelemetrySnapshot{}, ErrInvalidInput
	}
	body := map[string]interface{}{
		"ignoreSessionDurationLimit": false,
		"iids":                       ReadOnlyIIDs,
		"mobileId":                   sess.MobileID,
		"subId":                      sess.MobileID + "carControl",
		"topics":                     []string{"naviReportRegular"},
		"vid":                        vid,
	}
	for k, v := range c.deviceHeader {
		body[k] = v
	}

	var env struct {
		Code int `json:"code"`
		Data struct {
			Properties []struct {
				IID       string      `json:"iid"`
				Value     interface{} `json:"value"`
				Timestamp int64       `json:"timestamp"`
			} `json:"properties"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointSub, sess, body, &env); err != nil {
		return provider.TelemetrySnapshot{}, err
	}
	if env.Code != 0 && env.Code != 200 {
		return provider.TelemetrySnapshot{}, fmt.Errorf("%w: subscriptions code %d", ErrInvalidResponse, env.Code)
	}

	now := time.Now().UTC()
	snap := provider.TelemetrySnapshot{
		VID:           vid,
		ObservedAt:    now,
		ReceivedAt:    now,
		Source:        "telemetry",
		Quality:       "live",
		RawTimestamps: make(map[string]int64, len(env.Data.Properties)),
	}

	vals := make(map[string]interface{}, len(env.Data.Properties))
	var maxTS int64
	for _, p := range env.Data.Properties {
		if p.IID == "" || p.Value == nil {
			continue
		}
		vals[p.IID] = p.Value
		if p.Timestamp > 0 {
			snap.RawTimestamps[p.IID] = p.Timestamp
			if p.Timestamp > maxTS {
				maxTS = p.Timestamp
			}
		}
	}
	if maxTS > 0 {
		// Xiaomi timestamps are typically epoch milliseconds.
		if maxTS > 1e12 {
			snap.ObservedAt = time.UnixMilli(maxTS).UTC()
		} else {
			snap.ObservedAt = time.Unix(maxTS, 0).UTC()
		}
	}

	snap.SOCPercent = asFloatPtr(vals["4.4.1"])
	snap.RangeKM = asFloatPtr(vals["4.4.3"])
	snap.StandardRangeKM = asFloatPtr(vals["4.4.18"])
	snap.OdometerKM = asFloatPtr(vals["13.2.1"])
	snap.SpeedKMH = asFloatPtr(vals["13.3.1"])
	snap.InsideTempC = asFloatPtr(vals["7.2.1"])
	snap.OutsideTempC = asFloatPtr(vals["7.2.2"])
	snap.TargetTempC = asFloatPtr(vals["7.2.3"])
	snap.WindowFLPct = asFloatPtr(vals["5.1.1"])
	snap.WindowFRPct = asFloatPtr(vals["5.2.1"])
	snap.WindowRLPct = asFloatPtr(vals["5.3.1"])
	snap.WindowRRPct = asFloatPtr(vals["5.4.1"])

	if g, ok := asInt(vals["13.6.1"]); ok {
		snap.Gear = gearLabels[g]
	}
	if lock, ok := asInt(vals["2.1.3"]); ok {
		locked := lock == 2
		snap.Locked = &locked
	}
	if ac, ok := asInt(vals["7.1.1"]); ok {
		on := ac == 1
		snap.ACOn = &on
	}
	if trunk, ok := asInt(vals["2.8.3"]); ok {
		snap.TrunkState = &trunk
	}
	if rb, ok := asInt(vals["13.11.4"]); ok {
		active := rb == 1
		snap.RemoteBootActive = &active
	}
	if sm, ok := asInt(vals["10.1.1"]); ok {
		on := sm == 1
		snap.SentryModeOn = &on
	}

	// Live charging telemetry (first-party AC charging capture cross-verified).
	cRun, hasCRun := asInt(vals["4.2.1"])
	cDetail, hasCDetail := asInt(vals["4.2.2"])
	cPlug, hasCPlug := asInt(vals["4.2.15"])
	if hasCPlug {
		plugged := cPlug == 1
		snap.ChargingPlugged = &plugged
	}
	switch {
	case (hasCRun && cRun == 1) || (hasCDetail && cDetail == 2):
		snap.ChargingState = "charging"
	case hasCRun && cRun == 2:
		snap.ChargingState = "stopped"
	case hasCPlug && cPlug == 1:
		snap.ChargingState = "plugged"
	case hasCRun || hasCPlug:
		snap.ChargingState = "disconnected"
	}
	snap.ChargingPowerKW = asFloatPtr(vals["4.2.14"])
	snap.ChargingVoltageV = asFloatPtr(vals["4.2.8"])
	snap.ChargingCurrentA = asFloatPtr(vals["4.2.7"])
	snap.ChargingEnergyAddedKWh = asFloatPtr(vals["4.2.37"])
	if mins, ok := asInt(vals["4.2.3"]); ok {
		snap.ChargingMinutesRemaining = &mins
	}
	snap.ChargingSpeedKMH = asFloatPtr(vals["4.2.4"])
	snap.ChargingStandardSpeedKMH = asFloatPtr(vals["4.4.22"])
	if lim, ok := asInt(vals["4.2.11"]); ok {
		snap.ChargingLimitPct = &lim
	} else if lim, ok := asInt(vals["4.2.20"]); ok {
		snap.ChargingLimitPct = &lim
	}
	if amps, ok := asInt(vals["4.2.12"]); ok {
		snap.ChargingCurrentLimitA = &amps
	} else if amps, ok := asInt(vals["4.2.10"]); ok {
		snap.ChargingCurrentLimitA = &amps
	}

	// Tire pressure unit normalization -> bar.
	unitCode, _ := asInt(vals["9.5.1"])
	snap.TireFLBar = normalizeTireBar(vals["9.1.1"], unitCode)
	snap.TireFRBar = normalizeTireBar(vals["9.2.1"], unitCode)
	snap.TireRLBar = normalizeTireBar(vals["9.3.1"], unitCode)
	snap.TireRRBar = normalizeTireBar(vals["9.4.1"], unitCode)

	// Coordinate normalization: preserve raw values + write WGS-84.
	rawLon := asFloatPtr(vals["13.1.9"])
	rawLat := asFloatPtr(vals["13.1.10"])
	if rawLat != nil && rawLon != nil {
		snap.RawLat = rawLat
		snap.RawLon = rawLon
		ct := geo.CoordTypeWGS84
		if parsedCT, ok := asInt(vals["13.1.8"]); ok {
			ct = parsedCT
			snap.RawCoordType = &ct
		}
		wLat, wLon := geo.NormalizeCoord(*rawLat, *rawLon, ct)
		snap.WGS84Lat = &wLat
		snap.WGS84Lon = &wLon
	}

	return snap, nil
}

// FetchParkingSpot queries the parking bay number (read-only).
// Tries the newer v2 endpoint confirmed on iOS 2.11.4 first, falling back to the legacy widget endpoint.
func (c *Client) FetchParkingSpot(ctx context.Context, sess provider.ServiceSession, vid string) (provider.ParkingSpot, error) {
	if vid == "" {
		return provider.ParkingSpot{}, ErrInvalidInput
	}
	body := map[string]interface{}{
		"vid":              vid,
		"deviceAppVersion": c.deviceHeader["deviceappversion"],
		"deviceModel":      c.deviceHeader["devicemodel"],
		"deviceOsType":     c.deviceHeader["deviceostype"],
		"deviceOsVersion":  c.deviceHeader["deviceosversion"],
		"deviceVendor":     c.deviceHeader["devicevendor"],
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			ParkingSpotNumber string `json:"parkingSpotNumber"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointParkingSpotV2, sess, body, &env); err == nil && env.Data.ParkingSpotNumber != "" {
		return provider.ParkingSpot{Number: env.Data.ParkingSpotNumber}, nil
	}
	if err := c.postMobile(ctx, EndpointParkingSpot, sess, body, &env); err != nil {
		return provider.ParkingSpot{}, err
	}
	return provider.ParkingSpot{Number: env.Data.ParkingSpotNumber}, nil
}

func normalizeTireBar(v interface{}, unitCode int) *float64 {
	f := asFloatPtr(v)
	if f == nil {
		return nil
	}
	var bar float64
	switch unitCode {
	case 0: // kPa -> bar
		bar = *f / 100.0
	case 2: // psi -> bar
		bar = *f * 0.0689476
	default: // 1 = bar (or unknown treated as bar)
		bar = *f
	}
	return &bar
}

func asFloatPtr(v interface{}) *float64 {
	if v == nil {
		return nil
	}
	var f float64
	switch t := v.(type) {
	case float64:
		f = t
	case json.Number:
		parsed, err := t.Float64()
		if err != nil {
			return nil
		}
		f = parsed
	case string:
		parsed, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return nil
		}
		f = parsed
	default:
		return nil
	}
	return &f
}

func asInt(v interface{}) (int, bool) {
	f := asFloatPtr(v)
	if f == nil {
		return 0, false
	}
	return int(*f), true
}
