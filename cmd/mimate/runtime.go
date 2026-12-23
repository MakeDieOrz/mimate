package main

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mimate/mimate/internal/collector"
	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/geo"
	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/provider/xiaomi"
	"github.com/mimate/mimate/internal/publisher"
	"github.com/mimate/mimate/internal/storage"
	"github.com/mimate/mimate/internal/web"
)

// runtimeManager coordinates zero-restart hot reloading of optional settings
// (Grafana URL, sleep-safe quiet hours, Bark/Webhook alerts, MQTT bridge, and
// Tier 1 opt-in switches) persisted in PostgreSQL.
type runtimeManager struct {
	parentCtx context.Context
	sched     *engine.SleepSafeScheduler
	xClient   *xiaomi.Client
	repo      *storage.PGRepo
	baseEnv   storage.RuntimeSettings

	mu         sync.RWMutex
	runner     *collector.Runner
	srv        *web.Server
	multiPub   *publisher.MultiPublisher
	mqttBridge *publisher.MQTTBridge
}

var _ web.SettingsManager = (*runtimeManager)(nil)

func newRuntimeManager(
	parentCtx context.Context,
	sched *engine.SleepSafeScheduler,
	xClient *xiaomi.Client,
	repo *storage.PGRepo,
	baseEnv storage.RuntimeSettings,
) *runtimeManager {
	return &runtimeManager{
		parentCtx: parentCtx,
		sched:     sched,
		xClient:   xClient,
		repo:      repo,
		baseEnv:   baseEnv,
	}
}

func (m *runtimeManager) SetRunner(r *collector.Runner) {
	m.mu.Lock()
	m.runner = r
	m.mu.Unlock()
}

func (m *runtimeManager) SetServer(s *web.Server) {
	m.mu.Lock()
	m.srv = s
	m.mu.Unlock()
}

// LoadSettings implements web.SettingsManager and always returns redacted secrets.
func (m *runtimeManager) LoadSettings(ctx context.Context) (storage.RuntimeSettings, error) {
	cfg, err := m.repo.LoadRuntimeSettings(ctx, m.baseEnv)
	if err != nil {
		return m.baseEnv.Redacted(), err
	}
	return cfg.Redacted(), nil
}

// SaveAndApplySettings persists updates to PostgreSQL and hot-applies them immediately.
func (m *runtimeManager) SaveAndApplySettings(ctx context.Context, upd storage.RuntimeSettingsUpdate) ([]string, error) {
	if err := m.repo.SaveRuntimeSettings(ctx, upd); err != nil {
		return nil, err
	}
	effective, err := m.repo.LoadRuntimeSettings(ctx, m.baseEnv)
	if err != nil {
		return nil, err
	}
	return m.Apply(effective), nil
}

