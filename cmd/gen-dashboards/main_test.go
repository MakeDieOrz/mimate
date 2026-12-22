package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestGeneratedDashboardsIntegrity(t *testing.T) {
	specs := allSpecs()
	if len(specs) != 11 {
		t.Fatalf("expected 11 dashboard specs, got %d", len(specs))
	}

	root := filepath.Join("..", "..", "grafana", "dashboards")
	uids := make(map[string]string)
	type rawDash struct {
		UID    string                   `json:"uid"`
		Title  string                   `json:"title"`
		Links  []map[string]interface{} `json:"links"`
		Panels []map[string]interface{} `json:"panels"`
	}
	loaded := make(map[string]rawDash)
	linkTargetRe := regexp.MustCompile(`/d/([a-zA-Z0-9-]+)`)

	for _, l := range []lang{langZH, langEN} {
		for _, spec := range specs {
			p := filepath.Join(root, string(l), spec.Slug+".json")
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("missing generated dashboard %s: %v", p, err)
			}
			var d rawDash
			if err := json.Unmarshal(raw, &d); err != nil {
				t.Fatalf("invalid JSON in %s: %v", p, err)
			}
			if d.UID == "" || d.Title == "" {
				t.Fatalf("empty uid/title in %s", p)
			}
			if prev, dup := uids[d.UID]; dup {
				t.Fatalf("duplicate UID %q in %s and %s", d.UID, prev, p)
			}
			uids[d.UID] = p
			loaded[p] = d

			if len(d.Links) != 10 {
				t.Fatalf("expected 10 single-row navigation links in %s, got %d", p, len(d.Links))
			}

			rawStr := string(raw)
			for _, bad := range []string{`"currencyCNY"`, `"currencyRMB"`, `"lengthkm"`, `"kwatth"`, `"background_solid"`, `"gradientMode": "scheme"`, `"filterable": true`} {
				if strings.Contains(rawStr, bad) {
					t.Fatalf("dashboard %s must not contain %s", p, bad)
				}
			}
			if spec.Slug == "02-drives" || spec.Slug == "04-charging" {
				if !strings.Contains(rawStr, `"type": "trend"`) || !strings.Contains(rawStr, `generate_series(0, 23)`) {
					t.Fatalf("dashboard %s hourly distribution must use 24h trend panel with generate_series(0, 23)", p)
				}
			}

			// Every geomap panel MUST use key-free osm-standard, view.zoom>=12, and layer config.style.
			for _, panel := range d.Panels {
				if panel["type"] == "geomap" {
					opts, ok := panel["options"].(map[string]interface{})
					if !ok {
						t.Fatalf("geomap missing options in %s", p)
					}
					bm, ok := opts["basemap"].(map[string]interface{})
					if !ok || bm["type"] != "osm-standard" {
						t.Fatalf("geomap in %s must use osm-standard basemap, got %v", p, bm)
					}
					vw, ok := opts["view"].(map[string]interface{})
					if !ok || vw["id"] != "fit" || vw["allLayers"] != true {
						t.Fatalf("geomap in %s must use view.id=fit with allLayers=true, got %v", p, vw)
					}
					if z, ok := vw["zoom"].(float64); !ok || z < 12 {
						t.Fatalf("geomap in %s must set view.zoom >= 12 for Grafana 11 fit, got %v", p, vw["zoom"])
					}
					layers, ok := opts["layers"].([]interface{})
					if !ok || len(layers) == 0 {
						t.Fatalf("geomap in %s must declare explicit layers", p)
					}
					for _, rl := range layers {
						lm, _ := rl.(map[string]interface{})
						cfg, _ := lm["config"].(map[string]interface{})
						if _, hasStyle := cfg["style"]; !hasStyle {
							t.Fatalf("geomap layer in %s must define config.style, got %v", p, cfg)
						}
					}
				}
				if spec.Slug == "09-footprint" && !strings.Contains(rawStr, "v_visited_places") {
					t.Fatalf("09-footprint in %s must query analytics.v_visited_places", p)
				}
				if spec.Slug == "09-footprint" && !strings.Contains(rawStr, "v_visited_districts") {
					t.Fatalf("09-footprint in %s must query analytics.v_visited_districts", p)
				}
				if spec.Slug == "09-footprint" && !strings.Contains(rawStr, "v_footprint_heatmap") {
					t.Fatalf("09-footprint in %s must query analytics.v_footprint_heatmap", p)
				}
				if spec.Slug == "01-overview" && !strings.Contains(rawStr, "v_service_reminders") {
					t.Fatalf("01-overview in %s must query analytics.v_service_reminders", p)
				}
				if spec.Slug == "08-parking-drain" && !strings.Contains(rawStr, "v_vehicle_daily_metrics") {
					t.Fatalf("08-parking-drain in %s must query analytics.v_vehicle_daily_metrics", p)
				}
				if spec.Slug == "02-drives" && !strings.Contains(rawStr, "v_drive_time_stats") {
					t.Fatalf("02-drives in %s must query analytics.v_drive_time_stats", p)
				}
				if (spec.Slug == "02-drives" || spec.Slug == "04-charging" || spec.Slug == "06-efficiency" || spec.Slug == "11-timeline-ota") && !strings.Contains(rawStr, "custom.axisPlacement") {
					t.Fatalf("%s in %s must configure dual Y-axis (custom.axisPlacement)", spec.Slug, p)
				}
				if spec.Slug == "03-trip-detail" && panel["type"] == "piechart" {
					fc, _ := panel["fieldConfig"].(map[string]interface{})
					ovs, _ := fc["overrides"].([]interface{})
					if len(ovs) < 4 {
						t.Fatalf("03-trip-detail piechart in %s must define 4 distinct color overrides", p)
					}
				}
				if spec.Slug == "04-charging" && panel["type"] == "piechart" {
					if !strings.Contains(rawStr, "palette-classic-by-name") {
						t.Fatalf("04-charging piechart in %s must use palette-classic-by-name", p)
					}
				}
				if spec.Slug == "04-charging" && !strings.Contains(rawStr, "v_charge_time_stats") {
					t.Fatalf("04-charging in %s must query analytics.v_charge_time_stats", p)
				}
				if spec.Slug == "11-timeline-ota" {
					for _, token := range []string{"v_state_timeline", "v_timeline", "v_software_updates"} {
						if !strings.Contains(rawStr, token) {
							t.Fatalf("11-timeline-ota in %s must query %s", p, token)
						}
					}
				}
				if spec.Slug == "01-overview" && panel["id"] == float64(7) {
					opts, _ := panel["options"].(map[string]interface{})
					ro, _ := opts["reduceOptions"].(map[string]interface{})
					if ro["fields"] != "/.*/" {
						t.Fatalf("01-overview spot/sentry stat panel must set reduceOptions.fields='/.*/', got %v", ro["fields"])
					}
				}
				if spec.Slug == "03-trip-detail" && panel["id"] == float64(3) {
					opts, _ := panel["options"].(map[string]interface{})
					ro, _ := opts["reduceOptions"].(map[string]interface{})
					if ro["fields"] != "/.*/" {
						t.Fatalf("03-trip-detail duration stat panel must set reduceOptions.fields='/.*/', got %v", ro["fields"])
					}
				}
				if spec.Slug == "03-trip-detail" {
					for _, col := range []string{"driving_energy_pct", "temp_ctrl_energy_pct", "device_energy_pct", "other_energy_pct", "driving_scores", "idle_energy_kwh"} {
						if !strings.Contains(rawStr, col) {
							t.Fatalf("03-trip-detail in %s must query %s", p, col)
						}
					}
				}
				if spec.Slug == "06-efficiency" {
					for _, token := range []string{"analytics.v_daily_ad", "driving_energy_pct", "v_efficiency_correlation"} {
						if !strings.Contains(rawStr, token) {
							t.Fatalf("06-efficiency in %s must query %s", p, token)
						}
					}
				}
				if spec.Slug == "06-efficiency" && panel["id"] == float64(6) {
					if panel["type"] != "barchart" {
						t.Fatalf("06-efficiency monthly distance vs AD panel must be barchart, got %v", panel["type"])
					}
				}
				if spec.Slug == "06-efficiency" && panel["type"] == "piechart" {
					fc, _ := panel["fieldConfig"].(map[string]interface{})
					ovs, _ := fc["overrides"].([]interface{})
					if len(ovs) < 4 {
						t.Fatalf("06-efficiency piechart in %s must define 4 distinct color overrides", p)
					}
					if tgts, ok := panel["targets"].([]interface{}); ok {
						for _, rawT := range tgts {
							tm, _ := rawT.(map[string]interface{})
							sql, _ := tm["rawSql"].(string)
							if strings.Contains(sql, "SELECT 'NOA'") {
								t.Fatalf("06-efficiency piechart must not double-count NOA: %s", sql)
							}
						}
					}
				}
				if tgts, ok := panel["targets"].([]interface{}); ok {
					for _, rawT := range tgts {
						tm, _ := rawT.(map[string]interface{})
						sql, _ := tm["rawSql"].(string)
						if strings.Contains(sql, "core.") || strings.Contains(sql, "vault.") {
							t.Fatalf("dashboard %s SQL must never query core.* or vault.* directly: %s", p, sql)
						}
					}
				}
			}

			// Never allow CARTO basemaps anywhere.
			if strings.Contains(strings.ToLower(string(raw)), "carto") {
				t.Fatalf("dashboard %s must not reference CARTO basemap", p)
			}
		}
	}

	// Verify every /d/<uid> link and dataLink points to an existing dashboard UID.
	for p, d := range loaded {
		for _, lnk := range d.Links {
			if u, ok := lnk["url"].(string); ok && u != "" {
				m := linkTargetRe.FindStringSubmatch(u)
				if len(m) != 2 {
					t.Fatalf("unexpected link URL %q in %s", u, p)
				}
				if _, exists := uids[m[1]]; !exists {
					t.Fatalf("link in %s points to unknown dashboard UID %q", p, m[1])
				}
			}
		}
		raw, _ := os.ReadFile(p)
		for _, m := range linkTargetRe.FindAllStringSubmatch(string(raw), -1) {
			if _, exists := uids[m[1]]; !exists {
				t.Fatalf("dataLink/url in %s references unknown dashboard UID %q", p, m[1])
			}
		}
	}
}

