package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type lang string

const (
	langZH lang = "zh-CN"
	langEN lang = "en"
)

type locText struct {
	ZH string
	EN string
}

func (t locText) get(l lang) string {
	if l == langZH {
		return t.ZH
	}
	return t.EN
}

type navItem struct {
	Slug  string
	Label locText
	Icon  string
}

var navOrder = []navItem{
	{Slug: "01-overview", Label: locText{ZH: "总览", EN: "Overview"}, Icon: "dashboard"},
	{Slug: "02-drives", Label: locText{ZH: "行程", EN: "Drives"}, Icon: "dashboard"},
	{Slug: "04-charging", Label: locText{ZH: "充电", EN: "Charging"}, Icon: "dashboard"},
	{Slug: "06-efficiency", Label: locText{ZH: "能耗", EN: "Efficiency"}, Icon: "dashboard"},
	{Slug: "07-battery", Label: locText{ZH: "电池", EN: "Battery"}, Icon: "dashboard"},
	{Slug: "08-parking-drain", Label: locText{ZH: "掉电", EN: "Drain"}, Icon: "dashboard"},
	{Slug: "09-footprint", Label: locText{ZH: "足迹", EN: "Footprint"}, Icon: "dashboard"},
	{Slug: "11-timeline-ota", Label: locText{ZH: "时间/OTA", EN: "Timeline/OTA"}, Icon: "dashboard"},
	{Slug: "10-system-health", Label: locText{ZH: "健康", EN: "Health"}, Icon: "dashboard"},
}

type dashSpec struct {
	Slug   string
	Tags   []string
	Title  locText
	Time   [2]string
	Ref    string
	Guide  locText
	Vars   []string // "vehicle", "trip", "session"
	Panels func(l lang, uidPrefix, otherPrefix string) []map[string]interface{}
}

func uidFor(l lang, slug string) string {
	if l == langZH {
		return "mimate-" + slug
	}
	return "mimate-en-" + slug
}

func ds() map[string]string {
	return map[string]string{
		"type": "postgres",
		"uid":  "mimate-pg-ro",
	}
}

func targetTable(sql string) []map[string]interface{} {
	return []map[string]interface{}{
		{
			"refId":  "A",
			"format": "table",
			"rawSql": sql,
		},
	}
}

func targetTS(sql string) []map[string]interface{} {
	return []map[string]interface{}{
		{
			"refId":  "A",
			"format": "time_series",
			"rawSql": sql,
		},
	}
}

func grid(x, y, w, h int) map[string]int {
	return map[string]int{"x": x, "y": y, "w": w, "h": h}
}

// vehicleCond safely handles empty databases or unset Grafana variables.
func vehicleCond(col string) string {
	return fmt.Sprintf(`(CASE WHEN '${vehicle_id:raw}' ~ '^[0-9]+$' THEN %s = '${vehicle_id:raw}'::bigint ELSE TRUE END)`, col)
}

func tripCond(col string) string {
	return fmt.Sprintf(`(CASE WHEN '${trip_id:raw}' ~ '^[0-9]+$' THEN %s = '${trip_id:raw}'::bigint ELSE %s = (SELECT id FROM analytics.v_drives WHERE %s ORDER BY started_at DESC LIMIT 1) END)`, col, col, vehicleCond("vehicle_id"))
}

func sessionCond(col string) string {
	return fmt.Sprintf(`(CASE WHEN '${session_id:raw}' ~ '^[0-9]+$' THEN %s = '${session_id:raw}'::bigint ELSE %s = (SELECT id FROM analytics.v_charges WHERE %s ORDER BY started_at DESC LIMIT 1) END)`, col, col, vehicleCond("vehicle_id"))
}

func boolLabelSQL(col string, l lang, trueZH, falseZH, trueEN, falseEN string) string {
	if l == langZH {
		return fmt.Sprintf(`CASE WHEN %s THEN '%s' WHEN %s IS FALSE THEN '%s' ELSE '-' END`, col, trueZH, col, falseZH)
	}
	return fmt.Sprintf(`CASE WHEN %s THEN '%s' WHEN %s IS FALSE THEN '%s' ELSE '-' END`, col, trueEN, col, falseEN)
}

func collectorStateSQL(col string, l lang) string {
	if l == langZH {
		return fmt.Sprintf(`CASE %s WHEN 'Driving' THEN '行驶中' WHEN 'Charging' THEN '充电中' WHEN 'Idle' THEN '静置观察' WHEN 'SleepPending' THEN '等待休眠' WHEN 'Suspended' THEN '休眠挂起' WHEN 'Offline' THEN '离线退避' WHEN 'AuthExpired' THEN '鉴权失效' WHEN 'RateLimited' THEN '限流退避' ELSE COALESCE(%s, '未知') END`, col, col)
	}
	return fmt.Sprintf(`COALESCE(%s, 'Unknown')`, col)
}

func activitySQL(col string, l lang) string {
	if l == langZH {
		return fmt.Sprintf(`CASE %s WHEN 'Driving' THEN '行驶' WHEN 'Charging' THEN '充电' WHEN 'Parked' THEN '停放' ELSE COALESCE(%s, '未知') END`, col, col)
	}
	return fmt.Sprintf(`COALESCE(%s, 'Unknown')`, col)
}

func energySourceSQL(col string, l lang) string {
	if l == langZH {
		return fmt.Sprintf(`CASE %s WHEN 'meter' THEN '家充桩电表 (最高)' WHEN 'cloud_bill' THEN '官方超充账单 (高)' WHEN 'bill' THEN '官方账单 (高)' WHEN 'vehicle_counter' THEN '车端累计 (中)' WHEN 'power_integral' THEN '功率积分 (估算)' WHEN 'soc_delta' THEN 'SOC 估算 (备选)' ELSE COALESCE(%s, '未知') END`, col, col)
	}
	return fmt.Sprintf(`CASE %s WHEN 'meter' THEN 'Wallbox Meter (Highest)' WHEN 'cloud_bill' THEN 'Public Bill (High)' WHEN 'bill' THEN 'Official Bill (High)' WHEN 'vehicle_counter' THEN 'Vehicle Counter (Med)' WHEN 'power_integral' THEN 'Power Integral (Est.)' WHEN 'soc_delta' THEN 'SOC Delta (Fallback)' ELSE COALESCE(%s, 'Unknown') END`, col, col)
}

func chargeOriginSQL(l lang) string {
	if l == langZH {
		return `COALESCE(NULLIF(geofence_name, ''), NULLIF(location_name, ''), CASE WHEN energy_source_priority = 'meter' THEN '家充桩' WHEN energy_source_priority = 'cloud_bill' THEN '公共超充' WHEN NULLIF(charge_type, '') IS NOT NULL THEN charge_type ELSE '未关联充电桩' END)`
	}
	return `COALESCE(NULLIF(geofence_name, ''), NULLIF(location_name, ''), CASE WHEN energy_source_priority = 'meter' THEN 'Home Wallbox' WHEN energy_source_priority = 'cloud_bill' THEN 'Public Supercharger' WHEN NULLIF(charge_type, '') IS NOT NULL THEN charge_type ELSE 'Unlinked Charger' END)`
}

func syncStatusSQL(col string, l lang) string {
	if l == langZH {
		return fmt.Sprintf(`CASE %s WHEN 'ok' THEN '成功' WHEN 'error' THEN '失败' WHEN 'rate_limited' THEN '限流' WHEN 'auth_expired' THEN '鉴权失效' WHEN 'skipped' THEN '跳过(休眠保护)' ELSE COALESCE(%s, '-') END`, col, col)
	}
	return fmt.Sprintf(`COALESCE(%s, '-')`, col)
}

func onlineStatusSQL(col string, l lang) string {
	if l == langZH {
		return fmt.Sprintf(`CASE %s WHEN 1 THEN '在线' WHEN 0 THEN '离线' ELSE '未知' END`, col)
	}
	return fmt.Sprintf(`CASE %s WHEN 1 THEN 'Online' WHEN 0 THEN 'Offline' ELSE 'Unknown' END`, col)
}

func qualitySQL(col string, l lang) string {
	if l == langZH {
		return fmt.Sprintf(`CASE %s WHEN 'reconciled' THEN '已对账' WHEN 'official' THEN '官方记录' WHEN 'live' THEN '实时采集' WHEN 'estimated' THEN '估算' ELSE COALESCE(%s, '-') END`, col, col)
	}
	return fmt.Sprintf(`COALESCE(%s, '-')`, col)
}

func streamSQL(col string, l lang) string {
	if l == langZH {
		return fmt.Sprintf(`CASE %s WHEN 'telemetry_live' THEN '实时车况' WHEN 'history_sync' THEN '历史同步' WHEN 'history_backfill' THEN '历史回补' WHEN 'vehicles_discovery' THEN '车辆发现' ELSE COALESCE(%s, '-') END`, col, col)
	}
	return fmt.Sprintf(`COALESCE(%s, '-')`, col)
}

func eventSourceSQL(col string, l lang) string {
	if l == langZH {
		return fmt.Sprintf(`CASE %s WHEN 'ota' THEN 'OTA 升级' WHEN 'inbox' THEN '消息中心' WHEN 'sentry' THEN '哨兵告警' ELSE COALESCE(%s, '-') END`, col, col)
	}
	return fmt.Sprintf(`COALESCE(%s, '-')`, col)
}

func eventCategorySQL(col string, l lang) string {
	if l == langZH {
		return fmt.Sprintf(`CASE %s WHEN 'ota_update' THEN '版本更新' WHEN 'vehicle_safety' THEN '车辆安全' WHEN 'charge_status' THEN '充电状态' WHEN 'vehicle_notification' THEN '车况通知' ELSE COALESCE(%s, '-') END`, col, col)
	}
	return fmt.Sprintf(`COALESCE(%s, '-')`, col)
}

func formatDurationSQL(col string) string {
	return fmt.Sprintf(`CASE WHEN %s IS NULL OR %s <= 0 THEN '-' WHEN %s >= 3600 THEN (%s / 3600)::int || 'h ' || ((%s %% 3600) / 60)::int || 'm' WHEN %s >= 60 THEN (%s / 60)::int || 'm' ELSE %s::int || 's' END`, col, col, col, col, col, col, col, col)
}

func cleanHTMLSQL(col string) string {
	return fmt.Sprintf(`BTRIM(regexp_replace(regexp_replace(regexp_replace(COALESCE(%s, ''), '<(br\s*/?|/li|/p)>', ' · ', 'gi'), '<[^>]+>', '', 'g'), '\s+', ' ', 'g'), ' ·')`, col)
}

func makeStatPanel(id int, l lang, title, desc string, gp map[string]int, sql, unit string, thresholds []map[string]interface{}, minVal, maxVal *float64, colorMode string) map[string]interface{} {
	if colorMode == "" || colorMode == "background" || colorMode == "background_solid" {
		colorMode = "value"
	}
	defaults := map[string]interface{}{
		"color":   map[string]interface{}{"mode": "thresholds"},
		"noValue": "-",
	}
	if unit != "" {
		defaults["unit"] = unit
	}
	if minVal != nil {
		defaults["min"] = *minVal
	}
	if maxVal != nil {
		defaults["max"] = *maxVal
	}
	if len(thresholds) > 0 {
		defaults["thresholds"] = map[string]interface{}{
			"mode":  "absolute",
			"steps": thresholds,
		}
	} else {
		defaults["color"] = map[string]interface{}{"mode": "fixed", "fixedColor": "blue"}
		colorMode = "value"
	}
	return map[string]interface{}{
		"id":          id,
		"type":        "stat",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{
			"defaults": defaults,
		},
		"options": map[string]interface{}{
			"reduceOptions": map[string]interface{}{
				"calcs":  []string{"lastNotNull"},
				"fields": "",
				"values": false,
			},
			"text": map[string]interface{}{
				"titleSize": 13,
			},
			"colorMode":   colorMode,
			"graphMode":   "none",
			"textMode":    "auto",
			"orientation": "auto",
			"justifyMode": "center",
		},
	}
}

func makeTextStatPanel(id int, title, desc string, gp map[string]int, sql string) map[string]interface{} {
	return map[string]interface{}{
		"id":          id,
		"type":        "stat",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{
			"defaults": map[string]interface{}{
				"color":   map[string]interface{}{"mode": "fixed", "fixedColor": "blue"},
				"noValue": "-",
			},
		},
		"options": map[string]interface{}{
			"reduceOptions": map[string]interface{}{
				"calcs":  []string{"lastNotNull"},
				"fields": "/.*/",
				"values": false,
			},
			"colorMode":   "value",
			"graphMode":   "none",
			"textMode":    "value_and_name",
			"orientation": "vertical",
			"justifyMode": "center",
		},
	}
}

func makeStringStatPanel(id int, title, desc string, gp map[string]int, sql string) map[string]interface{} {
	return map[string]interface{}{
		"id":          id,
		"type":        "stat",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{
			"defaults": map[string]interface{}{
				"color":   map[string]interface{}{"mode": "fixed", "fixedColor": "blue"},
				"noValue": "-",
			},
		},
		"options": map[string]interface{}{
			"reduceOptions": map[string]interface{}{
				"calcs":  []string{"lastNotNull"},
				"fields": "/.*/",
				"values": false,
			},
			"text": map[string]interface{}{
				"titleSize": 13,
			},
			"colorMode":   "value",
			"graphMode":   "none",
			"textMode":    "value",
			"orientation": "auto",
			"justifyMode": "center",
		},
	}
}

func makeGroupedBarChartPanel(id int, title, desc string, gp map[string]int, sql, unit string) map[string]interface{} {
	return makeVerticalBarChartPanel(id, title, desc, gp, sql, unit, "none", nil)
}

func makeStackedBarChartPanel(id int, title, desc string, gp map[string]int, sql, unit string, maxVal *float64) map[string]interface{} {
	return makeVerticalBarChartPanel(id, title, desc, gp, sql, unit, "normal", maxVal)
}

func makeVerticalBarChartPanel(id int, title, desc string, gp map[string]int, sql, unit, stacking string, maxVal *float64) map[string]interface{} {
	return makeDualAxisBarChartPanelImpl(id, title, desc, gp, sql, unit, "", stacking, maxVal, nil)
}

func makeDualAxisBarChartPanel(id int, title, desc string, gp map[string]int, sql, leftUnit, leftAxisLabel string, overrides []map[string]interface{}) map[string]interface{} {
	return makeDualAxisBarChartPanelImpl(id, title, desc, gp, sql, leftUnit, leftAxisLabel, "none", nil, overrides)
}

func makeDualAxisBarChartPanelImpl(id int, title, desc string, gp map[string]int, sql, unit, axisLabel, stacking string, maxVal *float64, overrides []map[string]interface{}) map[string]interface{} {
	custom := map[string]interface{}{
		"fillOpacity":  88,
		"gradientMode": "none",
		"lineWidth":    1,
	}
	if axisLabel != "" {
		custom["axisLabel"] = axisLabel
	}
	defaults := map[string]interface{}{
		"color":  map[string]interface{}{"mode": "palette-classic"},
		"custom": custom,
	}
	if unit != "" {
		defaults["unit"] = unit
	}
	if maxVal != nil {
		defaults["max"] = *maxVal
	}
	fc := map[string]interface{}{"defaults": defaults}
	if len(overrides) > 0 {
		fc["overrides"] = overrides
	}
	return map[string]interface{}{
		"id":          id,
		"type":        "barchart",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": fc,
		"options": map[string]interface{}{
			"orientation":        "vertical",
			"showValue":          "auto",
			"stacking":           stacking,
			"groupWidth":         0.72,
			"barWidth":           0.88,
			"xTickLabelRotation": 0,
			"legend": map[string]interface{}{
				"showLegend": true,
				"placement":  "bottom",
			},
			"tooltip": map[string]interface{}{
				"mode": "multi",
			},
		},
	}
}

func makeDualAxisTrendPanel(id int, title, desc string, gp map[string]int, sql, xField, xUnit, leftUnit, leftAxisLabel string, overrides []map[string]interface{}) map[string]interface{} {
	custom := map[string]interface{}{
		"drawStyle":         "line",
		"lineInterpolation": "smooth",
		"lineWidth":         2,
		"fillOpacity":       18,
		"gradientMode":      "opacity",
		"showPoints":        "auto",
		"pointSize":         5,
		"spanNulls":         false,
	}
	if leftAxisLabel != "" {
		custom["axisLabel"] = leftAxisLabel
	}
	defaults := map[string]interface{}{
		"color":  map[string]interface{}{"mode": "palette-classic"},
		"custom": custom,
	}
	if leftUnit != "" {
		defaults["unit"] = leftUnit
	}
	allOverrides := make([]map[string]interface{}, 0, len(overrides)+1)
	if xField != "" && xUnit != "" {
		allOverrides = append(allOverrides, overrideUnit(xField, xUnit))
	}
	allOverrides = append(allOverrides, overrides...)
	return map[string]interface{}{
		"id":          id,
		"type":        "trend",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{
			"defaults":  defaults,
			"overrides": allOverrides,
		},
		"options": map[string]interface{}{
			"xField": xField,
			"legend": map[string]interface{}{
				"showLegend": true,
				"placement":  "bottom",
			},
			"tooltip": map[string]interface{}{
				"mode": "multi",
				"sort": "desc",
			},
		},
	}
}

func makeDetailCurveTrendPanel(id int, title, desc string, gp map[string]int, sql, xField, xUnit, leftUnit, leftAxisLabel string, overrides []map[string]interface{}, calcs []string) map[string]interface{} {
	custom := map[string]interface{}{
		"drawStyle":         "line",
		"lineInterpolation": "smooth",
		"lineWidth":         2,
		"fillOpacity":       15,
		"gradientMode":      "opacity",
		"showPoints":        "auto",
		"pointSize":         4,
		"spanNulls":         true,
	}
	if leftAxisLabel != "" {
		custom["axisLabel"] = leftAxisLabel
	}
	defaults := map[string]interface{}{
		"color":  map[string]interface{}{"mode": "palette-classic"},
		"custom": custom,
	}
	if leftUnit != "" {
		defaults["unit"] = leftUnit
	}
	allOverrides := make([]map[string]interface{}, 0, len(overrides)+1)
	if xField != "" && xUnit != "" {
		allOverrides = append(allOverrides, overrideUnitDecimals(xField, xUnit, 1))
	}
	allOverrides = append(allOverrides, overrides...)
	if len(calcs) == 0 {
		calcs = []string{"min", "mean", "max"}
	}
	return map[string]interface{}{
		"id":          id,
		"type":        "trend",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{
			"defaults":  defaults,
			"overrides": allOverrides,
		},
		"options": map[string]interface{}{
			"xField": xField,
			"legend": map[string]interface{}{
				"displayMode": "table",
				"showLegend":  true,
				"placement":   "bottom",
				"calcs":       calcs,
			},
			"tooltip": map[string]interface{}{
				"mode": "multi",
				"sort": "desc",
			},
		},
	}
}