// Apply hot-reloads scheduler, Grafana URL, notification publishers, and MQTT bridge.
// Non-fatal integration issues (e.g., unreachable MQTT broker) are returned as warnings.
func (m *runtimeManager) Apply(cfg storage.RuntimeSettings) []string {
	var warnings []string

	// 1. Sleep-safe scheduler (immediate effect on existing & future vehicles)
	if m.sched != nil {
		m.sched.UpdateConfig(engine.ConfigFromValues(
			cfg.QuietHours,
			cfg.SafeFallbackMinutes,
			cfg.IdleToSleepMinutes,
			cfg.SleepPendingMinutes,
		))
	}

	// 2. Grafana header link
	m.mu.RLock()
	srv := m.srv
	m.mu.RUnlock()
	if srv != nil && strings.TrimSpace(cfg.GrafanaURL) != "" {
		srv.SetGrafanaURL(strings.TrimSpace(cfg.GrafanaURL))
	}
	if srv != nil {
		srv.SetAPIToken(strings.TrimSpace(cfg.APIToken))
		srv.SetWakeToken(strings.TrimSpace(cfg.WakeToken))
	}

	// 2b. Optional OSM Nominatim reverse geocoder
	if m.repo != nil {
		if cfg.GeocodingEnabled {
			gc, gerr := geo.NewNominatimClient(cfg.NominatimURL)
			if gerr != nil {
				m.repo.SetGeocoder(nil)
				warnings = append(warnings, fmt.Sprintf("Nominatim 地址解析未启用：%v", gerr))
				slog.Warn("geocoder_disabled", "module", "runtime", "err", gerr.Error())
			} else {
				m.repo.SetGeocoder(gc)
				slog.Info("geocoder_enabled", "module", "runtime")
			}
		} else {
			m.repo.SetGeocoder(nil)
			slog.Info("geocoder_disabled", "module", "runtime", "reason", "user_disabled")
		}
	}

	// 3. Notification publishers (Webhook + Bark)
	var pubs []publisher.Publisher
	if whURL := strings.TrimSpace(cfg.WebhookURL); whURL != "" {
		whPub, werr := publisher.NewWebhookPublisher(publisher.WebhookConfig{
			URL:          whURL,
			Secret:       cfg.WebhookSecret,
			AllowedHosts: splitCSV(cfg.WebhookAllowedHosts),
			Timeout:      10 * time.Second,
		})
		if werr != nil {
			warnings = append(warnings, fmt.Sprintf("Webhook 未启用：%v", werr))
			slog.Warn("webhook_disabled", "module", "runtime", "err", werr.Error())
		} else {
			pubs = append(pubs, whPub)
			slog.Info("webhook_enabled", "module", "runtime")
		}
	}
	if barkURL := strings.TrimSpace(cfg.BarkURL); barkURL != "" {
		barkPub, berr := publisher.NewBarkPublisher(publisher.BarkConfig{
			URL:                 barkURL,
			Group:               cfg.BarkGroup,
			Sound:               cfg.BarkSound,
			Icon:                cfg.BarkIcon,
			TimeSensitiveEvents: splitCSV(cfg.BarkTimeSensitive),
			AllowedHosts:        splitCSV(cfg.BarkAllowedHosts),
			Timeout:             10 * time.Second,
		})
		if berr != nil {
			warnings = append(warnings, fmt.Sprintf("Bark 未启用：%v", berr))
			slog.Warn("bark_disabled", "module", "runtime", "err", berr.Error())
		} else {
			pubs = append(pubs, barkPub)
			slog.Info("bark_enabled", "module", "runtime")
		}
	}
	nextMulti := publisher.NewMultiPublisher(pubs...)

	// 4. MQTT bridge & Opt-In Tier 1 control guard (physical locks/windows/charge-gun unlock stay permanently forbidden)
	var nextBridge *publisher.MQTTBridge
	if broker := strings.TrimSpace(cfg.MQTTBroker); broker != "" {
		guard := xiaomi.NewControlGuard(m.xClient, xiaomi.ControlPolicy{
			EnableClimate:  cfg.EnableClimateControl,
			EnableSentry:   cfg.EnableSentryControl,
			EnableCharging: cfg.EnableChargingControl,
		})
		opts := publisher.DiscoveryOptions{
			EnableClimateControl:  cfg.EnableClimateControl,
			EnableSentryControl:   cfg.EnableSentryControl,
			EnableChargingControl: cfg.EnableChargingControl,
		}
		cmdHandler := m.makeCommandHandler(guard)
		bridge := publisher.NewMQTTBridge(publisher.MQTTConfig{
			Broker:   broker,
			Username: cfg.MQTTUsername,
			Password: cfg.MQTTPassword,
			UseTLS:   cfg.MQTTTLS,
		}, opts, cmdHandler)
		connected, running, berr := bridge.StartWithRetry(m.parentCtx)
		if !running {
			warnings = append(warnings, fmt.Sprintf("MQTT 配置无效：%v", berr))
			slog.Warn("mqtt_config_invalid", "module", "runtime", "err", berr.Error())
		} else if !connected {
			nextBridge = bridge
			warnings = append(warnings, fmt.Sprintf("MQTT 首次连接失败，后台将自动重试：%v", berr))
			slog.Warn("mqtt_initial_connect_failed_retrying", "module", "runtime", "err", berr.Error())
		} else {
			nextBridge = bridge
			slog.Info("mqtt_connected",
				"module", "runtime",
				"climate_ctrl", cfg.EnableClimateControl,
				"sentry_ctrl", cfg.EnableSentryControl,
				"charging_ctrl", cfg.EnableChargingControl,
			)
		}
	}

	// Atomically swap active publisher & MQTT bridge, closing the previous bridge after release.
	m.mu.Lock()
	oldBridge := m.mqttBridge
	m.multiPub = nextMulti
	m.mqttBridge = nextBridge
	m.mu.Unlock()

	if oldBridge != nil {
		_ = oldBridge.Close()
	}
	slog.Info("runtime_settings_applied",
		"module", "runtime",
		"quiet_hours", cfg.QuietHours,
		"webhook_enabled", strings.TrimSpace(cfg.WebhookURL) != "",
		"bark_enabled", strings.TrimSpace(cfg.BarkURL) != "",
		"mqtt_enabled", nextBridge != nil,
		"climate_ctrl", cfg.EnableClimateControl,
		"sentry_ctrl", cfg.EnableSentryControl,
		"charging_ctrl", cfg.EnableChargingControl,
		"warnings_count", len(warnings),
	)
	return warnings
}