func TestGrafanaDashboardsOutsideDataVolume(t *testing.T) {
	dfBytes, err := os.ReadFile(filepath.Join("..", "..", "Dockerfile.grafana"))
	if err != nil {
		t.Fatalf("read Dockerfile.grafana: %v", err)
	}
	df := string(dfBytes)
	if strings.Contains(df, "/var/lib/grafana/dashboards") {
		t.Fatal("Dockerfile.grafana must NOT place dashboards inside /var/lib/grafana (shadowed by grafana-data volume)")
	}
	if !strings.Contains(df, "/etc/grafana/dashboards") {
		t.Fatal("Dockerfile.grafana must copy dashboards to /etc/grafana/dashboards")
	}
	if !strings.Contains(df, "GF_USERS_DEFAULT_THEME=system") {
		t.Fatal("Dockerfile.grafana must set GF_USERS_DEFAULT_THEME=system for automatic light/dark switching")
	}
	if !strings.Contains(df, "GF_FEATURE_TOGGLES_ENABLE=extraThemes") {
		t.Fatal("Dockerfile.grafana must enable extraThemes feature toggle")
	}

	provBytes, err := os.ReadFile(filepath.Join("..", "..", "grafana", "provisioning", "dashboards", "dashboards.yaml"))
	if err != nil {
		t.Fatalf("read dashboards.yaml: %v", err)
	}
	prov := string(provBytes)
	if strings.Contains(prov, "/var/lib/grafana/dashboards") {
		t.Fatal("dashboards.yaml must NOT reference /var/lib/grafana/dashboards")
	}
	if !strings.Contains(prov, "/etc/grafana/dashboards/zh-CN") || !strings.Contains(prov, "/etc/grafana/dashboards/en") {
		t.Fatal("dashboards.yaml must provision both /etc/grafana/dashboards/zh-CN and /etc/grafana/dashboards/en")
	}
	if strings.Contains(prov, "disableDeletion: true") {
		t.Fatal("dashboards.yaml should set disableDeletion: false for clean upgrades")
	}
}