func makeRowPanel(id int, title string, y int) map[string]interface{} {
	return map[string]interface{}{
		"id":        id,
		"type":      "row",
		"title":     title,
		"collapsed": false,
		"gridPos":   grid(0, y, 24, 1),
		"panels":    []interface{}{},
	}
}

func makeStateTimelinePanel(id int, title, desc string, gp map[string]int, sql string) map[string]interface{} {
	return map[string]interface{}{
		"id":          id,
		"type":        "state-timeline",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{
			"defaults": map[string]interface{}{
				"color": map[string]interface{}{"mode": "thresholds"},
				"custom": map[string]interface{}{
					"fillOpacity": 85,
					"lineWidth":   0,
				},
				"mappings": []map[string]interface{}{
					{
						"type": "value",
						"options": map[string]interface{}{
							"Driving":      map[string]interface{}{"color": "blue", "index": 0, "text": "行驶 / Driving"},
							"Charging":     map[string]interface{}{"color": "green", "index": 1, "text": "充电 / Charging"},
							"Idle":         map[string]interface{}{"color": "yellow", "index": 2, "text": "静置 / Idle"},
							"SleepPending": map[string]interface{}{"color": "orange", "index": 3, "text": "等待休眠 / SleepPending"},
							"Suspended":    map[string]interface{}{"color": "purple", "index": 4, "text": "休眠挂起 / Suspended"},
							"Offline":      map[string]interface{}{"color": "dark-red", "index": 5, "text": "离线 / Offline"},
							"AuthExpired":  map[string]interface{}{"color": "red", "index": 6, "text": "鉴权失效 / AuthExpired"},
							"RateLimited":  map[string]interface{}{"color": "semi-dark-orange", "index": 7, "text": "限流 / RateLimited"},
						},
					},
				},
			},
		},
		"options": map[string]interface{}{
			"mergeValues": true,
			"showValue":   "auto",
			"alignValue":  "center",
			"rowHeight":   0.85,
			"legend":      map[string]interface{}{"showLegend": true, "placement": "bottom"},
			"tooltip":     map[string]interface{}{"mode": "single"},
		},
	}
}

func makeHorizBarChartPanel(id int, title, desc string, gp map[string]int, sql string) map[string]interface{} {
	return map[string]interface{}{
		"id":          id,
		"type":        "barchart",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{
			"defaults": map[string]interface{}{
				"color": map[string]interface{}{"mode": "palette-classic"},
				"custom": map[string]interface{}{
					"fillOpacity":  88,
					"gradientMode": "none",
					"lineWidth":    1,
				},
			},
		},
		"options": map[string]interface{}{
			"orientation":        "horizontal",
			"showValue":          "always",
			"xTickLabelRotation": 0,
			"legend": map[string]interface{}{
				"showLegend": false,
			},
			"tooltip": map[string]interface{}{
				"mode": "single",
			},
		},
	}
}

func makeGaugePanel(id int, title, desc string, gp map[string]int, sql, unit string, thresholds []map[string]interface{}, minVal, maxVal float64) map[string]interface{} {
	return map[string]interface{}{
		"id":          id,
		"type":        "gauge",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{
			"defaults": map[string]interface{}{
				"unit":  unit,
				"min":   minVal,
				"max":   maxVal,
				"color": map[string]interface{}{"mode": "thresholds"},
				"thresholds": map[string]interface{}{
					"mode":  "absolute",
					"steps": thresholds,
				},
			},
		},
		"options": map[string]interface{}{
			"reduceOptions": map[string]interface{}{
				"calcs":  []string{"lastNotNull"},
				"fields": "",
				"values": false,
			},
			"showThresholdLabels":  false,
			"showThresholdMarkers": true,
			"sizing":               "auto",
		},
	}
}

func makeBarGaugePanel(id int, title, desc string, gp map[string]int, sql, unit string, thresholds []map[string]interface{}, minVal, maxVal *float64, displayMode string) map[string]interface{} {
	if displayMode == "" {
		displayMode = "gradient"
	}
	defaults := map[string]interface{}{
		"color": map[string]interface{}{"mode": "thresholds"},
	}
	if unit != "" {
		defaults["unit"] = unit
	}
	if minVal != nil {
		defaults["min"] = *minVal
	}
	if maxVal != nil {
		defaults["max"] = *maxVal
	}
	if len(thresholds) > 0 {
		defaults["thresholds"] = map[string]interface{}{
			"mode":  "absolute",
			"steps": thresholds,
		}
	} else {
		defaults["color"] = map[string]interface{}{"mode": "palette-classic"}
	}
	return map[string]interface{}{
		"id":          id,
		"type":        "bargauge",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{"defaults": defaults},
		"options": map[string]interface{}{
			"orientation":  "horizontal",
			"displayMode":  displayMode,
			"valueMode":    "color",
			"showUnfilled": true,
			"reduceOptions": map[string]interface{}{
				"calcs":  []string{"lastNotNull"},
				"fields": "",
				"values": true,
			},
		},
	}
}

func makePieChartPanel(id int, title, desc string, gp map[string]int, sql, unit string) map[string]interface{} {
	defaults := map[string]interface{}{
		"color": map[string]interface{}{"mode": "palette-classic-by-name"},
	}
	if unit != "" {
		defaults["unit"] = unit
	}
	return map[string]interface{}{
		"id":          id,
		"type":        "piechart",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": map[string]interface{}{"defaults": defaults},
		"options": map[string]interface{}{
			"pieType":       "donut",
			"displayLabels": []string{"percent"},
			"legend": map[string]interface{}{
				"displayMode": "table",
				"placement":   "right",
				"showLegend":  true,
				"values":      []string{"value", "percent"},
			},
			"tooltip": map[string]interface{}{"mode": "single"},
			"reduceOptions": map[string]interface{}{
				"calcs":  []string{"lastNotNull"},
				"fields": "",
				"values": true,
			},
		},
	}
}

func makeWidePieChartPanel(id int, title, desc string, gp map[string]int, sql, unit string, legendValues []string, overrides []map[string]interface{}) map[string]interface{} {
	if len(legendValues) == 0 {
		legendValues = []string{"value", "percent"}
	}
	defaults := map[string]interface{}{
		"color": map[string]interface{}{"mode": "palette-classic-by-name"},
	}
	if unit != "" {
		defaults["unit"] = unit
	}
	fc := map[string]interface{}{"defaults": defaults}
	if len(overrides) > 0 {
		fc["overrides"] = overrides
	}
	return map[string]interface{}{
		"id":          id,
		"type":        "piechart",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": fc,
		"options": map[string]interface{}{
			"pieType":       "donut",
			"displayLabels": []string{"percent"},
			"legend": map[string]interface{}{
				"displayMode": "table",
				"placement":   "right",
				"showLegend":  true,
				"values":      legendValues,
			},
			"tooltip": map[string]interface{}{"mode": "single"},
			"reduceOptions": map[string]interface{}{
				"calcs":  []string{"lastNotNull"},
				"fields": "",
				"values": false,
			},
		},
	}
}

func makeTablePanel(id int, title, desc string, gp map[string]int, sql string, overrides []map[string]interface{}) map[string]interface{} {
	fc := map[string]interface{}{
		"defaults": map[string]interface{}{
			"custom": map[string]interface{}{
				"filterable": false,
				"inspect":    false,
			},
		},
	}
	if len(overrides) > 0 {
		fc["overrides"] = overrides
	}
	return map[string]interface{}{
		"id":          id,
		"type":        "table",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"fieldConfig": fc,
		"options": map[string]interface{}{
			"showHeader": true,
			"cellHeight": "sm",
			"footer": map[string]interface{}{
				"show": false,
			},
		},
	}
}

func makeTimeseriesPanel(id int, title, desc string, gp map[string]int, sql, defaultUnit string, overrides []map[string]interface{}, drawStyle string, calcs []string) map[string]interface{} {
	if drawStyle == "" {
		drawStyle = "line"
	}
	if len(calcs) == 0 {
		calcs = []string{"mean", "max", "lastNotNull"}
	}
	fillOpacity := 15
	gradMode := "opacity"
	if drawStyle == "bars" {
		fillOpacity = 85
		gradMode = "none"
	}
	showPoints := "auto"
	if drawStyle == "bars" {
		showPoints = "never"
	}
	defaults := map[string]interface{}{
		"color": map[string]interface{}{"mode": "palette-classic"},
		"custom": map[string]interface{}{
			"drawStyle":         drawStyle,
			"lineInterpolation": "smooth",
			"lineWidth":         2,
			"fillOpacity":       fillOpacity,
			"gradientMode":      gradMode,
			"showPoints":        showPoints,
			"pointSize":         4,
			"spanNulls":         true,
		},
	}
	if defaultUnit != "" {
		defaults["unit"] = defaultUnit
	}
	fc := map[string]interface{}{"defaults": defaults}
	if len(overrides) > 0 {
		fc["overrides"] = overrides
	}
	return map[string]interface{}{
		"id":          id,
		"type":        "timeseries",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTS(sql),
		"fieldConfig": fc,
		"options": map[string]interface{}{
			"tooltip": map[string]interface{}{"mode": "multi", "sort": "desc"},
			"legend": map[string]interface{}{
				"displayMode": "table",
				"placement":   "bottom",
				"showLegend":  true,
				"calcs":       calcs,
			},
		},
	}
}

func makeGeomapPanel(id int, title, desc string, gp map[string]int, sql string, layers []map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"id":          id,
		"type":        "geomap",
		"title":       title,
		"description": desc,
		"gridPos":     gp,
		"datasource":  ds(),
		"targets":     targetTable(sql),
		"options": map[string]interface{}{
			"basemap": map[string]interface{}{
				"type":   "osm-standard",
				"name":   "OpenStreetMap",
				"config": map[string]interface{}{},
			},
			"controls": map[string]interface{}{
				"mouseWheelZoom":  true,
				"showAttribution": true,
				"showDebug":       false,
				"showMeasure":     false,
				"showScale":       true,
				"showZoom":        true,
			},
			"tooltip": map[string]interface{}{"mode": "details"},
			"view": map[string]interface{}{
				"id":        "fit",
				"allLayers": true,
				"lastOnly":  false,
				"lat":       35,
				"lon":       105,
				"zoom":      15,
				"padding":   10,
			},
			"layers": layers,
		},
	}
}

func markerLayer(name, color string, size int) map[string]interface{} {
	return map[string]interface{}{
		"type": "markers",
		"name": name,
		"config": map[string]interface{}{
			"showLegend": false,
			"style": map[string]interface{}{
				"color":   map[string]interface{}{"fixed": color},
				"size":    map[string]interface{}{"fixed": size},
				"opacity": 0.9,
				"symbol":  map[string]interface{}{"fixed": "img/icons/marker/circle.svg", "mode": "fixed"},
			},
		},
		"location": map[string]interface{}{
			"mode":      "coords",
			"latitude":  "latitude",
			"longitude": "longitude",
		},
	}
}

func subtleMarkerLayer(name, color string, size int, opacity float64) map[string]interface{} {
	return map[string]interface{}{
		"type": "markers",
		"name": name,
		"config": map[string]interface{}{
			"showLegend": false,
			"style": map[string]interface{}{
				"color":   map[string]interface{}{"fixed": color},
				"size":    map[string]interface{}{"fixed": size},
				"opacity": opacity,
				"symbol":  map[string]interface{}{"fixed": "img/icons/marker/circle.svg", "mode": "fixed"},
			},
		},
		"location": map[string]interface{}{
			"mode":      "coords",
			"latitude":  "latitude",
			"longitude": "longitude",
		},
	}
}

func densityMarkerLayer(name, countField string) map[string]interface{} {
	return map[string]interface{}{
		"type": "markers",
		"name": name,
		"config": map[string]interface{}{
			"showLegend": true,
			"style": map[string]interface{}{
				"color":   map[string]interface{}{"field": countField, "fixed": "orange"},
				"size":    map[string]interface{}{"field": countField, "fixed": 6, "min": 4, "max": 18},
				"opacity": 0.68,
				"symbol":  map[string]interface{}{"fixed": "img/icons/marker/circle.svg", "mode": "fixed"},
			},
		},
		"location": map[string]interface{}{
			"mode":      "coords",
			"latitude":  "latitude",
			"longitude": "longitude",
		},
	}
}

func routeLayer(name, color string, width int) map[string]interface{} {
	return map[string]interface{}{
		"type": "route",
		"name": name,
		"config": map[string]interface{}{
			"showLegend": false,
			"style": map[string]interface{}{
				"color":   map[string]interface{}{"fixed": color},
				"size":    map[string]interface{}{"fixed": width},
				"opacity": 0.85,
			},
		},
		"location": map[string]interface{}{
			"mode":      "coords",
			"latitude":  "latitude",
			"longitude": "longitude",
		},
	}
}

func overrideUnit(name, unit string) map[string]interface{} {
	return map[string]interface{}{
		"matcher": map[string]interface{}{"id": "byName", "options": name},
		"properties": []map[string]interface{}{
			{"id": "unit", "value": unit},
		},
	}
}

func overrideUnitDecimals(name, unit string, decimals int) map[string]interface{} {
	return map[string]interface{}{
		"matcher": map[string]interface{}{"id": "byName", "options": name},
		"properties": []map[string]interface{}{
			{"id": "unit", "value": unit},
			{"id": "decimals", "value": decimals},
		},
	}
}

func overrideHidden(name string) map[string]interface{} {
	return map[string]interface{}{
		"matcher": map[string]interface{}{"id": "byName", "options": name},
		"properties": []map[string]interface{}{
			{"id": "custom.hidden", "value": true},
		},
	}
}

func overrideColorThresholds(name string, steps []map[string]interface{}, cellMode string) map[string]interface{} {
	return map[string]interface{}{
		"matcher": map[string]interface{}{"id": "byName", "options": name},
		"properties": []map[string]interface{}{
			{"id": "color", "value": map[string]interface{}{"mode": "thresholds"}},
			{"id": "thresholds", "value": map[string]interface{}{"mode": "absolute", "steps": steps}},
			{"id": "custom.cellOptions", "value": map[string]interface{}{"type": cellMode}},
		},
	}
}

func overrideAxisRight(name, unit string, minVal, maxVal *float64) map[string]interface{} {
	props := []map[string]interface{}{
		{"id": "custom.axisPlacement", "value": "right"},
		{"id": "unit", "value": unit},
	}
	if minVal != nil {
		props = append(props, map[string]interface{}{"id": "min", "value": *minVal})
	}
	if maxVal != nil {
		props = append(props, map[string]interface{}{"id": "max", "value": *maxVal})
	}
	return map[string]interface{}{
		"matcher":    map[string]interface{}{"id": "byName", "options": name},
		"properties": props,
	}
}

func overrideSeriesStack(name, group string) map[string]interface{} {
	return map[string]interface{}{
		"matcher": map[string]interface{}{"id": "byName", "options": name},
		"properties": []map[string]interface{}{
			{"id": "custom.stacking", "value": map[string]interface{}{"group": group, "mode": "normal"}},
		},
	}
}

func overrideSeriesColor(name, color string) map[string]interface{} {
	return map[string]interface{}{
		"matcher": map[string]interface{}{"id": "byName", "options": name},
		"properties": []map[string]interface{}{
			{"id": "color", "value": map[string]interface{}{"mode": "fixed", "fixedColor": color}},
		},
	}
}

func overrideBarAxisRight(name, unit, axisLabel, color string, minVal, maxVal *float64) map[string]interface{} {
	props := []map[string]interface{}{
		{"id": "custom.axisPlacement", "value": "right"},
		{"id": "unit", "value": unit},
	}
	if axisLabel != "" {
		props = append(props, map[string]interface{}{"id": "custom.axisLabel", "value": axisLabel})
	}
	if color != "" {
		props = append(props, map[string]interface{}{"id": "color", "value": map[string]interface{}{"mode": "fixed", "fixedColor": color}})
	}
	if minVal != nil {
		props = append(props, map[string]interface{}{"id": "min", "value": *minVal})
	}
	if maxVal != nil {
		props = append(props, map[string]interface{}{"id": "max", "value": *maxVal})
	}
	return map[string]interface{}{
		"matcher":    map[string]interface{}{"id": "byName", "options": name},
		"properties": props,
	}
}

func overrideBarSeriesRight(name, unit, color string) map[string]interface{} {
	props := []map[string]interface{}{
		{"id": "custom.drawStyle", "value": "bars"},
		{"id": "custom.fillOpacity", "value": 85},
		{"id": "custom.gradientMode", "value": "none"},
		{"id": "custom.lineWidth", "value": 0},
		{"id": "custom.axisPlacement", "value": "right"},
		{"id": "unit", "value": unit},
	}
	if color != "" {
		props = append(props, map[string]interface{}{"id": "color", "value": map[string]interface{}{"mode": "fixed", "fixedColor": color}})
	}
	return map[string]interface{}{
		"matcher":    map[string]interface{}{"id": "byName", "options": name},
		"properties": props,
	}
}

func overrideTrendRightLine(name, unit, axisLabel, color string, softMin, softMax *float64) map[string]interface{} {
	props := []map[string]interface{}{
		{"id": "custom.drawStyle", "value": "line"},
		{"id": "custom.lineInterpolation", "value": "smooth"},
		{"id": "custom.fillOpacity", "value": 0},
		{"id": "custom.lineWidth", "value": 2},
		{"id": "custom.showPoints", "value": "auto"},
		{"id": "custom.pointSize", "value": 5},
		{"id": "custom.axisPlacement", "value": "right"},
		{"id": "unit", "value": unit},
	}
	if axisLabel != "" {
		props = append(props, map[string]interface{}{"id": "custom.axisLabel", "value": axisLabel})
	}
	if color != "" {
		props = append(props, map[string]interface{}{"id": "color", "value": map[string]interface{}{"mode": "fixed", "fixedColor": color}})
	}
	if softMin != nil {
		props = append(props, map[string]interface{}{"id": "custom.axisSoftMin", "value": *softMin})
	}
	if softMax != nil {
		props = append(props, map[string]interface{}{"id": "custom.axisSoftMax", "value": *softMax})
	}
	return map[string]interface{}{
		"matcher":    map[string]interface{}{"id": "byName", "options": name},
		"properties": props,
	}
}

