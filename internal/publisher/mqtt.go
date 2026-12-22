package publisher

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

// DiscoveryMessage represents a Home Assistant MQTT Auto-Discovery config payload.
type DiscoveryMessage struct {
	Topic   string                 `json:"topic"`
	Retain  bool                   `json:"retain"`
	Payload map[string]interface{} `json:"payload"`
}

// PublishMessage represents a concrete MQTT publish frame.
type PublishMessage struct {
	Topic   string
	Retain  bool
	Payload []byte
}

// VehicleMeta identifies the vehicle for MQTT topic construction.
type VehicleMeta struct {
	ID    int64
	Name  string
	Model string
}

// DiscoveryOptions controls optional Tier 1 HA control entities (all disabled by default).
type DiscoveryOptions struct {
	EnableClimateControl  bool
	EnableSentryControl   bool
	EnableChargingControl bool
}

// BaseTopic returns the MQTT topic prefix for a vehicle.
func BaseTopic(vehicleID int64) string {
	return fmt.Sprintf("mimate/vehicles/%d", vehicleID)
}

// BuildDiscoveryConfigs returns strictly read-only Tier 0 Home Assistant MQTT
// Auto-Discovery payloads under mimate/vehicles/{id}/...
func BuildDiscoveryConfigs(v VehicleMeta) []DiscoveryMessage {
	return BuildDiscoveryConfigsWithOptions(v, DiscoveryOptions{})
}

