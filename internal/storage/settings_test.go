package storage

import (
	"testing"
)

func TestRuntimeSettingsFromEnvAndMerge(t *testing.T) {
	t.Setenv("MIMATE_GRAFANA_URL", "http://nas:3000")
	t.Setenv("MIMATE_QUIET_HOURS", "23:00-07:00")
	t.Setenv("MIMATE_SAFE_FALLBACK_MINUTES", "30")
	t.Setenv("MIMATE_IDLE_TO_SLEEP_MINUTES", "8")
	t.Setenv("MIMATE_SLEEP_PENDING_MINUTES", "15")
	t.Setenv("MQTT_BROKER", "tcp://env-broker:1883")
	t.Setenv("MQTT_PASSWORD", "env-mqtt-pass")
	t.Setenv("MIMATE_BARK_URL", "https://api.day.app/ENV_KEY")
	t.Setenv("MIMATE_WEBHOOK_SECRET", "env-wh-secret")
	t.Setenv("MIMATE_ENABLE_CLIMATE_CONTROL", "false")
	t.Setenv("MIMATE_API_TOKEN", "env-api-tok")
	t.Setenv("MIMATE_WAKE_TOKEN", "env-wake-tok")
	t.Setenv("MIMATE_BARK_ICON", "https://example.com/icon.png")

	base := RuntimeSettingsFromEnv()
	if base.GrafanaURL != "http://nas:3000" || base.QuietHours != "23:00-07:00" || base.SafeFallbackMinutes != 30 {
		t.Fatalf("unexpected base env settings: %+v", base)
	}
	if !base.HasBarkURL || !base.HasWebhookSecret || !base.HasMQTTPassword || !base.HasAPIToken || !base.HasWakeToken {
		t.Fatalf("expected secret presence flags true on base env: %+v", base)
	}
	if base.BarkIcon != "https://example.com/icon.png" {
		t.Fatalf("expected bark icon from env, got %q", base.BarkIcon)
	}

	// DB overrides including clearing quiet_hours to empty string and clearing bark_url via tombstone.
	merged := MergeRuntimeSettings(base, map[string]string{
		"grafana_url":                    "https://grafana.example.com",
		"quiet_hours":                    "",
		"safe_fallback_minutes":          "0",
		"idle_to_sleep_minutes":          "5",
		"sleep_pending_minutes":          "10",
		"mqtt_broker":                    "tls://db-broker:8883",
		"mqtt_tls":                       "true",
		"enable_climate_control":         "true",
		"enable_sentry_control":          "false",
		"enable_charging_control":        "true",
		secretClearedPrefix + "bark_url": "1",
		"webhook_url":                    "https://hooks.example.com/notify",
	}, map[string]string{
		"mqtt_password":  "db-mqtt-pass",
		"webhook_secret": "db-wh-secret",
		"api_token":      "db-api-tok",
		"wake_token":     "db-wake-tok",
	})

	if merged.GrafanaURL != "https://grafana.example.com" {
		t.Fatalf("expected grafana_url override, got %q", merged.GrafanaURL)
	}
	if merged.QuietHours != "" || merged.SafeFallbackMinutes != 0 {
		t.Fatalf("expected quiet_hours cleared and fallback=0, got %q / %d", merged.QuietHours, merged.SafeFallbackMinutes)
	}
	if merged.MQTTBroker != "tls://db-broker:8883" || !merged.MQTTTLS || merged.MQTTPassword != "db-mqtt-pass" {
		t.Fatalf("unexpected merged MQTT settings: %+v", merged)
	}
	if !merged.EnableClimateControl || merged.EnableSentryControl || !merged.EnableChargingControl {
		t.Fatalf("unexpected Tier 1 toggles: climate=%v sentry=%v charging=%v",
			merged.EnableClimateControl, merged.EnableSentryControl, merged.EnableChargingControl)
	}
	if merged.BarkURL != "" || merged.HasBarkURL {
		t.Fatalf("expected bark_url tombstone to override env var, got %q (has=%v)", merged.BarkURL, merged.HasBarkURL)
	}
	if merged.WebhookSecret != "db-wh-secret" || !merged.HasWebhookSecret {
		t.Fatalf("expected webhook_secret override, got %q (has=%v)", merged.WebhookSecret, merged.HasWebhookSecret)
	}
	if merged.APIToken != "db-api-tok" || !merged.HasAPIToken {
		t.Fatalf("expected api_token override, got %q (has=%v)", merged.APIToken, merged.HasAPIToken)
	}
	if merged.WakeToken != "db-wake-tok" || !merged.HasWakeToken {
		t.Fatalf("expected wake_token override, got %q (has=%v)", merged.WakeToken, merged.HasWakeToken)
	}

	redacted := merged.Redacted()
	if redacted.BarkURL != "" || redacted.WebhookSecret != "" || redacted.MQTTPassword != "" || redacted.APIToken != "" || redacted.WakeToken != "" {
		t.Fatal("Redacted() leaked secret value")
	}
	if redacted.HasBarkURL || !redacted.HasWebhookSecret || !redacted.HasMQTTPassword || !redacted.HasAPIToken || !redacted.HasWakeToken {
		t.Fatalf("Redacted() lost Has* flags: bark=%v wh=%v mqtt=%v api=%v wake=%v",
			redacted.HasBarkURL, redacted.HasWebhookSecret, redacted.HasMQTTPassword, redacted.HasAPIToken, redacted.HasWakeToken)
	}

	cleared := MergeRuntimeSettings(base, map[string]string{
		secretClearedPrefix + "api_token":  "1",
		secretClearedPrefix + "wake_token": "1",
	}, nil)
	if cleared.APIToken != "" || cleared.HasAPIToken || cleared.WakeToken != "" || cleared.HasWakeToken {
		t.Fatalf("expected token tombstones to override env vars, got api=%q(%v) wake=%q(%v)",
			cleared.APIToken, cleared.HasAPIToken, cleared.WakeToken, cleared.HasWakeToken)
	}
}