func overrideSeriesLineRight(name, unit string, minVal, maxVal *float64) map[string]interface{} {
	return overrideSeriesLineRightColored(name, unit, "", minVal, maxVal)
}

func overrideSeriesLineRightColored(name, unit, color string, minVal, maxVal *float64) map[string]interface{} {
	props := []map[string]interface{}{
		{"id": "custom.drawStyle", "value": "line"},
		{"id": "custom.fillOpacity", "value": 0},
		{"id": "custom.lineWidth", "value": 2},
		{"id": "custom.showPoints", "value": "always"},
		{"id": "custom.axisPlacement", "value": "right"},
		{"id": "unit", "value": unit},
	}
	if color != "" {
		props = append(props, map[string]interface{}{"id": "color", "value": map[string]interface{}{"mode": "fixed", "fixedColor": color}})
	}
	if minVal != nil {
		props = append(props, map[string]interface{}{"id": "min", "value": *minVal})
	}
	if maxVal != nil {
		props = append(props, map[string]interface{}{"id": "max", "value": *maxVal})
	}
	return map[string]interface{}{
		"matcher":    map[string]interface{}{"id": "byName", "options": name},
		"properties": props,
	}
}

func overrideWidth(name string, width int) map[string]interface{} {
	return map[string]interface{}{
		"matcher": map[string]interface{}{"id": "byName", "options": name},
		"properties": []map[string]interface{}{
			{"id": "custom.width", "value": width},
		},
	}
}

func overrideMinMax(name string, minVal, maxVal float64) map[string]interface{} {
	return map[string]interface{}{
		"matcher": map[string]interface{}{"id": "byName", "options": name},
		"properties": []map[string]interface{}{
			{"id": "min", "value": minVal},
			{"id": "max", "value": maxVal},
		},
	}
}

func overrideDataLink(name, linkTitle, url string) map[string]interface{} {
	return map[string]interface{}{
		"matcher": map[string]interface{}{"id": "byName", "options": name},
		"properties": []map[string]interface{}{
			{
				"id": "links",
				"value": []map[string]interface{}{
					{
						"title":       linkTitle,
						"url":         url,
						"targetBlank": false,
					},
				},
			},
		},
	}
}

func fptr(v float64) *float64 { return &v }

const (
	defaultAdminURL = "http://127.0.0.1:4000"
	githubRepoURL   = "https://github.com/MakeDieOrz/mimate"
)

func buildLinks(l lang, currentSlug string) []map[string]interface{} {
	switchTitle := "EN"
	otherLang := langEN
	if l == langEN {
		switchTitle = "中文"
		otherLang = langZH
	}

	links := make([]map[string]interface{}, 0, len(navOrder)+3)
	for _, n := range navOrder {
		u := "/d/" + uidFor(l, n.Slug)
		if n.Slug != "10-system-health" {
			u += "?var-vehicle_id=${vehicle_id}"
		}
		links = append(links, map[string]interface{}{
			"title":       n.Label.get(l),
			"type":        "link",
			"url":         u,
			"keepTime":    false,
			"includeVars": false,
			"targetBlank": false,
			"icon":        n.Icon,
		})
	}
	langURL := "/d/" + uidFor(otherLang, currentSlug)
	if currentSlug != "10-system-health" {
		langURL += "?var-vehicle_id=${vehicle_id}"
	}
	links = append(links,
		map[string]interface{}{
			"title":       switchTitle,
			"type":        "link",
			"url":         langURL,
			"keepTime":    true,
			"includeVars": false,
			"targetBlank": false,
			"icon":        "globe",
		},
		map[string]interface{}{
			"title":       tPair(l, "管理后台", "Admin"),
			"type":        "link",
			"url":         defaultAdminURL,
			"keepTime":    false,
			"includeVars": false,
			"targetBlank": true,
			"icon":        "cog",
		},
		map[string]interface{}{
			"title":       "GitHub",
			"type":        "link",
			"url":         githubRepoURL,
			"keepTime":    false,
			"includeVars": false,
			"targetBlank": true,
			"icon":        "external link",
		},
	)
	return links
}

func buildVars(l lang, kinds []string) []map[string]interface{} {
	var out []map[string]interface{}
	for _, k := range kinds {
		switch k {
		case "vehicle":
			label := "车辆"
			if l == langEN {
				label = "Vehicle"
			}
			out = append(out, map[string]interface{}{
				"name":        "vehicle_id",
				"type":        "query",
				"label":       label,
				"datasource":  ds(),
				"query":       `SELECT id AS __value, COALESCE(NULLIF(display_name, ''), model, 'Vehicle #' || id) AS __text FROM analytics.v_vehicles ORDER BY id;`,
				"refresh":     1,
				"sort":        0,
				"includeAll":  false,
				"multi":       false,
				"skipUrlSync": false,
				"current":     map[string]interface{}{},
				"options":     []interface{}{},
				"definition":  "",
			})
		case "trip":
			label := "选择行程"
			if l == langEN {
				label = "Trip"
			}
			out = append(out, map[string]interface{}{
				"name":        "trip_id",
				"type":        "query",
				"label":       label,
				"datasource":  ds(),
				"query":       fmt.Sprintf(`SELECT id AS __value, '#' || id || ' · ' || to_char(started_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI') || ' · ' || ROUND(COALESCE(distance_km, 0)::numeric, 1) || 'km' AS __text FROM analytics.v_drives WHERE %s ORDER BY started_at DESC LIMIT 100;`, vehicleCond("vehicle_id")),
				"refresh":     2,
				"sort":        0,
				"includeAll":  false,
				"multi":       false,
				"skipUrlSync": false,
				"current":     map[string]interface{}{},
				"options":     []interface{}{},
			})
		case "session":
			label := "选择充电记录"
			defaultLoc := "充电"
			if l == langEN {
				label = "Session"
				defaultLoc = "Charging"
			}
			out = append(out, map[string]interface{}{
				"name":        "session_id",
				"type":        "query",
				"label":       label,
				"datasource":  ds(),
				"query":       fmt.Sprintf(`SELECT id AS __value, '#' || id || ' · ' || to_char(started_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI') || ' · ' || COALESCE(NULLIF(geofence_name, ''), NULLIF(location_name, ''), '%s') || ' · ' || ROUND(COALESCE(effective_energy_kwh, 0)::numeric, 1) || 'kWh' AS __text FROM analytics.v_charges WHERE %s ORDER BY started_at DESC LIMIT 100;`, defaultLoc, vehicleCond("vehicle_id")),
				"refresh":     2,
				"sort":        0,
				"includeAll":  false,
				"multi":       false,
				"skipUrlSync": false,
				"current":     map[string]interface{}{},
				"options":     []interface{}{},
			})
		}
	}
	return out
}

func tPair(l lang, zh, en string) string {
	if l == langZH {
		return zh
	}
	return en
}