// BuildDiscoveryConfigsWithOptions returns Tier 0 read-only discovery configs
// plus opt-in Tier 1 climate and sentry switch entities when explicitly enabled.
// Physical security entities (lock, cover, remote start) are NEVER generated.
func BuildDiscoveryConfigsWithOptions(v VehicleMeta, opts DiscoveryOptions) []DiscoveryMessage {
	base := BaseTopic(v.ID)
	availTopic := base + "/availability"
	device := map[string]interface{}{
		"identifiers":  []string{fmt.Sprintf("mimate_vehicle_%d", v.ID)},
		"name":         v.Name,
		"manufacturer": "Xiaomi",
		"model":        v.Model,
	}

	basePayload := func(name, uid string) map[string]interface{} {
		return map[string]interface{}{
			"name":                  name,
			"unique_id":             uid,
			"availability_topic":    availTopic,
			"payload_available":     "online",
			"payload_not_available": "offline",
			"device":                device,
		}
	}

	type sensorSpec struct {
		key         string
		name        string
		deviceClass string
		unit        string
		icon        string
	}
	sensors := []sensorSpec{
		{key: "state", name: "Collector State", icon: "mdi:state-machine"},
		{key: "vehicle_activity", name: "Vehicle Activity", icon: "mdi:car-info"},
		{key: "battery_level", name: "Battery Level", deviceClass: "battery", unit: "%"},
		{key: "range_km", name: "Range", deviceClass: "distance", unit: "km"},
		{key: "standard_range_km", name: "Standard Range (CLTC)", deviceClass: "distance", unit: "km"},
		{key: "odometer_km", name: "Odometer", deviceClass: "distance", unit: "km"},
		{key: "speed_kmh", name: "Speed", deviceClass: "speed", unit: "km/h"},
		{key: "gear", name: "Gear", icon: "mdi:car-shift-pattern"},
		{key: "charging_state", name: "Charging State", icon: "mdi:ev-station"},
		{key: "charging_power_kw", name: "Charging Power", deviceClass: "power", unit: "kW"},
		{key: "charging_voltage_v", name: "Charging Voltage", deviceClass: "voltage", unit: "V"},
		{key: "charging_current_a", name: "Charging Current", deviceClass: "current", unit: "A"},
		{key: "charging_energy_added_kwh", name: "Charging Energy Added", deviceClass: "energy", unit: "kWh"},
		{key: "charging_minutes_remaining", name: "Charging Time Remaining", deviceClass: "duration", unit: "min"},
		{key: "charging_speed_kmh", name: "Charging Speed", deviceClass: "speed", unit: "km/h"},
		{key: "charging_limit_pct", name: "Charging Limit", unit: "%", icon: "mdi:battery-charging-80"},
		{key: "charging_current_limit_a", name: "Charging Current Limit", deviceClass: "current", unit: "A"},
		{key: "inside_temp", name: "Inside Temperature", deviceClass: "temperature", unit: "°C"},
		{key: "outside_temp", name: "Outside Temperature", deviceClass: "temperature", unit: "°C"},
		{key: "tire_fl_bar", name: "Tire Pressure FL", deviceClass: "pressure", unit: "bar"},
		{key: "tire_fr_bar", name: "Tire Pressure FR", deviceClass: "pressure", unit: "bar"},
		{key: "tire_rl_bar", name: "Tire Pressure RL", deviceClass: "pressure", unit: "bar"},
		{key: "tire_rr_bar", name: "Tire Pressure RR", deviceClass: "pressure", unit: "bar"},
		{key: "parking_spot", name: "Parking Spot", icon: "mdi:parking"},
		{key: "sentry_events_today", name: "Sentry Events Today", icon: "mdi:shield-alert"},
		{key: "maint_brake_fluid", name: "Brake Fluid Life", unit: "%", icon: "mdi:car-brake-fluid-level"},
		{key: "maint_coolant", name: "Coolant Life", unit: "%", icon: "mdi:coolant-temperature"},
		{key: "maint_cabin_filter", name: "Cabin Air Filter Life", unit: "%", icon: "mdi:air-filter"},
		{key: "maint_hepa_filter", name: "HEPA Filter Life", unit: "%", icon: "mdi:air-purifier"},
		{key: "traffic_surplus_days", name: "Vehicle Network Remaining", unit: "d", icon: "mdi:signal-cellular-3"},
		{key: "home_charger_month_kwh", name: "Home Charger Month Energy", deviceClass: "energy", unit: "kWh"},
		{key: "ad_today_km", name: "Today Assisted Driving", deviceClass: "distance", unit: "km", icon: "mdi:steering"},
		{key: "ad_month_km", name: "Month Assisted Driving", deviceClass: "distance", unit: "km", icon: "mdi:road-variant"},
		{key: "next_reminder_days", name: "Next Service Reminder", unit: "d", icon: "mdi:calendar-clock"},
		{key: "last_seen", name: "Last Seen", deviceClass: "timestamp"},
	}

	msgs := make([]DiscoveryMessage, 0, len(sensors)+12)
	for _, s := range sensors {
		uid := fmt.Sprintf("mimate_%d_%s", v.ID, s.key)
		p := basePayload(s.name, uid)
		p["state_topic"] = base + "/" + s.key
		if s.deviceClass != "" {
			p["device_class"] = s.deviceClass
		}
		if s.unit != "" {
			p["unit_of_measurement"] = s.unit
		}
		if s.icon != "" {
			p["icon"] = s.icon
		}
		msgs = append(msgs, DiscoveryMessage{
			Topic:   fmt.Sprintf("homeassistant/sensor/%s/config", uid),
			Retain:  true,
			Payload: p,
		})
	}

	type binSpec struct {
		key         string
		name        string
		deviceClass string
		icon        string
	}
	binSensors := []binSpec{
		{key: "locked", name: "Doors Locked", deviceClass: "lock"},
		{key: "ac_on", name: "AC Status", icon: "mdi:air-conditioner"},
		{key: "sentry_mode", name: "Sentry Status", icon: "mdi:shield-car"},
		{key: "maintenance_due", name: "Maintenance Due", deviceClass: "problem"},
		{key: "account_auth_ok", name: "Account Auth OK", deviceClass: "connectivity", icon: "mdi:key-check"},
		{key: "charging_plugged", name: "Charger Plugged", deviceClass: "plug"},
	}
	for _, b := range binSensors {
		uid := fmt.Sprintf("mimate_%d_%s", v.ID, b.key)
		p := basePayload(b.name, uid)
		p["state_topic"] = base + "/" + b.key
		p["payload_on"] = "ON"
		p["payload_off"] = "OFF"
		if b.deviceClass != "" {
			p["device_class"] = b.deviceClass
		}
		if b.icon != "" {
			p["icon"] = b.icon
		}
		msgs = append(msgs, DiscoveryMessage{
			Topic:   fmt.Sprintf("homeassistant/binary_sensor/%s/config", uid),
			Retain:  true,
			Payload: p,
		})
	}

	// Read-only GPS device_tracker.
	trackerUID := fmt.Sprintf("mimate_%d_location", v.ID)
	tracker := basePayload("Location", trackerUID)
	tracker["json_attributes_topic"] = base + "/location_attributes"
	tracker["source_type"] = "gps"
	msgs = append(msgs, DiscoveryMessage{
		Topic:   fmt.Sprintf("homeassistant/device_tracker/%s/config", trackerUID),
		Retain:  true,
		Payload: tracker,
	})

	// Read-only OTA update entity (no command_topic).
	otaUID := fmt.Sprintf("mimate_%d_ota", v.ID)
	ota := basePayload("Vehicle Software", otaUID)
	ota["state_topic"] = base + "/ota_state"
	msgs = append(msgs, DiscoveryMessage{
		Topic:   fmt.Sprintf("homeassistant/update/%s/config", otaUID),
		Retain:  true,
		Payload: ota,
	})

	// Zero-wake surround-view overhead parking photo entity.
	imgUID := fmt.Sprintf("mimate_%d_parking_overhead", v.ID)
	img := basePayload("Parking Overhead Photo", imgUID)
	img["image_topic"] = base + "/photos/overhead"
	img["content_type"] = "image/jpeg"
	msgs = append(msgs, DiscoveryMessage{
		Topic:   fmt.Sprintf("homeassistant/image/%s/config", imgUID),
		Retain:  true,
		Payload: img,
	})

	// Opt-In Tier 1: Cabin Climate & Defrost.
	if opts.EnableClimateControl {
		climUID := fmt.Sprintf("mimate_%d_climate", v.ID)
		clim := basePayload("Cabin Climate", climUID)
		clim["mode_command_topic"] = base + "/climate/set/mode"
		clim["mode_state_topic"] = base + "/ac_mode"
		clim["modes"] = []string{"off", "auto"}
		clim["temperature_command_topic"] = base + "/climate/set/temp"
		clim["temperature_state_topic"] = base + "/target_temp"
		clim["current_temperature_topic"] = base + "/inside_temp"
		clim["temperature_unit"] = "C"
		clim["min_temp"] = 16
		clim["max_temp"] = 32
		clim["temp_step"] = 0.5
		msgs = append(msgs, DiscoveryMessage{
			Topic:   fmt.Sprintf("homeassistant/climate/%s/config", climUID),
			Retain:  true,
			Payload: clim,
		})

		type swSpec struct {
			key        string
			stateKey   string
			name       string
			icon       string
		}
		for _, sw := range []swSpec{
			{key: "defrost", stateKey: "defrost_on", name: "Climate Defrost", icon: "mdi:car-defrost-front"},
			{key: "max_heat", stateKey: "max_heat_on", name: "Climate Max Heat", icon: "mdi:fire"},
			{key: "max_cool", stateKey: "max_cool_on", name: "Climate Max Cool", icon: "mdi:snowflake"},
		} {
			uid := fmt.Sprintf("mimate_%d_%s", v.ID, sw.key)
			p := basePayload(sw.name, uid)
			p["state_topic"] = base + "/" + sw.stateKey
			p["command_topic"] = base + "/climate/set/" + sw.key
			p["payload_on"] = "ON"
			p["payload_off"] = "OFF"
			p["icon"] = sw.icon
			msgs = append(msgs, DiscoveryMessage{
				Topic:   fmt.Sprintf("homeassistant/switch/%s/config", uid),
				Retain:  true,
				Payload: p,
			})
		}
	}

	// Opt-In Tier 1: Sentry Mode switch.
	if opts.EnableSentryControl {
		uid := fmt.Sprintf("mimate_%d_sentry_switch", v.ID)
		p := basePayload("Sentry Mode", uid)
		p["state_topic"] = base + "/sentry_mode"
		p["command_topic"] = base + "/sentry/set"
		p["payload_on"] = "ON"
		p["payload_off"] = "OFF"
		p["icon"] = "mdi:shield-car"
		msgs = append(msgs, DiscoveryMessage{
			Topic:   fmt.Sprintf("homeassistant/switch/%s/config", uid),
			Retain:  true,
			Payload: p,
		})
	}

	// Opt-In Tier 1: AC Charging Start/Stop & Current Limit (6..32 A).
	// Charge gun/port unlock (8.1.2) is permanently forbidden.
	if opts.EnableChargingControl {
		swUID := fmt.Sprintf("mimate_%d_charging_switch", v.ID)
		sw := basePayload("Charging Control", swUID)
		sw["state_topic"] = base + "/charging_active"
		sw["command_topic"] = base + "/charging/set/power"
		sw["payload_on"] = "ON"
		sw["payload_off"] = "OFF"
		sw["icon"] = "mdi:ev-plug-type2"
		msgs = append(msgs, DiscoveryMessage{
			Topic:   fmt.Sprintf("homeassistant/switch/%s/config", swUID),
			Retain:  true,
			Payload: sw,
		})

		numUID := fmt.Sprintf("mimate_%d_charging_current_limit", v.ID)
		num := basePayload("Charging Current Limit", numUID)
		num["state_topic"] = base + "/charging_current_limit_a"
		num["command_topic"] = base + "/charging/set/current"
		num["min"] = 6
		num["max"] = 32
		num["step"] = 1
		num["unit_of_measurement"] = "A"
		num["icon"] = "mdi:current-ac"
		msgs = append(msgs, DiscoveryMessage{
			Topic:   fmt.Sprintf("homeassistant/number/%s/config", numUID),
			Retain:  true,
			Payload: num,
		})
	}

	return msgs
}