func (m *runtimeManager) makeCommandHandler(guard *xiaomi.ControlGuard) func(context.Context, publisher.Command) error {
	return func(cctx context.Context, cmd publisher.Command) error {
		m.mu.RLock()
		runner := m.runner
		m.mu.RUnlock()
		if runner == nil {
			return nil
		}
		onVal := strings.EqualFold(cmd.Value, "ON") || strings.EqualFold(cmd.Value, "true") || cmd.Value == "1" || strings.EqualFold(cmd.Value, "auto")
		execErr := runner.ExecuteVehicleControl(cctx, cmd.VehicleID, "ha_ctrl_"+cmd.Target, func(sess provider.ServiceSession, vid string) error {
			switch cmd.Target {
			case "mode":
				return guard.SetACPower(cctx, sess, vid, onVal)
			case "temp":
				temp, terr := strconv.ParseFloat(cmd.Value, 64)
				if terr != nil {
					return terr
				}
				_, err := guard.SetTargetTemp(cctx, sess, vid, temp)
				return err
			case "defrost":
				return guard.SetDefrost(cctx, sess, vid, onVal)
			case "max_heat":
				return guard.SetMaxHeat(cctx, sess, vid, onVal)
			case "max_cool":
				return guard.SetMaxCool(cctx, sess, vid, onVal)
			case "sentry":
				return guard.SetSentryMode(cctx, sess, vid, onVal)
			case "charge_power":
				return guard.SetChargingPower(cctx, sess, vid, onVal)
			case "charge_current":
				amps, aerr := strconv.Atoi(strings.TrimSpace(cmd.Value))
				if aerr != nil {
					return aerr
				}
				_, err := guard.SetChargingCurrentA(cctx, sess, vid, amps)
				return err
			default:
				return xiaomi.ErrControlForbidden
			}
		})
		if execErr != nil {
			slog.Warn("mqtt_control_exec", "module", "runtime", "vehicle_id", cmd.VehicleID, "target", cmd.Target, "err", execErr.Error())
		} else {
			slog.Info("mqtt_control_exec", "module", "runtime", "vehicle_id", cmd.VehicleID, "target", cmd.Target, "status", "ok")
		}
		return execErr
	}
}

func (m *runtimeManager) OnEvent(evt publisher.Event) {
	m.mu.RLock()
	pub := m.multiPub
	m.mu.RUnlock()
	if pub == nil || pub.Len() == 0 {
		return
	}
	go func() {
		pctx, cancel := context.WithTimeout(m.parentCtx, 10*time.Second)
		defer cancel()
		if err := pub.Publish(pctx, evt); err != nil {
			slog.Warn("event_publish_failed", "module", "runtime", "event", evt.Type, "vehicle_id", evt.VehicleID, "err", err.Error())
		}
	}()
}

func (m *runtimeManager) OnTelemetry(v storage.VehicleRecord, snap provider.TelemetrySnapshot, cState, act string) {
	m.mu.RLock()
	bridge := m.mqttBridge
	m.mu.RUnlock()
	if bridge == nil {
		return
	}
	if err := bridge.PublishTelemetry(publisher.VehicleMeta{ID: v.ID, Name: v.DisplayName, Model: v.Model}, snap, cState, act); err != nil {
		slog.Warn("mqtt_telemetry_publish_failed", "module", "runtime", "vehicle_id", v.ID, "err", err.Error())
	}
}

func (m *runtimeManager) OnCloudExtras(v storage.VehicleRecord, extras collector.CloudExtras) {
	m.mu.RLock()
	bridge := m.mqttBridge
	m.mu.RUnlock()
	if bridge == nil {
		return
	}
	if err := bridge.PublishCloudExtras(publisher.VehicleMeta{ID: v.ID, Name: v.DisplayName, Model: v.Model}, publisher.CloudExtrasPayload{
		Maintenance:         extras.Maintenance,
		Traffic:             extras.Traffic,
		OTA:                 extras.OTA,
		SentryEvents:        extras.SentryEvents,
		HomeChargerMonthKWh: extras.HomeChargerMonthKWh,
		ADTodayKM:           extras.ADTodayKM,
		ADMonthKM:           extras.ADMonthKM,
		NextReminderDays:    extras.NextReminderDays,
		OverheadPhotoJPEG:   extras.OverheadPhotoJPEG,
	}); err != nil {
		slog.Warn("mqtt_cloud_extras_publish_failed", "module", "runtime", "vehicle_id", v.ID, "err", err.Error())
	}
}

func (m *runtimeManager) OnAuthStatus(v storage.VehicleRecord, authOK bool) {
	m.mu.RLock()
	bridge := m.mqttBridge
	m.mu.RUnlock()
	if bridge == nil {
		return
	}
	if err := bridge.PublishAuthStatus(publisher.VehicleMeta{ID: v.ID, Name: v.DisplayName, Model: v.Model}, authOK); err != nil {
		slog.Warn("mqtt_auth_publish_failed", "module", "runtime", "vehicle_id", v.ID, "err", err.Error())
	}
}

func (m *runtimeManager) HasNotifier() bool {
	m.mu.RLock()
	pub := m.multiPub
	m.mu.RUnlock()
	return pub != nil && pub.Len() > 0
}

func (m *runtimeManager) TestNotify(ctx context.Context) error {
	m.mu.RLock()
	pub := m.multiPub
	m.mu.RUnlock()
	if pub == nil || pub.Len() == 0 {
		return fmt.Errorf("no notifier configured")
	}
	return pub.Publish(ctx, publisher.Event{
		Type:      "test_notification",
		Timestamp: time.Now().UTC(),
		Payload:   map[string]interface{}{"source": "admin_ui"},
	})
}

func (m *runtimeManager) Close() {
	m.mu.Lock()
	bridge := m.mqttBridge
	m.mqttBridge = nil
	m.mu.Unlock()
	if bridge != nil {
		_ = bridge.Close()
	}
}