func allSpecs() []dashSpec {
	socThresholds := []map[string]interface{}{
		{"color": "red", "value": nil},
		{"color": "orange", "value": 20},
		{"color": "yellow", "value": 40},
		{"color": "green", "value": 60},
	}
	maintThresholds := []map[string]interface{}{
		{"color": "red", "value": nil},
		{"color": "orange", "value": 15},
		{"color": "yellow", "value": 35},
		{"color": "green", "value": 60},
	}
	tireThresholds := []map[string]interface{}{
		{"color": "red", "value": nil},
		{"color": "yellow", "value": 2.1},
		{"color": "green", "value": 2.3},
		{"color": "yellow", "value": 2.9},
		{"color": "red", "value": 3.2},
	}
	sleepThresholds := []map[string]interface{}{
		{"color": "orange", "value": nil},
		{"color": "yellow", "value": 50},
		{"color": "green", "value": 80},
	}
	successThresholds := []map[string]interface{}{
		{"color": "red", "value": nil},
		{"color": "yellow", "value": 90},
		{"color": "green", "value": 98},
	}
	errorThresholds := []map[string]interface{}{
		{"color": "green", "value": nil},
		{"color": "yellow", "value": 1},
		{"color": "red", "value": 5},
	}
	effThresholds := []map[string]interface{}{
		{"color": "green", "value": nil},
		{"color": "yellow", "value": 16},
		{"color": "orange", "value": 20},
		{"color": "red", "value": 24},
	}
	scoreThresholds := []map[string]interface{}{
		{"color": "red", "value": nil},
		{"color": "yellow", "value": 60},
		{"color": "green", "value": 80},
	}

	return []dashSpec{
		// 01 · Overview
		{
			Slug:  "01-overview",
			Tags:  []string{"overview"},
			Title: locText{ZH: "01 · 车辆总览", EN: "01 · Overview"},
			Time:  [2]string{"now-7d", "now"},
			Ref:   "1m",
			Vars:  []string{"vehicle"},
			Guide: locText{
				ZH: "**车辆总览**：查看电量仪表盘、续航、车位/哨兵、实时位置（OpenStreetMap 免 Key 底图）、保养耗材进度条与家充桩状态。使用顶部快捷栏切换页面或右上角 `English` 切换语言。",
				EN: "**Overview**: Live battery SOC gauge, range, parking spot/sentry, vehicle position (key-free OpenStreetMap), consumable life bars, and wallbox status. Use the top bar to navigate or `简体中文` for Chinese.",
			},
			Panels: func(l lang, _, _ string) []map[string]interface{} {
				vc := vehicleCond("vehicle_id")
				vidc := vehicleCond("id")
				spotLabel := tPair(l, "车位", "Spot")
				sentryLabel := tPair(l, "哨兵", "Sentry")
				insideLabel := tPair(l, "车内", "Inside")
				outsideLabel := tPair(l, "车外", "Outside")
				return []map[string]interface{}{
					makeRowPanel(101, tPair(l, "实时车况与位置", "Live Status & Location"), 0),
					makeGaugePanel(2, tPair(l, "当前电量", "Battery SOC"), tPair(l, "最新采集的动力电池电量百分比", "Latest battery state of charge"), grid(0, 1, 4, 5),
						fmt.Sprintf(`SELECT soc_percent AS "SOC" FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`, vc),
						"percent", socThresholds, 0, 100),
					makeStatPanel(3, l, tPair(l, "动态续航", "Dynamic Range"), tPair(l, "车辆根据近期能耗估算的剩余续航", "Estimated remaining range"), grid(4, 1, 4, 5),
						fmt.Sprintf(`SELECT range_km AS "Range" FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`, vc),
						" km", nil, nil, nil, "value"),
					makeStatPanel(4, l, tPair(l, "CLTC 标准续航", "CLTC Range"), tPair(l, "标准工况下的表显剩余续航", "Standard CLTC remaining range"), grid(8, 1, 4, 5),
						fmt.Sprintf(`SELECT standard_range_km AS "CLTC" FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`, vc),
						" km", nil, nil, nil, "value"),
					makeStatPanel(5, l, tPair(l, "总里程", "Odometer"), tPair(l, "车辆累计行驶总里程", "Lifetime vehicle odometer"), grid(12, 1, 4, 5),
						fmt.Sprintf(`SELECT odometer_km AS "Odo" FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`, vc),
						" km", nil, nil, nil, "value"),
					makeStatPanel(6, l, tPair(l, "车内 / 车外温度", "Inside / Outside Temp"), tPair(l, "最新采集的车舱内外温度", "Cabin and ambient temperature"), grid(16, 1, 4, 5),
						fmt.Sprintf(`SELECT inside_temp_c AS "%s", outside_temp_c AS "%s" FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`, insideLabel, outsideLabel, vc),
						"celsius", nil, nil, nil, "value"),
					makeTextStatPanel(7, tPair(l, "车位 & 哨兵", "Spot & Sentry"), tPair(l, "地下车库识别车位及哨兵模式状态", "Parking spot and sentry mode"), grid(20, 1, 4, 5),
						fmt.Sprintf(`SELECT COALESCE(NULLIF(parking_spot, ''), '-') AS "%s", %s AS "%s" FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`,
							spotLabel, boolLabelSQL("sentry_mode_on", l, "开启", "关闭", "ON", "OFF"), sentryLabel, vc)),

					makeGeomapPanel(8, tPair(l, "当前位置", "Current Location"),
						"",
						grid(0, 6, 12, 9),
						fmt.Sprintf(`SELECT display_name AS "%s", wgs84_lat AS latitude, wgs84_lon AS longitude, soc_percent AS "%s", COALESCE(parking_spot, '-') AS "%s" FROM analytics.v_latest_states WHERE %s AND wgs84_lat IS NOT NULL AND wgs84_lon IS NOT NULL;`,
							tPair(l, "车辆", "Vehicle"), tPair(l, "电量(%)", "SOC (%)"), tPair(l, "车位", "Spot"), vc),
						[]map[string]interface{}{
							markerLayer(tPair(l, "车辆位置", "Vehicle"), "blue", 10),
						}),

					makeTablePanel(9, tPair(l, "车辆与采集状态", "Vehicles & Status"),
						"",
						grid(12, 6, 12, 4),
						fmt.Sprintf(`SELECT display_name AS "%s", model AS "%s", plate AS "%s", %s AS "%s", %s AS "%s", updated_at AS "%s" FROM analytics.v_vehicles WHERE %s ORDER BY id;`,
							tPair(l, "名称", "Name"), tPair(l, "车型", "Model"), tPair(l, "车牌", "Plate"),
							collectorStateSQL("collector_state", l), tPair(l, "采集策略", "Collector State"),
							activitySQL("vehicle_activity", l), tPair(l, "推断车态", "Activity"),
							tPair(l, "更新时间", "Updated At"), vidc),
						[]map[string]interface{}{
							overrideWidth(tPair(l, "更新时间", "Updated At"), 165),
						}),

					makeBarGaugePanel(10, tPair(l, "保养耗材剩余寿命", "Maintenance Consumable Life"),
						tPair(l, "绿 ≥60% · 黄 ≥35% · 橙 ≥15% · 红 <15%", "Green >=60% · Yellow >=35% · Orange >=15% · Red <15%"),
						grid(12, 10, 12, 5),
						fmt.Sprintf(`SELECT name AS metric, remaining_pct AS value FROM analytics.v_maintenance WHERE %s ORDER BY remaining_pct ASC;`, vc),
						"percent", maintThresholds, fptr(0), fptr(100), "lcd"),

					makeTablePanel(11, tPair(l, "最新车况快照", "Latest Vehicle States"),
						tPair(l, "车速、挡位、车锁、空调、哨兵与采样时间", "Speed, gear, lock, AC, sentry, and observed timestamp"),
						grid(0, 15, 24, 6),
						fmt.Sprintf(`SELECT display_name AS "%s", soc_percent AS "%s", range_km AS "%s", standard_range_km AS "CLTC(km)", speed_kmh AS "%s", gear AS "%s", %s AS "%s", %s AS "%s", %s AS "%s", inside_temp_c AS "%s", outside_temp_c AS "%s", observed_at AS "%s" FROM analytics.v_latest_states WHERE %s ORDER BY vehicle_id;`,
							tPair(l, "车辆", "Vehicle"), tPair(l, "电量(%)", "SOC (%)"), tPair(l, "续航(km)", "Range (km)"),
							tPair(l, "车速(km/h)", "Speed"), tPair(l, "挡位", "Gear"),
							boolLabelSQL("locked", l, "已锁", "未锁", "Locked", "Unlocked"), tPair(l, "车锁", "Lock"),
							boolLabelSQL("ac_on", l, "开启", "关闭", "ON", "OFF"), tPair(l, "空调", "AC"),
							boolLabelSQL("sentry_mode_on", l, "开启", "关闭", "ON", "OFF"), tPair(l, "哨兵", "Sentry"),
							tPair(l, "车内(°C)", "In (°C)"), tPair(l, "车外(°C)", "Out (°C)"),
							tPair(l, "采样时间", "Observed At"), vc), nil),

					makeRowPanel(102, tPair(l, "家充、权益与车机状态", "Wallbox, Equities & Vehicle Care"), 21),
					makeTablePanel(12, tPair(l, "家充桩状态", "Home Wallbox Chargers"),
						tPair(l, "账号下绑定的家用充电桩在线状态与本月/本年电量", "Bound residential wallbox online status and energy totals"),
						grid(0, 22, 12, 6),
						fmt.Sprintf(`SELECT name AS "%s", model AS "%s", firmware_version AS "%s", %s AS "%s", month_kwh AS "%s", year_kwh AS "%s", updated_at AS "%s" FROM analytics.v_home_chargers ORDER BY id;`,
							tPair(l, "名称", "Name"), tPair(l, "型号", "Model"), tPair(l, "固件", "Firmware"),
							onlineStatusSQL("online_status", l), tPair(l, "状态", "Status"),
							tPair(l, "本月(kWh)", "Month (kWh)"), tPair(l, "本年(kWh)", "Year (kWh)"),
							tPair(l, "更新时间", "Updated At")),
						[]map[string]interface{}{
							overrideUnit(tPair(l, "本月(kWh)", "Month (kWh)"), " kWh"),
							overrideUnit(tPair(l, "本年(kWh)", "Year (kWh)"), " kWh"),
							overrideWidth(tPair(l, "名称", "Name"), 120),
							overrideWidth(tPair(l, "型号", "Model"), 150),
						}),

					makeTablePanel(13, tPair(l, "服务与权益到期提醒", "Service Reminders & Equities"),
						tPair(l, "未到期事项优先按剩余天数升序排列", "Upcoming reminders and equities sorted first"),
						grid(12, 22, 12, 6),
						fmt.Sprintf(`SELECT item_type AS "%s", title AS "%s", detail AS "%s", due_at AS "%s", days_remaining AS "%s" FROM (
SELECT '%s' AS item_type, title, COALESCE(NULLIF(description, ''), '-') AS detail, due_at, days_remaining FROM analytics.v_service_reminders WHERE %s
UNION ALL
SELECT '%s' AS item_type, title, COALESCE(NULLIF(status_text, ''), '-') AS detail, ended_at AS due_at, days_remaining FROM analytics.v_equity_packages WHERE %s
) u
ORDER BY (days_remaining < 0) ASC NULLS LAST, days_remaining ASC NULLS LAST LIMIT 20;`,
							tPair(l, "类型", "Type"), tPair(l, "事项", "Title"),
							tPair(l, "说明/状态", "Detail"), tPair(l, "到期日期", "Due Date"), tPair(l, "剩余(天)", "Days Left"),
							tPair(l, "提醒", "Reminder"), vc,
							tPair(l, "权益", "Equity"), vc),
						[]map[string]interface{}{
							overrideWidth(tPair(l, "类型", "Type"), 70),
							overrideWidth(tPair(l, "剩余(天)", "Days Left"), 80),
						}),

					makeTablePanel(14, tPair(l, "车机流量与哨兵状态 (近 14 天)", "Vehicle Network & Sentry (14d)"),
						tPair(l, "每日记录的车载网络剩余天数与哨兵事件计数", "Daily network quota balance and sentry event counts"),
						grid(0, 28, 24, 7),
						fmt.Sprintf(`SELECT stat_date AS "%s", traffic_surplus AS "%s", traffic_unit AS "%s", sentry_day_count AS "%s", sentry_total_count AS "%s" FROM analytics.v_vehicle_daily_metrics WHERE %s ORDER BY stat_date DESC LIMIT 14;`,
							tPair(l, "日期", "Date"), tPair(l, "流量剩余", "Network Left"),
							tPair(l, "单位", "Unit"), tPair(l, "当日哨兵", "Sentry Today"), tPair(l, "累计哨兵", "Sentry Total"), vc), nil),
				}
			},
		},

		// 02 · Drives
		{
			Slug:  "02-drives",
			Tags:  []string{"drives"},
			Title: locText{ZH: "02 · 行程记录", EN: "02 · Drives"},
			Time:  [2]string{"now-30d", "now"},
			Ref:   "5m",
			Vars:  []string{"vehicle"},
			Guide: locText{
				ZH: "**行程记录**：统计时间范围内的行驶次数、里程、平均电耗与智驾里程。**点击下方表格中的任意「ID」可一键跳转到 `03 · 行程详情` 查看轨迹与车速/SOC 曲线。**",
				EN: "**Drives**: Trip count, distance, average consumption, and assisted driving mileage within the selected time range. **Click any `ID` below to open `03 · Trip Detail`.**",
			},
			Panels: func(l lang, uidPrefix, _ string) []map[string]interface{} {
				vc := vehicleCond("vehicle_id")
				durCol := tPair(l, "时长", "Duration")
				consCol := tPair(l, "电耗(kWh/100km)", "kWh/100km")
				weightedConsExpr := `COALESCE((SUM(energy_used_kwh) FILTER (WHERE distance_km > 0 AND energy_used_kwh > 0) / NULLIF(SUM(distance_km) FILTER (WHERE distance_km > 0 AND energy_used_kwh > 0), 0)) * 100.0, AVG(avg_consumption) FILTER (WHERE avg_consumption IS NOT NULL))`
				drillURL := fmt.Sprintf("/d/%s03-trip-detail?var-vehicle_id=${vehicle_id}&var-trip_id=${__value.raw}&from=${__data.fields.start_ms}&to=${__data.fields.end_ms}", uidPrefix)
				return []map[string]interface{}{
					makeRowPanel(201, tPair(l, "行驶概览", "Driving Overview"), 0),
					makeStatPanel(2, l, tPair(l, "行程次数", "Total Drives"), tPair(l, "所选时间范围内的行程总数", "Trips in range"), grid(0, 1, 6, 4),
						fmt.Sprintf(`SELECT COUNT(*) AS "Drives" FROM analytics.v_drives WHERE %s AND $__timeFilter(started_at);`, vc), "", nil, nil, nil, "value"),
					makeStatPanel(3, l, tPair(l, "总行驶里程", "Total Distance"), tPair(l, "所选时间范围内的累计行驶里程", "Total distance driven"), grid(6, 1, 6, 4),
						fmt.Sprintf(`SELECT ROUND(COALESCE(SUM(distance_km), 0)::numeric, 1) AS "Distance" FROM analytics.v_drives WHERE %s AND $__timeFilter(started_at);`, vc), " km", nil, nil, nil, "value"),
					makeStatPanel(4, l, tPair(l, "平均电耗", "Avg Consumption"), tPair(l, "按里程加权的百公里电耗", "Distance-weighted kWh/100km"), grid(12, 1, 6, 4),
						fmt.Sprintf(`SELECT ROUND((%s)::numeric, 2) AS "Avg" FROM analytics.v_drives WHERE %s AND $__timeFilter(started_at);`, weightedConsExpr, vc), " kWh/100km", effThresholds, nil, nil, "value"),
					makeStatPanel(5, l, tPair(l, "智驾累计里程", "Assisted Driving"), tPair(l, "所选时间范围内的辅助驾驶里程", "Total AD distance"), grid(18, 1, 6, 4),
						fmt.Sprintf(`SELECT ROUND(COALESCE(SUM(assisted_drive_km), 0)::numeric, 1) AS "AD" FROM analytics.v_drives WHERE %s AND $__timeFilter(started_at);`, vc), " km", nil, nil, nil, "value"),

					makeTimeseriesPanel(6, tPair(l, "每日里程与电耗", "Daily Distance & Consumption"),
						tPair(l, "左轴日行驶里程，右轴按里程加权的百公里电耗", "Daily distance (left) and distance-weighted kWh/100km (right)"),
						grid(0, 5, 24, 8),
						fmt.Sprintf(`SELECT date_trunc('day', started_at AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai' AS time, ROUND(COALESCE(SUM(distance_km), 0)::numeric, 1) AS "%s", ROUND((%s)::numeric, 1) AS "%s" FROM analytics.v_drives WHERE %s AND $__timeFilter(started_at) GROUP BY 1 ORDER BY 1;`,
							tPair(l, "日里程(km)", "Distance (km)"), weightedConsExpr, tPair(l, "日均电耗", "Avg kWh/100km"), vc),
						" km",
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "日里程(km)", "Distance (km)"), "blue"),
							overrideSeriesLineRightColored(tPair(l, "日均电耗", "Avg kWh/100km"), " kWh/100km", "orange", fptr(0), nil),
						}, "bars", []string{"sum", "mean", "max"}),

					makeRowPanel(202, tPair(l, "出行规律与排行", "Patterns & Top Drives"), 13),
					makeDualAxisTrendPanel(8, tPair(l, "出行时段分布 (0–23h)", "Drives by Hour (0-23h)"),
						tPair(l, "24 小时连续曲线：左轴里程（km），右轴行程次数", "24h continuous curve: distance (left) & trip count (right)"),
						grid(0, 14, 12, 8),
						fmt.Sprintf(`WITH hrs AS (SELECT generate_series(0, 23) AS hour_num), agg AS (SELECT hour_num, ROUND(COALESCE(SUM(distance_km), 0)::numeric, 1) AS dist_km, COUNT(*) AS trips FROM analytics.v_drive_time_stats WHERE %s AND $__timeFilter(started_at) GROUP BY hour_num) SELECT hrs.hour_num AS "%s", COALESCE(agg.dist_km, 0) AS "%s", COALESCE(agg.trips, 0) AS "%s" FROM hrs LEFT JOIN agg ON agg.hour_num = hrs.hour_num ORDER BY hrs.hour_num;`,
							vc, tPair(l, "时段", "Hour"), tPair(l, "里程(km)", "Distance (km)"), tPair(l, "行程次数", "Trips")),
						tPair(l, "时段", "Hour"), tPair(l, " 时", "h"),
						" km", tPair(l, "里程 (km)", "Distance (km)"),
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "里程(km)", "Distance (km)"), "blue"),
							overrideTrendRightLine(tPair(l, "行程次数", "Trips"), "short", tPair(l, "次数", "Trips"), "orange", fptr(0), nil),
						}),

					makeDualAxisBarChartPanel(9, tPair(l, "每周里程与电耗", "Drives by Weekday"),
						tPair(l, "按周一至周日汇总里程与里程加权电耗", "Mon-Sun total distance and distance-weighted kWh/100km"),
						grid(12, 14, 12, 8),
						fmt.Sprintf(`WITH dows AS (SELECT generate_series(1, 7) AS dow_num), agg AS (SELECT dow_num, ROUND(COALESCE(SUM(distance_km), 0)::numeric, 1) AS dist_km, ROUND((%s)::numeric, 1) AS avg_cons FROM analytics.v_drive_time_stats WHERE %s AND $__timeFilter(started_at) GROUP BY dow_num) SELECT CASE dows.dow_num WHEN 1 THEN '%s' WHEN 2 THEN '%s' WHEN 3 THEN '%s' WHEN 4 THEN '%s' WHEN 5 THEN '%s' WHEN 6 THEN '%s' ELSE '%s' END AS "%s", COALESCE(agg.dist_km, 0) AS "%s", agg.avg_cons AS "%s" FROM dows LEFT JOIN agg ON agg.dow_num = dows.dow_num ORDER BY dows.dow_num;`,
							weightedConsExpr, vc,
							tPair(l, "周一", "Mon"), tPair(l, "周二", "Tue"), tPair(l, "周三", "Wed"),
							tPair(l, "周四", "Thu"), tPair(l, "周五", "Fri"), tPair(l, "周六", "Sat"), tPair(l, "周日", "Sun"),
							tPair(l, "星期", "Day"), tPair(l, "里程(km)", "Distance (km)"), tPair(l, "电耗", "kWh/100km")),
						" km", tPair(l, "里程 (km)", "Distance (km)"),
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "里程(km)", "Distance (km)"), "blue"),
							overrideBarAxisRight(tPair(l, "电耗", "kWh/100km"), " kWh/100km", tPair(l, "电耗", "kWh/100km"), "orange", fptr(0), nil),
						}),

					makeTablePanel(10, tPair(l, "单程里程 Top 10 排行榜", "Top 10 Longest Drives"),
						tPair(l, "点击 ID 跳转至对应轨迹与能耗详情", "Click ID to open route & energy breakdown"),
						grid(0, 22, 24, 7),
						fmt.Sprintf(`SELECT id AS "ID", started_at AS "%s", distance_km AS "%s", %s AS "%s", avg_consumption AS "%s", COALESCE(NULLIF(start_geofence, ''), NULLIF(start_address, ''), NULLIF(start_district, ''), NULLIF(start_city, ''), '-') AS "%s", COALESCE(NULLIF(end_geofence, ''), NULLIF(end_address, ''), NULLIF(end_district, ''), NULLIF(end_city, ''), '-') AS "%s", FLOOR(EXTRACT(EPOCH FROM (started_at - interval '2 minutes')) * 1000)::bigint AS start_ms, CEIL(EXTRACT(EPOCH FROM (COALESCE(ended_at, started_at + GREATEST(COALESCE(duration_sec, 300), 300) * interval '1 second') + interval '2 minutes')) * 1000)::bigint AS end_ms FROM analytics.v_drives WHERE %s AND $__timeFilter(started_at) AND distance_km IS NOT NULL ORDER BY distance_km DESC LIMIT 10;`,
							tPair(l, "开始时间", "Started At"), tPair(l, "里程(km)", "Distance (km)"),
							formatDurationSQL("duration_sec"), durCol, consCol,
							tPair(l, "起点", "Start"), tPair(l, "终点", "End"), vc),
						[]map[string]interface{}{
							overrideDataLink("ID", tPair(l, "查看行程详情", "Open Trip Detail"), drillURL),
							overrideWidth("ID", 64),
							overrideUnit(tPair(l, "里程(km)", "Distance (km)"), " km"),
							overrideColorThresholds(consCol, effThresholds, "color-text"),
							overrideHidden("start_ms"),
							overrideHidden("end_ms"),
						}),

					makeRowPanel(203, tPair(l, "最近行程明细", "Recent Drives Log"), 29),
					makeTablePanel(7, tPair(l, "最近行程（点击 ID 查看轨迹详情）", "Recent Drives (Click ID for Route Detail)"),
						tPair(l, "点击最左侧 ID 可跳转至行程详情", "Click ID to open route detail"),
						grid(0, 30, 24, 11),
						fmt.Sprintf(`SELECT id AS "ID", started_at AS "%s", ended_at AS "%s", %s AS "%s", distance_km AS "%s", energy_used_kwh AS "%s", avg_consumption AS "%s", avg_speed_kmh AS "%s", max_speed_kmh AS "%s", assisted_drive_km AS "%s", COALESCE(NULLIF(start_geofence, ''), NULLIF(start_address, ''), NULLIF(start_district, ''), NULLIF(start_city, ''), '-') AS "%s", COALESCE(NULLIF(end_geofence, ''), NULLIF(end_address, ''), NULLIF(end_district, ''), NULLIF(end_city, ''), '-') AS "%s", %s AS "%s", FLOOR(EXTRACT(EPOCH FROM (started_at - interval '2 minutes')) * 1000)::bigint AS start_ms, CEIL(EXTRACT(EPOCH FROM (COALESCE(ended_at, started_at + GREATEST(COALESCE(duration_sec, 300), 300) * interval '1 second') + interval '2 minutes')) * 1000)::bigint AS end_ms FROM analytics.v_drives WHERE %s AND $__timeFilter(started_at) ORDER BY started_at DESC LIMIT 100;`,
							tPair(l, "开始时间", "Started At"), tPair(l, "结束时间", "Ended At"),
							formatDurationSQL("duration_sec"), durCol,
							tPair(l, "里程(km)", "Distance (km)"), tPair(l, "耗电(kWh)", "Energy (kWh)"),
							consCol, tPair(l, "均速(km/h)", "Avg Speed"),
							tPair(l, "极速(km/h)", "Max Speed"), tPair(l, "智驾(km)", "AD (km)"),
							tPair(l, "起点", "Start"), tPair(l, "终点", "End"),
							qualitySQL("quality", l), tPair(l, "数据质量", "Quality"), vc),
						[]map[string]interface{}{
							overrideDataLink("ID", tPair(l, "查看行程详情", "Open Trip Detail"), drillURL),
							overrideWidth("ID", 64),
							overrideWidth(tPair(l, "开始时间", "Started At"), 155),
							overrideWidth(tPair(l, "结束时间", "Ended At"), 155),
							overrideUnit(tPair(l, "里程(km)", "Distance (km)"), " km"),
							overrideUnit(tPair(l, "耗电(kWh)", "Energy (kWh)"), " kWh"),
							overrideColorThresholds(consCol, effThresholds, "color-text"),
							overrideHidden("start_ms"),
							overrideHidden("end_ms"),
						}),
				}
			},
		},

		// 03 · Trip Detail
		{
			Slug:  "03-trip-detail",
			Tags:  []string{"drives", "trip"},
			Title: locText{ZH: "03 · 行程详情", EN: "03 · Trip Detail"},
			Time:  [2]string{"now-30d", "now"},
			Ref:   "5m",
			Vars:  []string{"vehicle", "trip"},
			Guide: locText{
				ZH: "**行程详情**：可在左上角下拉框切换任意行程（或从 `02 · 行程记录` 点击 ID 进入）。使用免 Key **OpenStreetMap** 绘制路线与轨迹点，下方展示本次行程的**能耗构成（驱动 / 温控 / 设备 / 其他）**与**五维驾驶评分（安全 / 节能 / 舒适 / 智能 / 文明）**。若旧行程暂缺构成数据，请在管理台点击「完整回补」。",
				EN: "**Trip Detail**: Pick any trip from the dropdown (or click an ID in `02 · Drives`). Renders route on key-free **OpenStreetMap**, alongside **energy breakdown (Drive / HVAC / Device / Other)** and **5-axis driving scores**. Run a full backfill in Admin UI if older trips lack breakdown data.",
			},
			Panels: func(l lang, _, _ string) []map[string]interface{} {
				durCol := tPair(l, "时长", "Duration")
				spdCol := tPair(l, "车速(km/h)", "Speed (km/h)")
				socCol := tPair(l, "电量(%)", "SOC (%)")
				idleCol := tPair(l, "驻车/怠速(kWh)", "Idle (kWh)")
				drivePctCol := tPair(l, "驱动(%)", "Drive (%)")
				hvacPctCol := tPair(l, "温控(%)", "HVAC (%)")
				tc := tripCond("id")
				tpc := tripCond("trip_id")
				return []map[string]interface{}{
					makeStatPanel(2, l, tPair(l, "本次里程", "Distance"), "", grid(0, 0, 6, 4),
						fmt.Sprintf(`SELECT distance_km FROM analytics.v_drives WHERE %s;`, tc), " km", nil, nil, nil, "value"),
					makeStringStatPanel(3, tPair(l, "行驶时长", "Duration"), "", grid(6, 0, 6, 4),
						fmt.Sprintf(`SELECT %s AS "Duration" FROM analytics.v_drives WHERE %s;`, formatDurationSQL("duration_sec"), tc)),
					makeStatPanel(4, l, tPair(l, "百公里电耗", "Avg Consumption"), "", grid(12, 0, 6, 4),
						fmt.Sprintf(`SELECT avg_consumption FROM analytics.v_drives WHERE %s;`, tc), " kWh/100km", effThresholds, nil, nil, "value"),
					makeStatPanel(5, l, tPair(l, "均速 / 极速", "Avg / Max Speed"), "", grid(18, 0, 6, 4),
						fmt.Sprintf(`SELECT avg_speed_kmh AS "%s", max_speed_kmh AS "%s" FROM analytics.v_drives WHERE %s;`, tPair(l, "均速", "Avg"), tPair(l, "极速", "Max"), tc), "velocitykmh", nil, nil, nil, "value"),

					makeRowPanel(301, tPair(l, "轨迹、能耗构成与驾驶评分", "Route, Energy Breakdown & Driving Scores"), 4),
					makeGeomapPanel(7, tPair(l, "行驶轨迹", "Route"),
						"",
						grid(0, 5, 12, 12),
						fmt.Sprintf(`SELECT observed_at AS "%s", wgs84_lat AS latitude, wgs84_lon AS longitude, speed_kmh AS "%s", soc_percent AS "%s" FROM analytics.v_drive_positions WHERE %s AND wgs84_lat IS NOT NULL AND wgs84_lon IS NOT NULL ORDER BY observed_at;`,
							tPair(l, "时间", "Time"), spdCol, socCol, tpc),
						[]map[string]interface{}{
							routeLayer(tPair(l, "行驶轨迹", "GPS Route"), "blue", 4),
							subtleMarkerLayer(tPair(l, "轨迹点", "Track Points"), "blue", 3, 0.45),
						}),

					makeWidePieChartPanel(9, tPair(l, "能耗构成", "Energy Breakdown"),
						"",
						grid(12, 5, 12, 6),
						fmt.Sprintf(`SELECT NULLIF(COALESCE(driving_energy_pct, 0), 0) AS "%s", NULLIF(COALESCE(temp_ctrl_energy_pct, 0), 0) AS "%s", NULLIF(COALESCE(device_energy_pct, 0), 0) AS "%s", NULLIF(COALESCE(other_energy_pct, 0), 0) AS "%s" FROM analytics.v_drives WHERE %s;`,
							tPair(l, "驱动", "Drive"),
							tPair(l, "温控", "HVAC"),
							tPair(l, "设备", "Device"),
							tPair(l, "其他", "Other"),
							tc),
						"percent",
						[]string{"percent"},
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "驱动", "Drive"), "blue"),
							overrideSeriesColor(tPair(l, "温控", "HVAC"), "orange"),
							overrideSeriesColor(tPair(l, "设备", "Device"), "purple"),
							overrideSeriesColor(tPair(l, "其他", "Other"), "green"),
						}),

					makeBarGaugePanel(10, tPair(l, "驾驶评分", "Driving Scores"),
						"",
						grid(12, 11, 12, 6),
						fmt.Sprintf(`SELECT elem->>'item' AS metric, (elem->>'score')::double precision AS value FROM analytics.v_drives, LATERAL jsonb_array_elements(COALESCE(driving_scores, '[]'::jsonb)) AS elem WHERE %s AND jsonb_typeof(driving_scores) = 'array';`, tc),
						"", scoreThresholds, fptr(0), fptr(100), "gradient"),

					makeRowPanel(302, tPair(l, "行程摘要与实时曲线", "Trip Summary & Live Curves"), 17),
					makeTablePanel(6, tPair(l, "行程摘要", "Trip Summary"),
						tPair(l, "当前所选行程的关键统计指标与能耗占比", "Key summary metrics and energy share for selected trip"),
						grid(0, 18, 24, 4),
						fmt.Sprintf(`SELECT id AS "ID", display_name AS "%s", started_at AS "%s", ended_at AS "%s", %s AS "%s", distance_km AS "%s", energy_used_kwh AS "%s", idle_energy_kwh AS "%s", avg_consumption AS "%s", driving_energy_pct AS "%s", temp_ctrl_energy_pct AS "%s", assisted_drive_km AS "%s", start_soc AS "%s", end_soc AS "%s", %s AS "%s" FROM analytics.v_drives WHERE %s;`,
							tPair(l, "车辆", "Vehicle"), tPair(l, "开始时间", "Started At"), tPair(l, "结束时间", "Ended At"),
							formatDurationSQL("duration_sec"), durCol,
							tPair(l, "里程(km)", "Distance (km)"), tPair(l, "耗电(kWh)", "Energy (kWh)"), idleCol,
							tPair(l, "电耗(kWh/100km)", "kWh/100km"), drivePctCol, hvacPctCol, tPair(l, "智驾(km)", "AD (km)"),
							tPair(l, "出发SOC(%)", "Start SOC"), tPair(l, "到达SOC(%)", "End SOC"),
							qualitySQL("quality", l), tPair(l, "质量", "Quality"), tc),
						[]map[string]interface{}{
							overrideWidth("ID", 64),
							overrideWidth(tPair(l, "开始时间", "Started At"), 160),
							overrideWidth(tPair(l, "结束时间", "Ended At"), 160),
							overrideUnit(tPair(l, "里程(km)", "Distance (km)"), " km"),
							overrideUnit(tPair(l, "耗电(kWh)", "Energy (kWh)"), " kWh"),
							overrideUnit(idleCol, " kWh"),
							overrideUnit(drivePctCol, "percent"),
							overrideUnit(hvacPctCol, "percent"),
						}),

					makeDetailCurveTrendPanel(8, tPair(l, "车速与电量", "Speed & SOC"),
						tPair(l, "以本次行程起点为 0 分展开实时曲线，切换下拉框自动适配时间轴", "Plots elapsed minutes from trip start so the curve always fills the chart"),
						grid(0, 22, 24, 9),
						fmt.Sprintf(`SELECT (EXTRACT(EPOCH FROM (observed_at - MIN(observed_at) OVER ())) / 60.0)::double precision AS "%s", speed_kmh AS "%s", soc_percent AS "%s" FROM analytics.v_drive_telemetry WHERE %s ORDER BY observed_at;`,
							tPair(l, "耗时", "Elapsed"), spdCol, socCol, tpc),
						tPair(l, "耗时", "Elapsed"), tPair(l, " 分", " min"),
						"velocitykmh", spdCol,
						[]map[string]interface{}{
							overrideSeriesColor(spdCol, "blue"),
							overrideTrendRightLine(socCol, "percent", socCol, "orange", fptr(0), fptr(100)),
						}, []string{"min", "mean", "max"}),
				}
			},
		},

		// 04 · Charging
		{
			Slug:  "04-charging",
			Tags:  []string{"charging"},
			Title: locText{ZH: "04 · 充电与费用", EN: "04 · Charging"},
			Time:  [2]string{"now-30d", "now"},
			Ref:   "5m",
			Vars:  []string{"vehicle"},
			Guide: locText{
				ZH: "**充电与费用**：按日统计充电量，并按**充电桩 / 地理围栏 / 超充站来源**拆解占比（家充桩电表与官方订单自动对账）。**点击表格任意「ID」可进入 `05 · 充电详情` 查看账单明细与实时曲线。**",
				EN: "**Charging**: Daily charging energy and breakdown by **charger / geofence / station origin** (auto-reconciled with wallbox meter and public orders). **Click any `ID` below for `05 · Charging Detail`.**",
			},
			Panels: func(l lang, uidPrefix, _ string) []map[string]interface{} {
				vc := vehicleCond("vehicle_id")
				durCol := tPair(l, "时长", "Duration")
				drillURL := fmt.Sprintf("/d/%s05-charging-detail?var-vehicle_id=${vehicle_id}&var-session_id=${__value.raw}&from=${__data.fields.start_ms}&to=${__data.fields.end_ms}", uidPrefix)
				return []map[string]interface{}{
					makeStatPanel(2, l, tPair(l, "充电次数", "Charging Sessions"), "", grid(0, 0, 6, 4),
						fmt.Sprintf(`SELECT COUNT(*) AS "Sessions" FROM analytics.v_charges WHERE %s AND $__timeFilter(started_at);`, vc), "", nil, nil, nil, "value"),
					makeStatPanel(3, l, tPair(l, "有效充入电量", "Effective Energy"), tPair(l, "优先采用电表或账单电量", "Prefers wallbox meter / bill energy"), grid(6, 0, 6, 4),
						fmt.Sprintf(`SELECT ROUND(COALESCE(SUM(effective_energy_kwh), 0)::numeric, 2) AS "kWh" FROM analytics.v_charges WHERE %s AND $__timeFilter(started_at);`, vc), " kWh", nil, nil, nil, "value"),
					makeStatPanel(4, l, tPair(l, "累计充电费用", "Total Cost (CNY)"), tPair(l, "实付优先，其次分时电价积分估算", "Manual paid overrides TOU estimate"), grid(12, 0, 6, 4),
						fmt.Sprintf(`SELECT ROUND(COALESCE(SUM(effective_cost), 0)::numeric, 2) AS "CNY" FROM analytics.v_charges WHERE %s AND $__timeFilter(started_at);`, vc), "prefix:¥", nil, nil, nil, "value"),
					makeStatPanel(5, l, tPair(l, "平均度电成本", "Avg Unit Cost"), tPair(l, "总费用 / 总有效电量（配置围栏电价或补录实付后自动计算）", "Total cost divided by energy"), grid(18, 0, 6, 4),
						fmt.Sprintf(`SELECT CASE WHEN SUM(effective_energy_kwh) > 0 THEN ROUND((SUM(effective_cost) / SUM(effective_energy_kwh))::numeric, 3) ELSE NULL END AS "Avg" FROM analytics.v_charges WHERE %s AND $__timeFilter(started_at) AND effective_cost IS NOT NULL;`, vc), " ¥/kWh", nil, nil, nil, "value"),

					makeRowPanel(401, tPair(l, "充电趋势、来源与时段分布", "Charging Trend, Origin & Time Distribution"), 4),
					makeTimeseriesPanel(6, tPair(l, "每日充电量与费用", "Daily Energy & Cost"),
						"",
						grid(0, 5, 14, 8),
						fmt.Sprintf(`SELECT date_trunc('day', started_at AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai' AS time, ROUND(COALESCE(SUM(effective_energy_kwh), 0)::numeric, 2) AS "%s", ROUND(SUM(effective_cost) FILTER (WHERE effective_cost IS NOT NULL)::numeric, 2) AS "%s" FROM analytics.v_charges WHERE %s AND $__timeFilter(started_at) GROUP BY 1 ORDER BY 1;`,
							tPair(l, "日充电量(kWh)", "Energy (kWh)"), tPair(l, "日费用(¥)", "Cost (CNY)"), vc),
						" kWh",
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "日充电量(kWh)", "Energy (kWh)"), "green"),
							overrideSeriesLineRightColored(tPair(l, "日费用(¥)", "Cost (CNY)"), "prefix:¥", "orange", fptr(0), nil),
						}, "bars", []string{"sum", "mean", "max"}),

					makePieChartPanel(7, tPair(l, "充电来源分布 (按桩/地点 · kWh)", "Charging Origin Share (kWh)"),
						tPair(l, "优先按地理围栏与充电桩/超充站名归类，未关联时显示充电类型", "Grouped by geofence, wallbox name, supercharger station, or charge type"),
						grid(14, 5, 10, 8),
						fmt.Sprintf(`SELECT %s AS metric, ROUND(COALESCE(SUM(effective_energy_kwh), 0)::numeric, 2) AS value FROM analytics.v_charges WHERE %s AND $__timeFilter(started_at) GROUP BY 1 ORDER BY 2 DESC;`,
							chargeOriginSQL(l), vc),
						" kWh"),

					makeDualAxisTrendPanel(9, tPair(l, "充电启动时段 (0–23h)", "Charging Start Hour (0-23h)"),
						tPair(l, "24 小时连续曲线：左轴充电量（kWh），右轴充电次数", "24h continuous curve: energy (left) & sessions (right)"),
						grid(0, 13, 14, 8),
						fmt.Sprintf(`WITH hrs AS (SELECT generate_series(0, 23) AS hour_num), agg AS (SELECT hour_num, ROUND(COALESCE(SUM(effective_energy_kwh), 0)::numeric, 1) AS kwh, COUNT(*) AS cnt FROM analytics.v_charge_time_stats WHERE %s AND $__timeFilter(started_at) GROUP BY hour_num) SELECT hrs.hour_num AS "%s", COALESCE(agg.kwh, 0) AS "%s", COALESCE(agg.cnt, 0) AS "%s" FROM hrs LEFT JOIN agg ON agg.hour_num = hrs.hour_num ORDER BY hrs.hour_num;`,
							vc, tPair(l, "时段", "Hour"), tPair(l, "电量(kWh)", "Energy (kWh)"), tPair(l, "次数", "Sessions")),
						tPair(l, "时段", "Hour"), tPair(l, " 时", "h"),
						" kWh", tPair(l, "电量 (kWh)", "Energy (kWh)"),
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "电量(kWh)", "Energy (kWh)"), "green"),
							overrideTrendRightLine(tPair(l, "次数", "Sessions"), "short", tPair(l, "次数", "Sessions"), "orange", fptr(0), nil),
						}),

					makeTablePanel(10, tPair(l, "单次充电量 Top 10", "Top 10 Charges by Energy"),
						tPair(l, "按有效充入电量降序排行，点击 ID 查看详情", "Largest sessions by effective energy"),
						grid(14, 13, 10, 8),
						fmt.Sprintf(`SELECT id AS "ID", started_at AS "%s", effective_energy_kwh AS "%s", effective_cost AS "%s", COALESCE(NULLIF(geofence_name, ''), NULLIF(location_name, ''), '-') AS "%s", FLOOR(EXTRACT(EPOCH FROM (started_at - interval '2 minutes')) * 1000)::bigint AS start_ms, CEIL(EXTRACT(EPOCH FROM (COALESCE(ended_at, started_at + GREATEST(COALESCE(duration_sec, 300), 300) * interval '1 second') + interval '2 minutes')) * 1000)::bigint AS end_ms FROM analytics.v_charges WHERE %s AND $__timeFilter(started_at) AND effective_energy_kwh IS NOT NULL ORDER BY effective_energy_kwh DESC LIMIT 10;`,
							tPair(l, "时间", "Started At"), tPair(l, "电量(kWh)", "Energy (kWh)"), tPair(l, "费用(¥)", "Cost (CNY)"), tPair(l, "地点", "Place"), vc),
						[]map[string]interface{}{
							overrideDataLink("ID", tPair(l, "查看充电详情", "Open Charging Detail"), drillURL),
							overrideWidth("ID", 58),
							overrideUnit(tPair(l, "电量(kWh)", "Energy (kWh)"), " kWh"),
							overrideUnit(tPair(l, "费用(¥)", "Cost (CNY)"), "prefix:¥"),
							overrideHidden("start_ms"),
							overrideHidden("end_ms"),
						}),

					makeRowPanel(402, tPair(l, "充电明细", "Charging Sessions Log"), 21),
					makeTablePanel(8, tPair(l, "充电记录（点击 ID 查看明细与曲线）", "Charging Sessions (Click ID for Detail)"),
						tPair(l, "点击最左侧 ID 跳转至详情页查看关联桩记录、超充账单与曲线", "Click ID to open detail view"),
						grid(0, 22, 24, 10),
						fmt.Sprintf(`SELECT id AS "ID", started_at AS "%s", ended_at AS "%s", %s AS "%s", COALESCE(NULLIF(charge_type, ''), '-') AS "%s", effective_energy_kwh AS "%s", energy_input_kwh AS "%s", charge_loss_pct AS "%s", effective_cost AS "%s", COALESCE(NULLIF(location_name, ''), NULLIF(geofence_name, ''), '-') AS "%s", COALESCE(NULLIF(geofence_name, ''), '-') AS "%s", %s AS "%s", FLOOR(EXTRACT(EPOCH FROM (started_at - interval '2 minutes')) * 1000)::bigint AS start_ms, CEIL(EXTRACT(EPOCH FROM (COALESCE(ended_at, started_at + GREATEST(COALESCE(duration_sec, 300), 300) * interval '1 second') + interval '2 minutes')) * 1000)::bigint AS end_ms FROM analytics.v_charges WHERE %s AND $__timeFilter(started_at) ORDER BY started_at DESC LIMIT 100;`,
							tPair(l, "开始时间", "Started At"), tPair(l, "结束时间", "Ended At"),
							formatDurationSQL("duration_sec"), durCol,
							tPair(l, "类型", "Type"),
							tPair(l, "有效电量(kWh)", "Energy (kWh)"),
							tPair(l, "输入电量(kWh)", "Input (kWh)"),
							tPair(l, "损耗(%)", "Loss (%)"),
							tPair(l, "费用(¥)", "Cost (CNY)"),
							tPair(l, "充电桩/地点", "Charger/Station"),
							tPair(l, "地理围栏", "Geofence"),
							energySourceSQL("energy_source_priority", l), tPair(l, "对账依据", "Data Source"), vc),
						[]map[string]interface{}{
							overrideDataLink("ID", tPair(l, "查看充电详情", "Open Charging Detail"), drillURL),
							overrideWidth("ID", 64),
							overrideWidth(tPair(l, "开始时间", "Started At"), 155),
							overrideWidth(tPair(l, "结束时间", "Ended At"), 155),
							overrideUnit(tPair(l, "有效电量(kWh)", "Energy (kWh)"), " kWh"),
							overrideUnit(tPair(l, "输入电量(kWh)", "Input (kWh)"), " kWh"),
							overrideUnit(tPair(l, "损耗(%)", "Loss (%)"), "percent"),
							overrideUnit(tPair(l, "费用(¥)", "Cost (CNY)"), "prefix:¥"),
							overrideHidden("start_ms"),
							overrideHidden("end_ms"),
						}),
				}
			},
		},

		// 05 · Charging Detail
		{
			Slug:  "05-charging-detail",
			Tags:  []string{"charging"},
			Title: locText{ZH: "05 · 充电详情", EN: "05 · Charging Detail"},
			Time:  [2]string{"now-30d", "now"},
			Ref:   "5m",
			Vars:  []string{"vehicle", "session"},
			Guide: locText{
				ZH: "**充电详情**：可在左上角切换任意充电记录（或从 `04 · 充电与费用` 点击 ID 进入）。下方展示汇总、**对账家充桩电表与公共超充账单明细**，以及实时采样曲线（历史回补记录无秒级功率曲线属正常现象）。",
				EN: "**Charging Detail**: Select any session above. Shows summary, **reconciled wallbox & public order details**, and live sample curves (historical cloud backfills do not include second-level power curves).",
			},
			Panels: func(l lang, _, _ string) []map[string]interface{} {
				durCol := tPair(l, "时长", "Duration")
				pwrCol := tPair(l, "充电功率(kW)", "Power (kW)")
				socCol := tPair(l, "电量(%)", "SOC (%)")
				voltCol := tPair(l, "电压(V)", "Voltage (V)")
				currCol := tPair(l, "电流(A)", "Current (A)")
				sc := sessionCond("id")
				ssc := sessionCond("session_id")
				rc := sessionCond("reconciled_charge_id")
				return []map[string]interface{}{
					makeStatPanel(2, l, tPair(l, "充入电量", "Effective Energy"), "", grid(0, 0, 6, 4),
						fmt.Sprintf(`SELECT effective_energy_kwh FROM analytics.v_charges WHERE %s;`, sc), " kWh", nil, nil, nil, "value"),
					makeStatPanel(3, l, tPair(l, "本次费用", "Session Cost"), "", grid(6, 0, 6, 4),
						fmt.Sprintf(`SELECT effective_cost FROM analytics.v_charges WHERE %s;`, sc), "prefix:¥", nil, nil, nil, "value"),
					makeStringStatPanel(4, tPair(l, "充电时长", "Duration"), "", grid(12, 0, 6, 4),
						fmt.Sprintf(`SELECT %s AS "Duration" FROM analytics.v_charges WHERE %s;`, formatDurationSQL("duration_sec"), sc)),
					makeStatPanel(5, l, tPair(l, "充电损耗", "Energy Loss"), tPair(l, "(输入电量 - 充入电池电量) / 输入电量", "(Input - Added) / Input"), grid(18, 0, 6, 4),
						fmt.Sprintf(`SELECT charge_loss_pct FROM analytics.v_charges WHERE %s;`, sc), "percent", nil, nil, nil, "value"),

					makeTablePanel(6, tPair(l, "充电汇总与峰谷电费拆解", "Session Summary & TOU Breakdown"),
						tPair(l, "有效电量、类型、起止电量、输入/电表电量、损耗、费用与峰谷明细", "Effective energy, type, start/end SOC, input/meter energy, loss %, cost, and TOU breakdown"),
						grid(0, 4, 24, 5),
						fmt.Sprintf(`SELECT id AS "ID", started_at AS "%s", ended_at AS "%s", %s AS "%s", COALESCE(NULLIF(charge_type, ''), '-') AS "%s", start_soc AS "%s", end_soc AS "%s", effective_energy_kwh AS "%s", energy_input_kwh AS "%s", energy_meter_kwh AS "%s", charge_loss_pct AS "%s", %s AS "%s", effective_cost AS "%s", COALESCE(NULLIF(location_name, ''), '-') AS "%s", COALESCE(NULLIF(geofence_name, ''), '-') AS "%s", COALESCE(cost_breakdown::text, '-') AS "%s" FROM analytics.v_charges WHERE %s;`,
							tPair(l, "开始时间", "Started At"), tPair(l, "结束时间", "Ended At"),
							formatDurationSQL("duration_sec"), durCol,
							tPair(l, "类型", "Type"),
							tPair(l, "起始SOC(%)", "Start SOC"), tPair(l, "结束SOC(%)", "End SOC"),
							tPair(l, "有效电量(kWh)", "Effective (kWh)"),
							tPair(l, "输入电量(kWh)", "Input (kWh)"),
							tPair(l, "电表电量(kWh)", "Meter (kWh)"),
							tPair(l, "损耗(%)", "Loss (%)"),
							energySourceSQL("energy_source_priority", l), tPair(l, "对账依据", "Source"),
							tPair(l, "费用(¥)", "Cost (CNY)"),
							tPair(l, "充电桩/地点", "Charger/Station"), tPair(l, "围栏", "Geofence"),
							tPair(l, "峰谷电费明细", "TOU Breakdown"), sc),
						[]map[string]interface{}{
							overrideWidth("ID", 64),
							overrideWidth(tPair(l, "开始时间", "Started At"), 160),
							overrideWidth(tPair(l, "结束时间", "Ended At"), 160),
							overrideUnit(tPair(l, "有效电量(kWh)", "Effective (kWh)"), " kWh"),
							overrideUnit(tPair(l, "输入电量(kWh)", "Input (kWh)"), " kWh"),
							overrideUnit(tPair(l, "电表电量(kWh)", "Meter (kWh)"), " kWh"),
							overrideUnit(tPair(l, "损耗(%)", "Loss (%)"), "percent"),
							overrideUnit(tPair(l, "费用(¥)", "Cost (CNY)"), "prefix:¥"),
						}),

					makeTablePanel(7, tPair(l, "关联家充桩电表记录", "Reconciled Home Wallbox Sessions"),
						tPair(l, "若本场充电已与小米家充桩对账，显示电表实测明细", "Home wallbox metered records matched to this session"),
						grid(0, 9, 12, 6),
						fmt.Sprintf(`SELECT charger_name AS "%s", plug_start_at AS "%s", plug_end_at AS "%s", active_minutes AS "%s", meter_energy_kwh AS "%s", COALESCE(NULLIF(error_code, ''), '-') AS "%s" FROM analytics.v_home_charger_sessions WHERE %s ORDER BY plug_start_at DESC;`,
							tPair(l, "充电桩", "Charger"), tPair(l, "插枪时间", "Plug In"), tPair(l, "拔枪时间", "Plug Out"),
							tPair(l, "有效时长(分)", "Active (min)"), tPair(l, "电表电量(kWh)", "Meter (kWh)"),
							tPair(l, "错误码", "Error"), rc),
						[]map[string]interface{}{overrideUnit(tPair(l, "电表电量(kWh)", "Meter (kWh)"), " kWh")}),

					makeTablePanel(8, tPair(l, "关联公共超充订单", "Reconciled Public Charge Orders"),
						tPair(l, "若本场充电已与公共超充订单对账，显示站点与实付明细", "Completed public supercharging orders matched to this session"),
						grid(12, 9, 12, 6),
						fmt.Sprintf(`SELECT station_name AS "%s", created_at AS "%s", energy_kwh AS "%s", fee_rmb AS "%s", points_count AS "%s", card_deduct_rmb AS "%s" FROM analytics.v_public_charge_orders WHERE %s ORDER BY created_at DESC;`,
							tPair(l, "充电站", "Station"), tPair(l, "账单时间", "Order Time"),
							tPair(l, "电量(kWh)", "Energy (kWh)"), tPair(l, "实付(¥)", "Fee (CNY)"),
							tPair(l, "积分抵扣", "Points"), tPair(l, "储值卡抵扣(¥)", "Card (CNY)"), rc),
						[]map[string]interface{}{
							overrideUnit(tPair(l, "电量(kWh)", "Energy (kWh)"), " kWh"),
							overrideUnit(tPair(l, "实付(¥)", "Fee (CNY)"), "prefix:¥"),
							overrideUnit(tPair(l, "储值卡抵扣(¥)", "Card (CNY)"), "prefix:¥"),
						}),

					makeDetailCurveTrendPanel(9, tPair(l, "充电功率与电量", "Power & SOC"),
						tPair(l, "以本次充电起点为 0 分展开实时曲线（仅实时采集的记录含采样点）", "Elapsed minutes from session start (live-polled sessions only)"),
						grid(0, 15, 12, 9),
						fmt.Sprintf(`SELECT (EXTRACT(EPOCH FROM (observed_at - MIN(observed_at) OVER ())) / 60.0)::double precision AS "%s", power_kw AS "%s", soc_percent AS "%s" FROM analytics.v_charge_samples WHERE %s ORDER BY observed_at;`,
							tPair(l, "耗时", "Elapsed"), pwrCol, socCol, ssc),
						tPair(l, "耗时", "Elapsed"), tPair(l, " 分", " min"),
						"kwatt", pwrCol,
						[]map[string]interface{}{
							overrideSeriesColor(pwrCol, "green"),
							overrideTrendRightLine(socCol, "percent", socCol, "orange", fptr(0), fptr(100)),
						}, []string{"mean", "max", "lastNotNull"}),

					makeDetailCurveTrendPanel(10, tPair(l, "电压与电流", "Voltage & Current"),
						tPair(l, "以本次充电起点为 0 分展开实时曲线（仅实时采集的记录含采样点）", "Elapsed minutes from session start (live-polled sessions only)"),
						grid(12, 15, 12, 9),
						fmt.Sprintf(`SELECT (EXTRACT(EPOCH FROM (observed_at - MIN(observed_at) OVER ())) / 60.0)::double precision AS "%s", voltage_v AS "%s", current_a AS "%s" FROM analytics.v_charge_samples WHERE %s ORDER BY observed_at;`,
							tPair(l, "耗时", "Elapsed"), voltCol, currCol, ssc),
						tPair(l, "耗时", "Elapsed"), tPair(l, " 分", " min"),
						"volt", voltCol,
						[]map[string]interface{}{
							overrideSeriesColor(voltCol, "blue"),
							overrideTrendRightLine(currCol, "amp", currCol, "orange", nil, nil),
						}, []string{"min", "mean", "max"}),
				}
			},
		},

		// 06 · Efficiency & AD
		{
			Slug:  "06-efficiency",
			Tags:  []string{"efficiency", "ad"},
			Title: locText{ZH: "06 · 能耗与智驾", EN: "06 · Efficiency & AD"},
			Time:  [2]string{"now-90d", "now"},
			Ref:   "10m",
			Vars:  []string{"vehicle"},
			Guide: locText{
				ZH: "**能耗与智驾**：展示**近 30 天每日智驾里程 vs 人驾里程与智驾占比**、月均百公里电耗、**月度能耗构成（驱动 / 温控 / 设备 / 其他）**以及 HNOA / CNOA / LCC / ACC 细分智驾占比。",
				EN: "**Efficiency & AD**: **30-day daily assisted vs manual driving & AD ratio**, monthly consumption, **monthly energy breakdown (Drive / HVAC / Device / Other)**, and HNOA / CNOA / LCC / ACC tier breakdown.",
			},
			Panels: func(l lang, _, _ string) []map[string]interface{} {
				vc := vehicleCond("vehicle_id")
				adCol := tPair(l, "智驾里程(km)", "AD (km)")
				humanCol := tPair(l, "人驾里程(km)", "Manual (km)")
				pctCol := tPair(l, "智驾占比(%)", "AD Ratio (%)")
				totDayCol := tPair(l, "总里程(km)", "Total (km)")
				weightedConsExpr := `COALESCE((SUM(energy_used_kwh) FILTER (WHERE distance_km > 0 AND energy_used_kwh > 0) / NULLIF(SUM(distance_km) FILTER (WHERE distance_km > 0 AND energy_used_kwh > 0), 0)) * 100.0, AVG(avg_consumption))`
				return []map[string]interface{}{
					makeRowPanel(601, tPair(l, "能耗分析", "Energy Consumption"), 0),
					makeTimeseriesPanel(5, tPair(l, "月均百公里电耗 (kWh/100km)", "Monthly Avg Consumption (kWh/100km)"),
						tPair(l, "按里程加权的月度百公里电耗", "Distance-weighted monthly kWh/100km"),
						grid(0, 1, 12, 8),
						fmt.Sprintf(`SELECT month AS time, avg_kwh_per_100km AS "%s" FROM analytics.v_efficiency WHERE %s AND $__timeFilter(month) ORDER BY month;`,
							tPair(l, "百公里电耗", "kWh/100km"), vc), " kWh/100km", nil, "line", []string{"min", "mean", "max"}),

					func() map[string]interface{} {
						p := makeStackedBarChartPanel(10, tPair(l, "月度能耗构成（驱动 / 温控 / 设备 / 其他）", "Monthly Energy Breakdown (Drive / HVAC / Device / Other)"),
							tPair(l, "优先使用小米月度统计，缺失时按耗电加权汇总当月行程", "Official monthly stats when available, otherwise energy-weighted trip share"),
							grid(12, 1, 12, 8),
							fmt.Sprintf(`SELECT month_label AS "%s", ROUND(COALESCE(driving_energy_pct, 0)::numeric, 1) AS "%s", ROUND(COALESCE(temp_ctrl_energy_pct, 0)::numeric, 1) AS "%s", ROUND(COALESCE(device_energy_pct, 0)::numeric, 1) AS "%s", ROUND(COALESCE(other_energy_pct, 0)::numeric, 1) AS "%s" FROM analytics.v_efficiency WHERE %s AND $__timeFilter(month) AND (COALESCE(driving_energy_pct, 0) + COALESCE(temp_ctrl_energy_pct, 0) + COALESCE(device_energy_pct, 0) + COALESCE(other_energy_pct, 0)) > 0 ORDER BY month_label;`,
								tPair(l, "月份", "Month"),
								tPair(l, "驱动(%)", "Drive (%)"),
								tPair(l, "温控(%)", "HVAC (%)"),
								tPair(l, "设备(%)", "Device (%)"),
								tPair(l, "其他(%)", "Other (%)"),
								vc),
							"percent", fptr(100))
						fc := p["fieldConfig"].(map[string]interface{})
						fc["overrides"] = []map[string]interface{}{
							overrideSeriesColor(tPair(l, "驱动(%)", "Drive (%)"), "blue"),
							overrideSeriesColor(tPair(l, "温控(%)", "HVAC (%)"), "orange"),
							overrideSeriesColor(tPair(l, "设备(%)", "Device (%)"), "purple"),
							overrideSeriesColor(tPair(l, "其他(%)", "Other (%)"), "green"),
						}
						return p
					}(),

					makeDualAxisBarChartPanel(12, tPair(l, "均速区间 vs 百公里电耗", "Consumption by Speed Band"),
						tPair(l, "双坐标轴：左轴按里程加权电耗，右轴驱动能耗占比（%）", "Dual Y-axis: weighted kWh/100km (left) & drive share % (right)"),
						grid(0, 9, 12, 8),
						fmt.Sprintf(`SELECT speed_band AS "%s", ROUND((%s)::numeric, 1) AS "%s", ROUND(AVG(driving_energy_pct)::numeric, 1) AS "%s" FROM analytics.v_efficiency_correlation WHERE %s AND $__timeFilter(started_at) AND speed_band IS NOT NULL GROUP BY speed_band_order, speed_band ORDER BY speed_band_order;`,
							tPair(l, "均速区间", "Speed Band"), weightedConsExpr, tPair(l, "百公里电耗", "kWh/100km"), tPair(l, "驱动占比(%)", "Drive (%)"), vc),
						" kWh/100km", tPair(l, "电耗 (kWh/100km)", "kWh/100km"),
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "百公里电耗", "kWh/100km"), "blue"),
							overrideBarAxisRight(tPair(l, "驱动占比(%)", "Drive (%)"), "percent", tPair(l, "占比 (%)", "Share (%)"), "orange", fptr(0), fptr(100)),
						}),

					makeDualAxisBarChartPanel(13, tPair(l, "室外温度 vs 百公里电耗（实时采集行程）", "Consumption by Outside Temp (Live Polls)"),
						tPair(l, "双坐标轴：左轴按里程加权电耗，右轴温控能耗占比（%）", "Dual Y-axis: weighted kWh/100km (left) & HVAC share % (right)"),
						grid(12, 9, 12, 8),
						fmt.Sprintf(`SELECT temp_band AS "%s", ROUND((%s)::numeric, 1) AS "%s", ROUND(AVG(temp_ctrl_energy_pct)::numeric, 1) AS "%s" FROM analytics.v_efficiency_correlation WHERE %s AND $__timeFilter(started_at) AND temp_band IS NOT NULL GROUP BY temp_band_order, temp_band ORDER BY temp_band_order;`,
							tPair(l, "室外温度", "Outside Temp"), weightedConsExpr, tPair(l, "百公里电耗", "kWh/100km"), tPair(l, "温控占比(%)", "HVAC (%)"), vc),
						" kWh/100km", tPair(l, "电耗 (kWh/100km)", "kWh/100km"),
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "百公里电耗", "kWh/100km"), "blue"),
							overrideBarAxisRight(tPair(l, "温控占比(%)", "HVAC (%)"), "percent", tPair(l, "占比 (%)", "Share (%)"), "orange", fptr(0), fptr(100)),
						}),

					makeRowPanel(602, tPair(l, "智驾里程与等级统计", "Assisted Driving Statistics"), 17),
					makeStatPanel(2, l, tPair(l, "累计智驾里程", "Latest Total AD"), "", grid(0, 18, 8, 4),
						fmt.Sprintf(`SELECT total_mileage_km FROM analytics.v_ad_progress WHERE %s ORDER BY snapshot_date DESC LIMIT 1;`, vc), " km", nil, nil, nil, "value"),
					makeStatPanel(3, l, tPair(l, "智驾活跃天数", "AD Active Days"), "", grid(8, 18, 8, 4),
						fmt.Sprintf(`SELECT active_days FROM analytics.v_ad_progress WHERE %s ORDER BY snapshot_date DESC LIMIT 1;`, vc), "", nil, nil, nil, "value"),
					makeStatPanel(4, l, tPair(l, "累计自动泊车", "Auto Parkings"), "", grid(16, 18, 8, 4),
						fmt.Sprintf(`SELECT parking_count FROM analytics.v_ad_progress WHERE %s ORDER BY snapshot_date DESC LIMIT 1;`, vc), "", nil, nil, nil, "value"),

					makeTimeseriesPanel(9, tPair(l, "每日智驾 vs 人驾里程与占比", "Daily AD vs Manual Driving & Ratio"),
						tPair(l, "左轴每日堆叠里程（智驾 + 人驾），右轴折线为智驾占比（%）", "Stacked daily AD + manual distance (left) with AD ratio % line (right)"),
						grid(0, 22, 24, 9),
						fmt.Sprintf(`SELECT day_ts AS time, ROUND(ad_mileage_km::numeric, 1) AS "%s", ROUND(human_mileage_km::numeric, 1) AS "%s", ROUND(ad_mileage_pct::numeric, 1) AS "%s" FROM analytics.v_daily_ad WHERE %s AND $__timeFilter(day_ts) ORDER BY stat_date;`,
							adCol, humanCol, pctCol, vc),
						" km",
						[]map[string]interface{}{
							overrideSeriesStack(adCol, "A"),
							overrideSeriesStack(humanCol, "A"),
							overrideSeriesLineRight(pctCol, "percent", fptr(0), fptr(100)),
						}, "bars", []string{"mean", "max", "sum"}),

					makeGroupedBarChartPanel(6, tPair(l, "月度总里程 vs 智驾里程", "Monthly Distance vs AD"),
						tPair(l, "每月总行驶里程与辅助驾驶里程对比", "Monthly total vs assisted driving distance"),
						grid(0, 31, 12, 8),
						fmt.Sprintf(`SELECT month_label AS "%s", ROUND(total_distance_km::numeric, 1) AS "%s", ROUND(total_assisted_km::numeric, 1) AS "%s" FROM analytics.v_efficiency WHERE %s AND $__timeFilter(month) ORDER BY month_label;`,
							tPair(l, "月份", "Month"), tPair(l, "总里程(km)", "Total (km)"), tPair(l, "智驾里程(km)", "AD (km)"), vc),
						" km"),

					makeWidePieChartPanel(7, tPair(l, "智驾里程构成 (最新快照)", "AD Tier Breakdown (Latest)"),
						tPair(l, "按互斥的细分智驾等级拆分（HNOA + CNOA = NOA，不重复统计）", "Mutually exclusive leaf tiers (HNOA, CNOA, LCC, ACC; omits aggregate NOA)"),
						grid(12, 31, 12, 8),
						fmt.Sprintf(`SELECT NULLIF(COALESCE(hnoa_mileage_km, 0), 0) AS "HNOA", NULLIF(COALESCE(cnoa_mileage_km, 0), 0) AS "CNOA", NULLIF(COALESCE(lcc_mileage_km, 0), 0) AS "LCC", NULLIF(COALESCE(acc_mileage_km, 0), 0) AS "ACC" FROM analytics.v_ad_progress WHERE %s ORDER BY snapshot_date DESC LIMIT 1;`, vc),
						" km",
						[]string{"value", "percent"},
						[]map[string]interface{}{
							overrideSeriesColor("HNOA", "blue"),
							overrideSeriesColor("CNOA", "green"),
							overrideSeriesColor("LCC", "orange"),
							overrideSeriesColor("ACC", "purple"),
						}),

					makeTablePanel(11, tPair(l, "每日智驾明细", "Daily Assisted Driving"),
						"",
						grid(0, 39, 12, 8),
						fmt.Sprintf(`SELECT stat_date AS "%s", ROUND(total_mileage_km::numeric, 1) AS "%s", ROUND(ad_mileage_km::numeric, 1) AS "%s", ROUND(human_mileage_km::numeric, 1) AS "%s", ROUND(ad_mileage_pct::numeric, 1) AS "%s" FROM analytics.v_daily_ad WHERE %s AND $__timeFilter(day_ts) ORDER BY stat_date DESC LIMIT 90;`,
							tPair(l, "日期", "Date"), totDayCol, adCol, humanCol, pctCol, vc),
						[]map[string]interface{}{
							overrideUnit(totDayCol, " km"),
							overrideUnit(adCol, " km"),
							overrideUnit(humanCol, " km"),
							overrideUnit(pctCol, "percent"),
						}),

					makeTablePanel(8, tPair(l, "智驾累计里程快照", "Assisted Driving Cumulative Snapshots"),
						tPair(l, "来自云端智驾统计快照", "Historical assisted driving snapshots"),
						grid(12, 39, 12, 8),
						fmt.Sprintf(`SELECT snapshot_date AS "%s", active_days AS "%s", total_mileage_km AS "%s", hnoa_mileage_km AS "HNOA(km)", cnoa_mileage_km AS "CNOA(km)", noa_mileage_km AS "NOA(km)", lcc_mileage_km AS "LCC(km)", acc_mileage_km AS "ACC(km)", parking_count AS "%s" FROM analytics.v_ad_progress WHERE %s ORDER BY snapshot_date DESC LIMIT 60;`,
							tPair(l, "日期", "Date"), tPair(l, "活跃天数", "Active Days"),
							tPair(l, "累计智驾(km)", "Total AD (km)"), tPair(l, "自动泊车(次)", "Auto Parkings"), vc), nil),
				}
			},
		},

		// 07 · Battery & Tires
		{
			Slug:  "07-battery",
			Tags:  []string{"battery", "tires"},
			Title: locText{ZH: "07 · 电池与胎压", EN: "07 · Battery & Tires"},
			Time:  [2]string{"now-30d", "now"},
			Ref:   "5m",
			Vars:  []string{"vehicle"},
			Guide: locText{
				ZH: "注：由表显续航推算的满电续航受温度与驾驶习惯影响，不等同于电池真实 SOH。",
				EN: "Note: Full-charge range inferred from SOC reflects weather and driving style, not official BMS SOH.",
			},
			Panels: func(l lang, _, _ string) []map[string]interface{} {
				vc := vehicleCond("vehicle_id")
				socCol := tPair(l, "电量(%)", "SOC (%)")
				return []map[string]interface{}{
					makeRowPanel(701, tPair(l, "续航与电量趋势", "Range & Battery Trends"), 0),
					makeTimeseriesPanel(6, tPair(l, "续航里程 (左轴) 与 SOC 电量 (右轴)", "Range (Left) & SOC (Right)"),
						tPair(l, "对比表显动态续航、CLTC 标准续航与 SOC", "Compares dynamic range, CLTC range, and SOC"),
						grid(0, 1, 12, 9),
						fmt.Sprintf(`SELECT observed_at AS time, range_km AS "%s", standard_range_km AS "CLTC(km)", soc_percent AS "%s" FROM analytics.v_states WHERE %s AND $__timeFilter(observed_at) ORDER BY observed_at;`,
							tPair(l, "动态续航(km)", "Dynamic Range (km)"), socCol, vc),
						" km",
						[]map[string]interface{}{
							overrideAxisRight(socCol, "percent", fptr(0), fptr(100)),
						}, "line", []string{"min", "mean", "max"}),

					makeTimeseriesPanel(7, tPair(l, "估算满电续航趋势 (SOC ≥ 20%)", "Est. Full-Charge Range Trend (SOC ≥ 20%)"),
						tPair(l, "按当前续航和 SOC 换算，受温度与驾控影响，不等同于电池真实 SOH", "Inferred from range/SOC; reflects weather & driving style, not BMS SOH"),
						grid(12, 1, 12, 9),
						fmt.Sprintf(`SELECT observed_at AS time, (range_km / NULLIF(soc_percent / 100.0, 0)) AS "%s", (CASE WHEN standard_range_km > 0 THEN standard_range_km / NULLIF(soc_percent / 100.0, 0) END) AS "%s" FROM analytics.v_states WHERE %s AND $__timeFilter(observed_at) AND soc_percent >= 20 AND range_km > 0 ORDER BY observed_at;`,
							tPair(l, "动态满电估算(km)", "Est. Dynamic Full (km)"), tPair(l, "CLTC满电估算(km)", "Est. CLTC Full (km)"), vc),
						" km", nil, "line", []string{"min", "mean", "max"}),

					makeRowPanel(702, tPair(l, "四轮胎压监测", "Tire Pressure Monitoring"), 10),
					makeStatPanel(2, l, tPair(l, "左前胎压 (FL)", "Tire FL"), "", grid(0, 11, 6, 4),
						fmt.Sprintf(`SELECT tire_fl_bar FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`, vc), "pressurebar", tireThresholds, nil, nil, "value"),
					makeStatPanel(3, l, tPair(l, "右前胎压 (FR)", "Tire FR"), "", grid(6, 11, 6, 4),
						fmt.Sprintf(`SELECT tire_fr_bar FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`, vc), "pressurebar", tireThresholds, nil, nil, "value"),
					makeStatPanel(4, l, tPair(l, "左后胎压 (RL)", "Tire RL"), "", grid(12, 11, 6, 4),
						fmt.Sprintf(`SELECT tire_rl_bar FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`, vc), "pressurebar", tireThresholds, nil, nil, "value"),
					makeStatPanel(5, l, tPair(l, "右后胎压 (RR)", "Tire RR"), "", grid(18, 11, 6, 4),
						fmt.Sprintf(`SELECT tire_rr_bar FROM analytics.v_latest_states WHERE %s ORDER BY observed_at DESC LIMIT 1;`, vc), "pressurebar", tireThresholds, nil, nil, "value"),

					makeTimeseriesPanel(8, tPair(l, "四轮胎压历史曲线 (bar)", "Tire Pressure History (bar)"),
						tPair(l, "追踪左前 / 右前 / 左后 / 右后胎压变化（Y 轴锁定 1.8–3.2 bar）", "Tracks FL / FR / RL / RR tire pressures (Y-axis 1.8–3.2 bar)"),
						grid(0, 15, 24, 9),
						fmt.Sprintf(`SELECT observed_at AS time, tire_fl_bar AS "%s", tire_fr_bar AS "%s", tire_rl_bar AS "%s", tire_rr_bar AS "%s" FROM analytics.v_states WHERE %s AND $__timeFilter(observed_at) ORDER BY observed_at;`,
							tPair(l, "左前(FL)", "FL"), tPair(l, "右前(FR)", "FR"), tPair(l, "左后(RL)", "RL"), tPair(l, "右后(RR)", "RR"), vc),
						"pressurebar",
						[]map[string]interface{}{
							overrideMinMax(tPair(l, "左前(FL)", "FL"), 1.8, 3.2),
							overrideMinMax(tPair(l, "右前(FR)", "FR"), 1.8, 3.2),
							overrideMinMax(tPair(l, "左后(RL)", "RL"), 1.8, 3.2),
							overrideMinMax(tPair(l, "右后(RR)", "RR"), 1.8, 3.2),
						}, "line", []string{"min", "mean", "max"}),
				}
			},
		},

		// 08 · Parking & Drain
		{
			Slug:  "08-parking-drain",
			Tags:  []string{"parking", "drain", "sentry"},
			Title: locText{ZH: "08 · 停车与静置掉电", EN: "08 · Parking & Drain"},
			Time:  [2]string{"now-30d", "now"},
			Ref:   "5m",
			Vars:  []string{"vehicle"},
			Guide: locText{
				ZH: "**停车与静置掉电**：对比「开启哨兵模式」与「自然静置休眠」两种场景下的掉电速率（%/h），并通过仪表盘监控平均休眠占比。",
				EN: "**Parking & Drain**: Compares battery drain rates (%/h) between Sentry ON and Natural Standby parking sessions, with a sleep-ratio gauge.",
			},
			Panels: func(l lang, _, _ string) []map[string]interface{} {
				vc := vehicleCond("vehicle_id")
				durCol := tPair(l, "停车时长", "Duration")
				sentryDurCol := tPair(l, "哨兵时长", "Sentry Duration")
				return []map[string]interface{}{
					makeGaugePanel(2, tPair(l, "平均休眠占比", "Avg Sleep Ratio"), tPair(l, "按停车时长加权的休眠时间占比", "Duration-weighted sleep ratio"), grid(0, 0, 8, 5),
						fmt.Sprintf(`SELECT ROUND((COALESCE(SUM(sleep_ratio * GREATEST(duration_sec, 0)) / NULLIF(SUM(GREATEST(duration_sec, 0)), 0), AVG(sleep_ratio)) * 100.0)::numeric, 1) AS "Sleep" FROM analytics.v_vampire_drain WHERE %s AND $__timeFilter(started_at) AND sleep_ratio IS NOT NULL;`, vc),
						"percent", sleepThresholds, 0, 100),
					makeStatPanel(3, l, tPair(l, "累计停车时长", "Total Parking Hours"), tPair(l, "所选时间范围内的总停放小时数", "Total parked hours"), grid(8, 0, 8, 5),
						fmt.Sprintf(`SELECT ROUND((COALESCE(SUM(duration_sec), 0) / 3600.0)::numeric, 1) AS "Hours" FROM analytics.v_vampire_drain WHERE %s AND $__timeFilter(started_at);`, vc), " h", nil, nil, nil, "value"),
					makeStatPanel(4, l, tPair(l, "哨兵累计运行时长", "Total Sentry Hours"), tPair(l, "哨兵模式处于开启状态的累计时长", "Total Sentry Mode active hours"), grid(16, 0, 8, 5),
						fmt.Sprintf(`SELECT ROUND((COALESCE(SUM(sentry_active_sec), 0) / 3600.0)::numeric, 1) AS "Sentry" FROM analytics.v_vampire_drain WHERE %s AND $__timeFilter(started_at);`, vc), " h", nil, nil, nil, "value"),

					makeRowPanel(801, tPair(l, "静置掉电与哨兵趋势", "Standby Drain & Sentry Trends"), 5),
					makeTablePanel(5, tPair(l, "哨兵开启 vs 自然静置", "Sentry ON vs Standby"),
						tPair(l, "掉电速率按总停车时长加权计算", "Drain rate weighted by total parked hours"),
						grid(0, 6, 12, 6),
						fmt.Sprintf(`SELECT CASE WHEN sentry_enabled THEN '%s' ELSE '%s' END AS "%s", COUNT(*) AS "%s", ROUND((COALESCE(SUM(duration_sec), 0) / 3600.0)::numeric, 2) AS "%s", ROUND((SUM(soc_lost_pct) / NULLIF(SUM(duration_sec) / 3600.0, 0))::numeric, 3) AS "%s", ROUND(COALESCE(SUM(energy_lost_kwh), 0)::numeric, 2) AS "%s" FROM analytics.v_vampire_drain WHERE %s AND $__timeFilter(started_at) AND soc_lost_pct IS NOT NULL AND duration_sec > 0 GROUP BY sentry_enabled ORDER BY sentry_enabled DESC;`,
							tPair(l, "哨兵开启", "Sentry ON"), tPair(l, "自然静置", "Natural Standby"),
							tPair(l, "模式", "Mode"), tPair(l, "次数", "Sessions"),
							tPair(l, "总时长(h)", "Total Hours"), tPair(l, "平均掉电(%/h)", "Avg Drain (%/h)"),
							tPair(l, "累计损电(kWh)", "Total kWh Lost"), vc),
						[]map[string]interface{}{overrideUnit(tPair(l, "累计损电(kWh)", "Total kWh Lost"), " kWh")}),

					makeTimeseriesPanel(6, tPair(l, "单次停车电量损耗 (%)", "Parking SOC Lost (%)"),
						tPair(l, "每次停车期间损失的 SOC 百分比", "SOC lost per parking session"),
						grid(12, 6, 12, 6),
						fmt.Sprintf(`SELECT started_at AS time, soc_lost_pct AS "%s" FROM analytics.v_vampire_drain WHERE %s AND $__timeFilter(started_at) AND soc_lost_pct IS NOT NULL ORDER BY started_at;`,
							tPair(l, "损耗电量(%)", "SOC Lost (%)"), vc),
						"percent", nil, "bars", []string{"sum", "mean", "max"}),

					makeTimeseriesPanel(8, tPair(l, "每日哨兵触发次数趋势", "Daily Sentry Events"),
						tPair(l, "来自小米云端哨兵统计，配合上方停车掉电排查高耗电时段", "Daily sentry trigger counts from cloud stats"),
						grid(0, 12, 24, 7),
						fmt.Sprintf(`SELECT day_ts AS time, sentry_day_count AS "%s" FROM analytics.v_vehicle_daily_metrics WHERE %s AND sentry_day_count IS NOT NULL AND $__timeFilter(day_ts) ORDER BY stat_date;`,
							tPair(l, "触发次数", "Events"), vc),
						"", nil, "bars", []string{"sum", "max", "mean"}),

					makeRowPanel(802, tPair(l, "停车会话明细", "Parking Sessions Log"), 19),
					makeTablePanel(7, tPair(l, "停车明细", "Parking Sessions"),
						tPair(l, "每段停车的起始/结束 SOC、车位与地理围栏", "Per-session parking duration, sentry time, SOC drop, and location"),
						grid(0, 20, 24, 9),
						fmt.Sprintf(`SELECT id AS "ID", started_at AS "%s", ended_at AS "%s", %s AS "%s", %s AS "%s", %s AS "%s", start_soc AS "%s", end_soc AS "%s", soc_lost_pct AS "%s", range_lost_km AS "%s", COALESCE(NULLIF(parking_spot, ''), '-') AS "%s", COALESCE(NULLIF(geofence_name, ''), '-') AS "%s" FROM analytics.v_vampire_drain WHERE %s AND $__timeFilter(started_at) ORDER BY started_at DESC LIMIT 100;`,
							tPair(l, "开始时间", "Started At"), tPair(l, "结束时间", "Ended At"),
							formatDurationSQL("duration_sec"), durCol,
							boolLabelSQL("sentry_enabled", l, "是", "否", "Yes", "No"), tPair(l, "含哨兵", "Sentry"),
							formatDurationSQL("sentry_active_sec"), sentryDurCol,
							tPair(l, "起始SOC(%)", "Start SOC"), tPair(l, "结束SOC(%)", "End SOC"),
							tPair(l, "掉电(%)", "Lost (%)"), tPair(l, "续航损失(km)", "Range Lost"),
							tPair(l, "车位", "Spot"), tPair(l, "围栏", "Geofence"), vc),
						[]map[string]interface{}{
							overrideWidth("ID", 64),
							overrideWidth(tPair(l, "开始时间", "Started At"), 155),
							overrideWidth(tPair(l, "结束时间", "Ended At"), 155),
						}),
				}
			},
		},

		// 09 · Footprint & Events
		{
			Slug:  "09-footprint",
			Tags:  []string{"footprint", "events"},
			Title: locText{ZH: "09 · 足迹与事件", EN: "09 · Footprint & Events"},
			Time:  [2]string{"now-1y", "now"},
			Ref:   "10m",
			Vars:  []string{"vehicle"},
			Guide: locText{
				ZH: "**足迹与事件**：基于离线 341 项全国省市区行政区划 + **OpenStreetMap Nominatim 缓存地址**，细化统计常去地点（围栏/区县·街道/地标）、区县与城市；下方同时记录车辆消息与 OTA 版本变更事件。",
				EN: "**Footprint & Events**: Combines offline China admin boundaries with **cached OpenStreetMap Nominatim addresses** to rank visited places (geofence / district · street / POI), districts, and cities, alongside inbox & OTA events.",
			},
			Panels: func(l lang, _, _ string) []map[string]interface{} {
				vc := vehicleCond("vehicle_id")
				return []map[string]interface{}{
					makeStatPanel(2, l, tPair(l, "到访省级", "Provinces Visited"), "", grid(0, 0, 6, 4),
						fmt.Sprintf(`SELECT COUNT(DISTINCT province) AS "Provinces" FROM analytics.v_footprint WHERE %s;`, vc), "", nil, nil, nil, "value"),
					makeStatPanel(3, l, tPair(l, "到访城市", "Cities Visited"), "", grid(6, 0, 6, 4),
						fmt.Sprintf(`SELECT COUNT(DISTINCT city) AS "Cities" FROM analytics.v_footprint WHERE %s;`, vc), "", nil, nil, nil, "value"),
					makeStatPanel(7, l, tPair(l, "到访区县", "Districts Visited"), "", grid(12, 0, 6, 4),
						fmt.Sprintf(`SELECT COUNT(DISTINCT district) AS "Districts" FROM analytics.v_visited_districts WHERE %s;`, vc), "", nil, nil, nil, "value"),
					makeStatPanel(8, l, tPair(l, "已记录地点", "Places Visited"), "", grid(18, 0, 6, 4),
						fmt.Sprintf(`SELECT COUNT(DISTINCT place_name) AS "Places" FROM analytics.v_visited_places WHERE %s;`, vc), "", nil, nil, nil, "value"),

					makeRowPanel(901, tPair(l, "行驶足迹热力图与常去地点", "Footprint Heatmap & Top Places"), 4),
					makeGeomapPanel(11, tPair(l, "行驶足迹热力图", "Footprint Heatmap"),
						"",
						grid(0, 5, 24, 11),
						fmt.Sprintf(`SELECT wgs84_lat AS latitude, wgs84_lon AS longitude, hit_count AS "%s", trip_count AS "%s" FROM analytics.v_footprint_heatmap WHERE %s ORDER BY hit_count DESC LIMIT 2500;`,
							tPair(l, "经过频次", "Hits"), tPair(l, "涉及行程", "Trips"), vc),
						[]map[string]interface{}{
							densityMarkerLayer(tPair(l, "足迹密度", "Density"), tPair(l, "经过频次", "Hits")),
						}),

					makeHorizBarChartPanel(9, tPair(l, "常去地点排行 (Top 15)", "Top Visited Places (Top 15)"),
						tPair(l, "优先显示围栏名，其次 OSM 地址（区·街道/地标）", "Prioritizes geofence names, then OSM district · road/POI"),
						grid(0, 16, 12, 9),
						fmt.Sprintf(`SELECT place_name AS "%s", SUM(visit_count) AS "%s" FROM analytics.v_visited_places WHERE %s GROUP BY place_name ORDER BY 2 DESC LIMIT 15;`,
							tPair(l, "地点", "Place"), tPair(l, "到访次数", "Visits"), vc)),

					makeHorizBarChartPanel(10, tPair(l, "常去区县排行 (Top 12)", "Top Visited Districts (Top 12)"),
						tPair(l, "按区县维度聚合抵达次数", "Arrivals grouped by district"),
						grid(12, 16, 12, 9),
						fmt.Sprintf(`SELECT district AS "%s", SUM(visit_count) AS "%s" FROM analytics.v_visited_districts WHERE %s GROUP BY district ORDER BY 2 DESC LIMIT 12;`,
							tPair(l, "区县", "District"), tPair(l, "到访次数", "Visits"), vc)),

					makeHorizBarChartPanel(5, tPair(l, "常去城市排行 (Top 12)", "Top Visited Cities (Top 12)"),
						tPair(l, "按城市维度聚合抵达次数", "Sorted by total arrivals"),
						grid(0, 25, 12, 8),
						fmt.Sprintf(`SELECT city AS "%s", SUM(visit_count) AS "%s" FROM analytics.v_footprint WHERE %s GROUP BY city ORDER BY 2 DESC LIMIT 12;`,
							tPair(l, "城市", "City"), tPair(l, "到访次数", "Visits"), vc)),

					makeGeomapPanel(4, tPair(l, "最新车辆位置", "Latest Location"),
						"",
						grid(12, 25, 12, 8),
						fmt.Sprintf(`SELECT display_name AS "%s", wgs84_lat AS latitude, wgs84_lon AS longitude FROM analytics.v_latest_states WHERE %s AND wgs84_lat IS NOT NULL AND wgs84_lon IS NOT NULL;`,
							tPair(l, "车辆", "Vehicle"), vc),
						[]map[string]interface{}{
							markerLayer(tPair(l, "车辆位置", "Vehicle"), "blue", 10),
						}),

					makeRowPanel(902, tPair(l, "车辆消息与通知", "Vehicle Messages & Notifications"), 33),
					makeTablePanel(6, tPair(l, "车辆消息与 OTA 事件", "Recent Vehicle & OTA Events"),
						tPair(l, "OTA 升级提醒、哨兵告警及账号级消息（已过滤 HTML 标签）", "OTA updates, sentry alerts, and account inbox messages (HTML stripped)"),
						grid(0, 34, 24, 9),
						fmt.Sprintf(`SELECT occurred_at AS "%s", %s AS "%s", %s AS "%s", title AS "%s", %s AS "%s" FROM analytics.v_vehicle_events WHERE (vehicle_id IS NULL OR %s) ORDER BY occurred_at DESC LIMIT 50;`,
							tPair(l, "发生时间", "Time"),
							eventSourceSQL("source", l), tPair(l, "来源", "Source"),
							eventCategorySQL("category", l), tPair(l, "分类", "Category"),
							tPair(l, "标题", "Title"),
							cleanHTMLSQL("content"), tPair(l, "详情", "Content"), vc),
						[]map[string]interface{}{
							overrideWidth(tPair(l, "发生时间", "Time"), 155),
							overrideWidth(tPair(l, "来源", "Source"), 95),
							overrideWidth(tPair(l, "分类", "Category"), 95),
							overrideWidth(tPair(l, "标题", "Title"), 140),
						}),
				}
			},
		},

		// 11 · Timeline, OTA & Mileage
		{
			Slug:  "11-timeline-ota",
			Tags:  []string{"timeline", "ota", "mileage"},
			Title: locText{ZH: "11 · 时间轴与 OTA 历程", EN: "11 · Timeline & OTA"},
			Time:  [2]string{"now-30d", "now"},
			Ref:   "5m",
			Vars:  []string{"vehicle"},
			Guide: locText{
				ZH: "展示车辆与采集器状态时间轴、统一行程与充电流水、OTA 固件版本历史及累计里程走势。",
				EN: "Vehicle and collector state timeline, combined drive/charge ledger, OTA firmware history, and odometer growth.",
			},
			Panels: func(l lang, _, _ string) []map[string]interface{} {
				vc := vehicleCond("vehicle_id")
				return []map[string]interface{}{
					makeRowPanel(1101, tPair(l, "状态时间轴与流水", "Timeline & Activity Log"), 0),
					makeStateTimelinePanel(2, tPair(l, "采集与车辆状态时间轴", "Vehicle & Collector State Timeline"),
						tPair(l, "连续展示行驶 / 充电 / 静置 / 等待休眠 / 休眠挂起区间", "Continuous timeline of Driving / Charging / Idle / SleepPending / Suspended"),
						grid(0, 1, 24, 6),
						fmt.Sprintf(`SELECT GREATEST(started_at, $__timeFrom()) AS time, collector_state AS "%s" FROM analytics.v_state_timeline WHERE %s AND started_at <= $__timeTo() AND ended_at >= $__timeFrom() ORDER BY started_at;`,
							tPair(l, "状态", "State"), vc)),

					makeTablePanel(3, tPair(l, "统一行程与充电流水", "Unified Drives & Charges Timeline"),
						tPair(l, "按时间倒序合并展示行驶与充电记录", "Chronological combined log of drives and charging sessions"),
						grid(0, 7, 24, 10),
						fmt.Sprintf(`SELECT started_at AS "%s", CASE event_type WHEN 'drive' THEN '%s' ELSE '%s' END AS "%s", detail_id AS "ID", %s AS "%s", ROUND(distance_km::numeric, 1) AS "%s", ROUND(energy_kwh::numeric, 2) AS "%s", ROUND(cost_rmb::numeric, 2) AS "%s", summary AS "%s" FROM analytics.v_timeline WHERE %s AND $__timeFilter(started_at) ORDER BY started_at DESC LIMIT 60;`,
							tPair(l, "开始时间", "Started At"),
							tPair(l, "行驶", "Drive"), tPair(l, "充电", "Charge"),
							tPair(l, "类型", "Type"),
							formatDurationSQL("duration_sec"), tPair(l, "时长", "Duration"),
							tPair(l, "里程(km)", "Distance (km)"), tPair(l, "电量(kWh)", "Energy (kWh)"),
							tPair(l, "费用(¥)", "Cost (CNY)"), tPair(l, "路线 / 地点", "Route / Place"), vc),
						[]map[string]interface{}{
							overrideWidth(tPair(l, "开始时间", "Started At"), 155),
							overrideWidth(tPair(l, "类型", "Type"), 72),
							overrideWidth("ID", 64),
							overrideUnit(tPair(l, "里程(km)", "Distance (km)"), " km"),
							overrideUnit(tPair(l, "电量(kWh)", "Energy (kWh)"), " kWh"),
							overrideUnit(tPair(l, "费用(¥)", "Cost (CNY)"), "prefix:¥"),
						}),

					makeRowPanel(1102, tPair(l, "OTA 更新记录", "OTA Updates"), 17),
					makeStringStatPanel(4, tPair(l, "当前固件版本", "Current Version"), "", grid(0, 18, 8, 4),
						fmt.Sprintf(`SELECT version AS "Version" FROM analytics.v_software_updates WHERE %s ORDER BY detected_at DESC LIMIT 1;`, vc)),
					makeStatPanel(5, l, tPair(l, "已记录版本数", "Versions Logged"), "", grid(8, 18, 8, 4),
						fmt.Sprintf(`SELECT COUNT(*) AS "Count" FROM analytics.v_software_updates WHERE %s;`, vc), "", nil, nil, nil, "value"),
					makeStatPanel(6, l, tPair(l, "当前版本停留天数", "Days on Current"), "", grid(16, 18, 8, 4),
						fmt.Sprintf(`SELECT days_on_version AS "Days" FROM analytics.v_software_updates WHERE %s ORDER BY detected_at DESC LIMIT 1;`, vc), " d", nil, nil, nil, "value"),

					makeDualAxisBarChartPanel(7, tPair(l, "跨版本百公里电耗与智驾占比对比", "Avg Consumption & AD Ratio by Version"),
						tPair(l, "双坐标轴：左轴百公里电耗，右轴智驾占比（%）", "Dual Y-axis: kWh/100km (left) & AD ratio % (right)"),
						grid(0, 22, 12, 8),
						fmt.Sprintf(`SELECT version AS "%s", ROUND(avg_kwh_per_100km::numeric, 1) AS "%s", ROUND(COALESCE(ad_ratio_pct, 0)::numeric, 1) AS "%s" FROM analytics.v_software_updates WHERE %s ORDER BY detected_at ASC;`,
							tPair(l, "版本", "Version"), tPair(l, "百公里电耗", "kWh/100km"), tPair(l, "智驾占比(%)", "AD (%)"), vc),
						" kWh/100km", tPair(l, "电耗 (kWh/100km)", "kWh/100km"),
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "百公里电耗", "kWh/100km"), "blue"),
							overrideBarAxisRight(tPair(l, "智驾占比(%)", "AD (%)"), "percent", tPair(l, "智驾占比 (%)", "AD (%)"), "green", fptr(0), fptr(100)),
						}),

					makeTablePanel(8, tPair(l, "OTA 软件更新历史", "Software Update History"),
						tPair(l, "记录每次观测到的新版本、里程节点、停留天数与版本期间行驶统计", "Tracks each firmware version, odometer, duration, and trip stats"),
						grid(12, 22, 12, 8),
						fmt.Sprintf(`SELECT version AS "%s", detected_at AS "%s", days_on_version AS "%s", ROUND(odometer_km::numeric, 1) AS "%s", trip_count AS "%s", ROUND(distance_km::numeric, 1) AS "%s", avg_kwh_per_100km AS "%s", ad_ratio_pct AS "%s", COALESCE(NULLIF(release_notes, ''), '-') AS "%s" FROM analytics.v_software_updates WHERE %s ORDER BY detected_at DESC LIMIT 30;`,
							tPair(l, "版本", "Version"), tPair(l, "首次观测", "Detected At"),
							tPair(l, "停留(天)", "Days"), tPair(l, "里程节点(km)", "Odometer"),
							tPair(l, "行程数", "Drives"), tPair(l, "版本里程(km)", "Distance"),
							tPair(l, "百公里电耗", "kWh/100km"), tPair(l, "智驾占比(%)", "AD (%)"),
							tPair(l, "更新说明", "Notes"), vc),
						[]map[string]interface{}{
							overrideWidth(tPair(l, "首次观测", "Detected At"), 155),
							overrideUnit(tPair(l, "停留(天)", "Days"), " d"),
							overrideUnit(tPair(l, "里程节点(km)", "Odometer"), " km"),
							overrideUnit(tPair(l, "版本里程(km)", "Distance"), " km"),
							overrideUnit(tPair(l, "智驾占比(%)", "AD (%)"), "percent"),
						}),

					makeRowPanel(1103, tPair(l, "累计里程", "Odometer Growth"), 30),
					makeTimeseriesPanel(9, tPair(l, "每日最高表显总里程 (km)", "Daily Max Odometer (km)"),
						tPair(l, "追踪车辆长期里程累积走势", "Long-term cumulative mileage trend"),
						grid(0, 31, 24, 8),
						fmt.Sprintf(`SELECT date_trunc('day', observed_at AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai' AS time, MAX(odometer_km) AS "%s" FROM analytics.v_states WHERE %s AND odometer_km IS NOT NULL AND $__timeFilter(observed_at) GROUP BY 1 ORDER BY 1;`,
							tPair(l, "总里程(km)", "Odometer (km)"), vc),
						" km", nil, "line", []string{"min", "max", "lastNotNull"}),
				}
			},
		},

		// 10 · System Health
		{
			Slug:  "10-system-health",
			Tags:  []string{"health"},
			Title: locText{ZH: "10 · 系统健康", EN: "10 · System Health"},
			Time:  [2]string{"now-24h", "now"},
			Ref:   "1m",
			Vars:  nil,
			Guide: locText{
				ZH: "**系统健康**：监控 MiMate 后台采集器近 24 小时的接口成功率、错误/限流/鉴权失效次数与响应延迟趋势。若出现 `鉴权失效`，请回到 MiMate 管理台「账号绑定」重新短信登录。",
				EN: "**System Health**: Monitors collector sync success rate, errors/rate-limits/auth expirations, and latency trend over the last 24h.",
			},
			Panels: func(l lang, _, _ string) []map[string]interface{} {
				return []map[string]interface{}{
					makeStatPanel(2, l, tPair(l, "24h 同步次数", "Sync Runs (24h)"), "", grid(0, 0, 6, 4),
						`SELECT COUNT(*) AS runs FROM analytics.v_system_health WHERE started_at >= now() - interval '24 hours';`, "", nil, nil, nil, "value"),
					makeStatPanel(3, l, tPair(l, "近 24h 成功率", "Success Rate (24h)"), tPair(l, "≥98% 绿色健康", "Healthy at >= 98%"), grid(6, 0, 6, 4),
						`SELECT ROUND(COALESCE(100.0 * SUM(CASE WHEN status = 'ok' THEN 1 ELSE 0 END) / NULLIF(COUNT(*), 0), 100)::numeric, 1) AS rate FROM analytics.v_system_health WHERE started_at >= now() - interval '24 hours';`, "percent", successThresholds, fptr(0), fptr(100), "value"),
					makeStatPanel(4, l, tPair(l, "异常 / 限流 / 失效", "Errors / Rate-Limit (24h)"), "", grid(12, 0, 6, 4),
						`SELECT COUNT(*) AS errors FROM analytics.v_system_health WHERE started_at >= now() - interval '24 hours' AND status IN ('error', 'rate_limited', 'auth_expired');`, "", errorThresholds, nil, nil, "value"),
					makeStatPanel(5, l, tPair(l, "平均响应耗时", "Avg Latency (24h)"), "", grid(18, 0, 6, 4),
						`SELECT ROUND(COALESCE(AVG(latency_ms), 0)::numeric, 1) AS avg_ms FROM analytics.v_system_health WHERE started_at >= now() - interval '24 hours' AND status = 'ok';`, "ms", nil, nil, nil, "value"),

					makeTimeseriesPanel(6, tPair(l, "接口延迟与异常", "Latency & Errors"),
						"",
						grid(0, 4, 24, 7),
						fmt.Sprintf(`SELECT date_trunc('minute', started_at) AS time, ROUND(AVG(latency_ms)::numeric, 1) AS "%s", SUM(CASE WHEN status IN ('error','rate_limited','auth_expired') THEN 1 ELSE 0 END) AS "%s" FROM analytics.v_system_health WHERE $__timeFilter(started_at) GROUP BY 1 ORDER BY 1;`,
							tPair(l, "平均延迟(ms)", "Avg Latency (ms)"), tPair(l, "异常次数", "Errors")),
						"ms",
						[]map[string]interface{}{
							overrideSeriesColor(tPair(l, "平均延迟(ms)", "Avg Latency (ms)"), "blue"),
							overrideBarSeriesRight(tPair(l, "异常次数", "Errors"), "short", "red"),
						}, "line", []string{"mean", "max"}),

					makeTablePanel(7, tPair(l, "最近同步日志", "Recent Sync Runs"),
						tPair(l, "排查限流、网络超时、Token 失效或控制审计记录", "Recent collector, cloud history sync, and control audit entries"),
						grid(0, 11, 24, 11),
						fmt.Sprintf(`SELECT started_at AS "%s", %s AS "%s", %s AS "%s", COALESCE(http_status::text, '-') AS "HTTP", latency_ms AS "%s", items_synced AS "%s", COALESCE(NULLIF(error_message, ''), '-') AS "%s" FROM analytics.v_system_health ORDER BY started_at DESC LIMIT 100;`,
							tPair(l, "时间", "Started At"),
							streamSQL("stream", l), tPair(l, "任务流", "Stream"),
							syncStatusSQL("status", l), tPair(l, "状态", "Status"),
							tPair(l, "耗时(ms)", "Latency (ms)"), tPair(l, "同步条数", "Items"),
							tPair(l, "错误信息", "Error")),
						[]map[string]interface{}{
							overrideWidth(tPair(l, "时间", "Started At"), 155),
							overrideWidth(tPair(l, "任务流", "Stream"), 105),
							overrideWidth(tPair(l, "状态", "Status"), 90),
							overrideWidth("HTTP", 65),
							overrideWidth(tPair(l, "耗时(ms)", "Latency (ms)"), 85),
							overrideWidth(tPair(l, "同步条数", "Items"), 80),
							overrideUnit(tPair(l, "耗时(ms)", "Latency (ms)"), "ms"),
						}),
				}
			},
		},
	}
}