// BuildTelemetryMessages converts a normalized snapshot into MQTT state payloads.
func BuildTelemetryMessages(vehicleID int64, snap provider.TelemetrySnapshot, collectorState, activity string) []PublishMessage {
	base := BaseTopic(vehicleID)
	addStr := func(msgs *[]PublishMessage, key, val string) {
		*msgs = append(*msgs, PublishMessage{Topic: base + "/" + key, Retain: true, Payload: []byte(val)})
	}
	addFloat := func(msgs *[]PublishMessage, key string, val *float64, prec int) {
		if val == nil {
			return
		}
		addStr(msgs, key, strconv.FormatFloat(*val, 'f', prec, 64))
	}
	addBool := func(msgs *[]PublishMessage, key string, val *bool) {
		if val == nil {
			return
		}
		if *val {
			addStr(msgs, key, "ON")
		} else {
			addStr(msgs, key, "OFF")
		}
	}

	var msgs []PublishMessage
	addStr(&msgs, "availability", "online")
	addStr(&msgs, "state", collectorState)
	addStr(&msgs, "vehicle_activity", activity)
	if collectorState == "AuthExpired" {
		addStr(&msgs, "account_auth_ok", "OFF")
	} else {
		addStr(&msgs, "account_auth_ok", "ON")
	}
	if snap.Gear != "" {
		addStr(&msgs, "gear", snap.Gear)
	}
	if snap.ChargingState != "" {
		addStr(&msgs, "charging_state", snap.ChargingState)
		if snap.ChargingState == "charging" {
			addStr(&msgs, "charging_active", "ON")
		} else {
			addStr(&msgs, "charging_active", "OFF")
		}
	}
	if snap.ParkingSpot != "" {
		addStr(&msgs, "parking_spot", snap.ParkingSpot)
	}
	if !snap.ObservedAt.IsZero() {
		addStr(&msgs, "last_seen", snap.ObservedAt.UTC().Format(time.RFC3339))
	}
	addFloat(&msgs, "battery_level", snap.SOCPercent, 1)
	addFloat(&msgs, "range_km", snap.RangeKM, 0)
	addFloat(&msgs, "standard_range_km", snap.StandardRangeKM, 0)
	addFloat(&msgs, "odometer_km", snap.OdometerKM, 1)
	addFloat(&msgs, "speed_kmh", snap.SpeedKMH, 1)
	addFloat(&msgs, "charging_power_kw", snap.ChargingPowerKW, 2)
	addFloat(&msgs, "charging_voltage_v", snap.ChargingVoltageV, 1)
	addFloat(&msgs, "charging_current_a", snap.ChargingCurrentA, 1)
	addFloat(&msgs, "charging_energy_added_kwh", snap.ChargingEnergyAddedKWh, 3)
	if snap.ChargingMinutesRemaining != nil {
		addStr(&msgs, "charging_minutes_remaining", strconv.Itoa(*snap.ChargingMinutesRemaining))
	}
	addFloat(&msgs, "charging_speed_kmh", snap.ChargingSpeedKMH, 0)
	if snap.ChargingLimitPct != nil {
		addStr(&msgs, "charging_limit_pct", strconv.Itoa(*snap.ChargingLimitPct))
	}
	if snap.ChargingCurrentLimitA != nil {
		addStr(&msgs, "charging_current_limit_a", strconv.Itoa(*snap.ChargingCurrentLimitA))
	}
	addBool(&msgs, "charging_plugged", snap.ChargingPlugged)
	addFloat(&msgs, "inside_temp", snap.InsideTempC, 1)
	addFloat(&msgs, "outside_temp", snap.OutsideTempC, 1)
	addFloat(&msgs, "target_temp", snap.TargetTempC, 1)
	addFloat(&msgs, "tire_fl_bar", snap.TireFLBar, 2)
	addFloat(&msgs, "tire_fr_bar", snap.TireFRBar, 2)
	addFloat(&msgs, "tire_rl_bar", snap.TireRLBar, 2)
	addFloat(&msgs, "tire_rr_bar", snap.TireRRBar, 2)
	addBool(&msgs, "locked", snap.Locked)
	addBool(&msgs, "ac_on", snap.ACOn)
	addBool(&msgs, "sentry_mode", snap.SentryModeOn)
	if snap.ACOn != nil {
		if *snap.ACOn {
			addStr(&msgs, "ac_mode", "auto")
		} else {
			addStr(&msgs, "ac_mode", "off")
		}
	}
	if snap.WGS84Lat != nil && snap.WGS84Lon != nil {
		b, _ := json.Marshal(map[string]float64{
			"latitude":  *snap.WGS84Lat,
			"longitude": *snap.WGS84Lon,
		})
		msgs = append(msgs, PublishMessage{
			Topic:   base + "/location_attributes",
			Retain:  true,
			Payload: b,
		})
	}
	return msgs
}