func buildDashboard(spec dashSpec, l lang) map[string]interface{} {
	folderTag := "mimate-zh"
	otherPrefix := "mimate-en-"
	uidPrefix := "mimate-"
	if l == langEN {
		folderTag = "mimate-en"
		uidPrefix = "mimate-en-"
		otherPrefix = "mimate-"
	}
	tags := append([]string{"mimate", folderTag}, spec.Tags...)

	d := map[string]interface{}{
		"uid":           uidFor(l, spec.Slug),
		"title":         spec.Title.get(l),
		"tags":          tags,
		"timezone":      "browser",
		"schemaVersion": 39,
		"version":       14,
		"refresh":       spec.Ref,
		"editable":      false,
		"graphTooltip":  1,
		"time": map[string]string{
			"from": spec.Time[0],
			"to":   spec.Time[1],
		},
		"links": buildLinks(l, spec.Slug),
		"templating": map[string]interface{}{
			"list": buildVars(l, spec.Vars),
		},
		"panels": spec.Panels(l, uidPrefix, otherPrefix),
	}
	// Soften all remaining background_solid occurrences to semi-transparent background.
	return replaceSolidBG(d)
}

func replaceSolidBG(v interface{}) map[string]interface{} {
	raw, _ := json.Marshal(v)
	s := strings.ReplaceAll(string(raw), `"background_solid"`, `"background"`)
	var out map[string]interface{}
	_ = json.Unmarshal([]byte(s), &out)
	return out
}

func main() {
	baseDir := filepath.Join("grafana", "dashboards")
	specs := allSpecs()
	for _, l := range []lang{langZH, langEN} {
		outDir := filepath.Join(baseDir, string(l))
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			panic(err)
		}
		for _, spec := range specs {
			doc := buildDashboard(spec, l)
			raw, err := json.MarshalIndent(doc, "", "  ")
			if err != nil {
				panic(err)
			}
			raw = append(raw, '\n')
			outPath := filepath.Join(outDir, spec.Slug+".json")
			if err := os.WriteFile(outPath, raw, 0o644); err != nil {
				panic(err)
			}
			if !strings.HasSuffix(outPath, ".json") {
				panic("unexpected path")
			}
		}
	}
	fmt.Printf("Generated %d bilingual MiMate Grafana dashboards (zh-CN + en, v4 visuals).\n", len(specs)*2)
}