// CloudExtrasPayload carries zero-wake cloud-history extras & overhead photo bytes for MQTT publishing.
type CloudExtrasPayload struct {
	Maintenance         []provider.MaintenanceItem
	Traffic             *provider.TrafficQuota
	OTA                 *provider.OTADetails
	SentryEvents        *provider.SentryEventTotal
	HomeChargerMonthKWh *float64
	ADTodayKM           *float64
	ADMonthKM           *float64
	NextReminderDays    *int
	OverheadPhotoJPEG   []byte
}

// BuildCloudExtrasMessages converts cached cloud extras and optional decrypted
// overhead parking photo bytes into retained Home Assistant MQTT payloads.
func BuildCloudExtrasMessages(vehicleID int64, extras CloudExtrasPayload) []PublishMessage {
	base := BaseTopic(vehicleID)
	addStr := func(msgs *[]PublishMessage, key, val string) {
		*msgs = append(*msgs, PublishMessage{Topic: base + "/" + key, Retain: true, Payload: []byte(val)})
	}

	var msgs []PublishMessage
	if len(extras.Maintenance) > 0 {
		due := false
		for _, item := range extras.Maintenance {
			if item.NeedMaintenance || item.RemainingPct < 5.0 {
				due = true
			}
			var key string
			switch item.Code {
			case "BRAKE_FLUID":
				key = "maint_brake_fluid"
			case "ENGINE_COOLANT":
				key = "maint_coolant"
			case "CABIN_AIR_FILTER":
				key = "maint_cabin_filter"
			case "HEPA_CABIN_FILTER":
				key = "maint_hepa_filter"
			default:
				continue
			}
			addStr(&msgs, key, fmt.Sprintf("%.1f", item.RemainingPct))
		}
		if due {
			addStr(&msgs, "maintenance_due", "ON")
		} else {
			addStr(&msgs, "maintenance_due", "OFF")
		}
	}
	if extras.Traffic != nil {
		addStr(&msgs, "traffic_surplus_days", fmt.Sprintf("%.0f", extras.Traffic.Surplus))
	}
	if extras.OTA != nil && extras.OTA.DisplayVersion != "" {
		summary := extras.OTA.ShortDescription
		if runes := []rune(summary); len(runes) > 255 {
			summary = string(runes[:255])
		}
		latest := extras.OTA.DisplayVersion
		payload := map[string]string{
			"installed_version": extras.OTA.DisplayVersion,
			"latest_version":    latest,
			"release_summary":   summary,
		}
		if b, err := json.Marshal(payload); err == nil {
			msgs = append(msgs, PublishMessage{
				Topic:   base + "/ota_state",
				Retain:  true,
				Payload: b,
			})
		}
	}
	if extras.SentryEvents != nil {
		addStr(&msgs, "sentry_events_today", fmt.Sprintf("%d", extras.SentryEvents.DayCount))
	}
	if extras.HomeChargerMonthKWh != nil {
		addStr(&msgs, "home_charger_month_kwh", fmt.Sprintf("%.2f", *extras.HomeChargerMonthKWh))
	}
	if extras.ADTodayKM != nil {
		addStr(&msgs, "ad_today_km", fmt.Sprintf("%.1f", *extras.ADTodayKM))
	}
	if extras.ADMonthKM != nil {
		addStr(&msgs, "ad_month_km", fmt.Sprintf("%.1f", *extras.ADMonthKM))
	}
	if extras.NextReminderDays != nil {
		addStr(&msgs, "next_reminder_days", strconv.Itoa(*extras.NextReminderDays))
	}
	if len(extras.OverheadPhotoJPEG) > 0 {
		msgs = append(msgs, PublishMessage{
			Topic:   base + "/photos/overhead",
			Retain:  true,
			Payload: extras.OverheadPhotoJPEG,
		})
	}
	return msgs
}
