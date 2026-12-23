package storage

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/mimate/mimate/internal/geo"
	"github.com/mimate/mimate/internal/vault"
)

// RuntimeSettings holds optional, hot-reloadable configuration managed via the
// Web Admin UI (persisted in PostgreSQL core.app_settings and vault.app_secrets)
// with environment variables serving as baseline defaults.
type RuntimeSettings struct {
	// Basic UI links
	GrafanaURL string

	// OpenStreetMap Nominatim reverse geocoding (privacy-safe coordinate lookup)
	GeocodingEnabled bool
	NominatimURL     string

	// Sleep-safe scheduler tuning (CST / UTC+8)
	QuietHours          string
	SafeFallbackMinutes int
	IdleToSleepMinutes  int
	SleepPendingMinutes int

	// Home Assistant MQTT discovery & Tier 1 opt-in controls
	MQTTBroker            string
	MQTTUsername          string
	MQTTPassword          string // secret (never rendered in HTML)
	MQTTTLS               bool
	EnableClimateControl  bool
	EnableSentryControl   bool
	EnableChargingControl bool

	// Read-only REST API / HACS integration / MCP Bearer token
	APIToken string // secret (never rendered in HTML)

	// Independent Wake-Hint Bearer token (never falls back to APIToken)
	WakeToken string // secret (never rendered in HTML)

	// Bark iOS push alerts
	BarkURL           string // secret: contains device key (never rendered in HTML)
	BarkGroup         string
	BarkSound         string
	BarkIcon          string
	BarkTimeSensitive string
	BarkAllowedHosts  string

	// Outbound HMAC-SHA256 Webhook alerts
	WebhookURL          string
	WebhookSecret       string // secret (never rendered in HTML)
	WebhookAllowedHosts string

	// Masked presence indicators populated for safe Web UI display
	HasBarkURL       bool
	HasWebhookSecret bool
	HasMQTTPassword  bool
	HasAPIToken      bool
	HasWakeToken     bool
}

// RuntimeSettingsUpdate carries a settings update plus explicit clear flags
// so blank password inputs preserve existing secrets without accidental wipes.
type RuntimeSettingsUpdate struct {
	Settings           RuntimeSettings
	ClearBarkURL       bool
	ClearWebhookSecret bool
	ClearMQTTPassword  bool
	ClearAPIToken      bool
	ClearWakeToken     bool
}

// Redacted returns a copy with all secret values removed while preserving Has* flags.
func (s RuntimeSettings) Redacted() RuntimeSettings {
	s.HasBarkURL = s.HasBarkURL || strings.TrimSpace(s.BarkURL) != ""
	s.HasWebhookSecret = s.HasWebhookSecret || strings.TrimSpace(s.WebhookSecret) != ""
	s.HasMQTTPassword = s.HasMQTTPassword || strings.TrimSpace(s.MQTTPassword) != ""
	s.HasAPIToken = s.HasAPIToken || strings.TrimSpace(s.APIToken) != ""
	s.HasWakeToken = s.HasWakeToken || strings.TrimSpace(s.WakeToken) != ""
	s.BarkURL = ""
	s.WebhookSecret = ""
	s.MQTTPassword = ""
	s.APIToken = ""
	s.WakeToken = ""
	return s
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func envBool(key string) bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(key)), "true")
}

func envIntDefault(key string, def int, allowZero bool) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if allowZero && v >= 0 {
		return v
	}
	if !allowZero && v > 0 {
		return v
	}
	return def
}

// RuntimeSettingsFromEnv builds baseline defaults from environment variables.
func RuntimeSettingsFromEnv() RuntimeSettings {
	grafanaURL := strings.TrimSpace(os.Getenv("MIMATE_GRAFANA_URL"))
	if grafanaURL == "" {
		grafanaURL = "http://127.0.0.1:3000"
	}
	geocodingEnabled := true
	if raw := strings.ToLower(strings.TrimSpace(os.Getenv("MIMATE_GEOCODING_ENABLED"))); raw == "false" || raw == "0" || raw == "off" || raw == "no" {
		geocodingEnabled = false
	}
	nominatimURL := strings.TrimSpace(os.Getenv("MIMATE_NOMINATIM_URL"))
	if nominatimURL == "" {
		nominatimURL = geo.DefaultNominatimURL
	}
	barkGroup := strings.TrimSpace(os.Getenv("MIMATE_BARK_GROUP"))
	if barkGroup == "" {
		barkGroup = "MiMate"
	}
	barkTS := strings.TrimSpace(os.Getenv("MIMATE_BARK_TIME_SENSITIVE"))
	if barkTS == "" {
		barkTS = "auth_expired,sentry_event"
	}
	s := RuntimeSettings{
		GrafanaURL:            grafanaURL,
		GeocodingEnabled:      geocodingEnabled,
		NominatimURL:          nominatimURL,
		QuietHours:            strings.TrimSpace(os.Getenv("MIMATE_QUIET_HOURS")),
		SafeFallbackMinutes:   envIntDefault("MIMATE_SAFE_FALLBACK_MINUTES", 5, true),
		IdleToSleepMinutes:    envIntDefault("MIMATE_IDLE_TO_SLEEP_MINUTES", 5, false),
		SleepPendingMinutes:   envIntDefault("MIMATE_SLEEP_PENDING_MINUTES", 12, false),
		MQTTBroker:            firstNonEmptyEnv("MQTT_BROKER", "MQTT_HOST"),
		MQTTUsername:          strings.TrimSpace(os.Getenv("MQTT_USERNAME")),
		MQTTPassword:          os.Getenv("MQTT_PASSWORD"),
		MQTTTLS:               envBool("MQTT_TLS"),
		EnableClimateControl:  envBool("MIMATE_ENABLE_CLIMATE_CONTROL"),
		EnableSentryControl:   envBool("MIMATE_ENABLE_SENTRY_CONTROL"),
		EnableChargingControl: envBool("MIMATE_ENABLE_CHARGING_CONTROL"),
		BarkURL:               strings.TrimSpace(os.Getenv("MIMATE_BARK_URL")),
		BarkGroup:             barkGroup,
		BarkSound:             strings.TrimSpace(os.Getenv("MIMATE_BARK_SOUND")),
		BarkIcon:              strings.TrimSpace(os.Getenv("MIMATE_BARK_ICON")),
		BarkTimeSensitive:     barkTS,
		BarkAllowedHosts:      strings.TrimSpace(os.Getenv("MIMATE_BARK_ALLOWED_HOSTS")),
		WebhookURL:            strings.TrimSpace(os.Getenv("MIMATE_WEBHOOK_URL")),
		WebhookSecret:         os.Getenv("MIMATE_WEBHOOK_SECRET"),
		WebhookAllowedHosts:   strings.TrimSpace(os.Getenv("MIMATE_WEBHOOK_ALLOWED_HOSTS")),
		APIToken:              strings.TrimSpace(os.Getenv("MIMATE_API_TOKEN")),
		WakeToken:             strings.TrimSpace(os.Getenv("MIMATE_WAKE_TOKEN")),
	}
	s.HasBarkURL = s.BarkURL != ""
	s.HasWebhookSecret = s.WebhookSecret != ""
	s.HasMQTTPassword = s.MQTTPassword != ""
	s.HasAPIToken = s.APIToken != ""
	s.HasWakeToken = s.WakeToken != ""
	return s
}

func parseSettingBool(val string) bool {
	v := strings.ToLower(strings.TrimSpace(val))
	return v == "true" || v == "1" || v == "on" || v == "yes"
}

func formatSettingBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

const (
	secretKeyBarkURL       = "bark_url"
	secretKeyWebhookSecret = "webhook_secret"
	secretKeyMQTTPassword  = "mqtt_password"
	secretKeyAPIToken      = "api_token"
	secretKeyWakeToken     = "wake_token"
	secretClearedPrefix    = "secret_cleared:"
)

func appSecretAAD(key string) []byte {
	return []byte("app_secret:" + key)
}

// MergeRuntimeSettings overlays persisted DB plain settings and decrypted secrets
// on top of env-var baseline defaults. Present keys in plain override base even when empty.
func MergeRuntimeSettings(base RuntimeSettings, plain, secrets map[string]string) RuntimeSettings {
	out := base
	if v, ok := plain["grafana_url"]; ok && strings.TrimSpace(v) != "" {
		out.GrafanaURL = strings.TrimSpace(v)
	}
	if v, ok := plain["geocoding_enabled"]; ok {
		out.GeocodingEnabled = parseSettingBool(v)
	}
	if v, ok := plain["nominatim_url"]; ok && strings.TrimSpace(v) != "" {
		out.NominatimURL = strings.TrimSpace(v)
	}
	if v, ok := plain["quiet_hours"]; ok {
		out.QuietHours = strings.TrimSpace(v)
	}
	if v, ok := plain["safe_fallback_minutes"]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
			out.SafeFallbackMinutes = n
		}
	}
	if v, ok := plain["idle_to_sleep_minutes"]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			out.IdleToSleepMinutes = n
		}
	}
	if v, ok := plain["sleep_pending_minutes"]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			out.SleepPendingMinutes = n
		}
	}
	if v, ok := plain["mqtt_broker"]; ok {
		out.MQTTBroker = strings.TrimSpace(v)
	}
	if v, ok := plain["mqtt_username"]; ok {
		out.MQTTUsername = strings.TrimSpace(v)
	}
	if v, ok := plain["mqtt_tls"]; ok {
		out.MQTTTLS = parseSettingBool(v)
	}
	if v, ok := plain["enable_climate_control"]; ok {
		out.EnableClimateControl = parseSettingBool(v)
	}
	if v, ok := plain["enable_sentry_control"]; ok {
		out.EnableSentryControl = parseSettingBool(v)
	}
	if v, ok := plain["enable_charging_control"]; ok {
		out.EnableChargingControl = parseSettingBool(v)
	}
	if v, ok := plain["bark_group"]; ok {
		out.BarkGroup = strings.TrimSpace(v)
	}
	if v, ok := plain["bark_sound"]; ok {
		out.BarkSound = strings.TrimSpace(v)
	}
	if v, ok := plain["bark_icon"]; ok {
		out.BarkIcon = strings.TrimSpace(v)
	}
	if v, ok := plain["bark_time_sensitive"]; ok {
		out.BarkTimeSensitive = strings.TrimSpace(v)
	}
	if v, ok := plain["bark_allowed_hosts"]; ok {
		out.BarkAllowedHosts = strings.TrimSpace(v)
	}
	if v, ok := plain["webhook_url"]; ok {
		out.WebhookURL = strings.TrimSpace(v)
	}
	if v, ok := plain["webhook_allowed_hosts"]; ok {
		out.WebhookAllowedHosts = strings.TrimSpace(v)
	}

	// Secret overlays with explicit clear tombstones so env vars do not resurrect cleared secrets.
	if plain[secretClearedPrefix+secretKeyBarkURL] == "1" {
		out.BarkURL = ""
	} else if v, ok := secrets[secretKeyBarkURL]; ok {
		out.BarkURL = strings.TrimSpace(v)
	}
	if plain[secretClearedPrefix+secretKeyWebhookSecret] == "1" {
		out.WebhookSecret = ""
	} else if v, ok := secrets[secretKeyWebhookSecret]; ok {
		out.WebhookSecret = v
	}
	if plain[secretClearedPrefix+secretKeyMQTTPassword] == "1" {
		out.MQTTPassword = ""
	} else if v, ok := secrets[secretKeyMQTTPassword]; ok {
		out.MQTTPassword = v
	}
	if plain[secretClearedPrefix+secretKeyAPIToken] == "1" {
		out.APIToken = ""
	} else if v, ok := secrets[secretKeyAPIToken]; ok {
		out.APIToken = strings.TrimSpace(v)
	}
	if plain[secretClearedPrefix+secretKeyWakeToken] == "1" {
		out.WakeToken = ""
	} else if v, ok := secrets[secretKeyWakeToken]; ok {
		out.WakeToken = strings.TrimSpace(v)
	}

	out.HasBarkURL = strings.TrimSpace(out.BarkURL) != ""
	out.HasWebhookSecret = strings.TrimSpace(out.WebhookSecret) != ""
	out.HasMQTTPassword = strings.TrimSpace(out.MQTTPassword) != ""
	out.HasAPIToken = strings.TrimSpace(out.APIToken) != ""
	out.HasWakeToken = strings.TrimSpace(out.WakeToken) != ""
	return out
}

// LoadRuntimeSettings reads core.app_settings and decrypts vault.app_secrets,
// overlaying them on top of baseEnv.
func (r *PGRepo) LoadRuntimeSettings(ctx context.Context, baseEnv RuntimeSettings) (RuntimeSettings, error) {
	plain := make(map[string]string)
	rows, err := r.pool.Query(ctx, `SELECT key, value FROM core.app_settings`)
	if err != nil {
		return baseEnv, err
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return baseEnv, err
		}
		plain[k] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return baseEnv, err
	}

	secrets := make(map[string]string)
	if r.kr != nil {
		srows, serr := r.pool.Query(ctx, `SELECT key, key_id, alg, nonce, ciphertext FROM vault.app_secrets`)
		if serr != nil {
			return baseEnv, serr
		}
		for srows.Next() {
			var k string
			var env vault.Envelope
			if err := srows.Scan(&k, &env.KeyID, &env.Alg, &env.Nonce, &env.Ciphertext); err != nil {
				srows.Close()
				return baseEnv, err
			}
			pt, derr := r.kr.Decrypt(env, appSecretAAD(k))
			if derr != nil {
				srows.Close()
				return baseEnv, fmt.Errorf("storage: decrypt app secret %q: %w", k, derr)
			}
			secrets[k] = string(pt)
		}
		srows.Close()
		if err := srows.Err(); err != nil {
			return baseEnv, err
		}
	}

	return MergeRuntimeSettings(baseEnv, plain, secrets), nil
}

// SaveRuntimeSettings atomically persists non-secret settings to core.app_settings
// and encrypted secrets to vault.app_secrets.
func (r *PGRepo) SaveRuntimeSettings(ctx context.Context, upd RuntimeSettingsUpdate) error {
	s := upd.Settings
	if s.IdleToSleepMinutes <= 0 {
		s.IdleToSleepMinutes = 5
	}
	if s.SleepPendingMinutes <= 0 {
		s.SleepPendingMinutes = 12
	}
	if s.SafeFallbackMinutes < 0 {
		s.SafeFallbackMinutes = 0
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	nominatimURL := strings.TrimSpace(s.NominatimURL)
	if nominatimURL == "" {
		nominatimURL = geo.DefaultNominatimURL
	}
	plainKV := map[string]string{
		"grafana_url":             strings.TrimSpace(s.GrafanaURL),
		"geocoding_enabled":       formatSettingBool(s.GeocodingEnabled),
		"nominatim_url":           nominatimURL,
		"quiet_hours":             strings.TrimSpace(s.QuietHours),
		"safe_fallback_minutes":   strconv.Itoa(s.SafeFallbackMinutes),
		"idle_to_sleep_minutes":   strconv.Itoa(s.IdleToSleepMinutes),
		"sleep_pending_minutes":   strconv.Itoa(s.SleepPendingMinutes),
		"mqtt_broker":             strings.TrimSpace(s.MQTTBroker),
		"mqtt_username":           strings.TrimSpace(s.MQTTUsername),
		"mqtt_tls":                formatSettingBool(s.MQTTTLS),
		"enable_climate_control":  formatSettingBool(s.EnableClimateControl),
		"enable_sentry_control":   formatSettingBool(s.EnableSentryControl),
		"enable_charging_control": formatSettingBool(s.EnableChargingControl),
		"bark_group":              strings.TrimSpace(s.BarkGroup),
		"bark_sound":              strings.TrimSpace(s.BarkSound),
		"bark_icon":               strings.TrimSpace(s.BarkIcon),
		"bark_time_sensitive":     strings.TrimSpace(s.BarkTimeSensitive),
		"bark_allowed_hosts":      strings.TrimSpace(s.BarkAllowedHosts),
		"webhook_url":             strings.TrimSpace(s.WebhookURL),
		"webhook_allowed_hosts":   strings.TrimSpace(s.WebhookAllowedHosts),
	}

	for k, v := range plainKV {
		if _, err := tx.Exec(ctx, `
			INSERT INTO core.app_settings (key, value, updated_at)
			VALUES ($1, $2, now())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`,
			k, v); err != nil {
			return err
		}
	}

	type secretUpdate struct {
		key   string
		val   string
		clear bool
	}
	secretUpdates := []secretUpdate{
		{key: secretKeyBarkURL, val: strings.TrimSpace(s.BarkURL), clear: upd.ClearBarkURL},
		{key: secretKeyWebhookSecret, val: s.WebhookSecret, clear: upd.ClearWebhookSecret},
		{key: secretKeyMQTTPassword, val: s.MQTTPassword, clear: upd.ClearMQTTPassword},
		{key: secretKeyAPIToken, val: strings.TrimSpace(s.APIToken), clear: upd.ClearAPIToken},
		{key: secretKeyWakeToken, val: strings.TrimSpace(s.WakeToken), clear: upd.ClearWakeToken},
	}

	for _, su := range secretUpdates {
		if su.clear {
			if _, err := tx.Exec(ctx, `DELETE FROM vault.app_secrets WHERE key = $1`, su.key); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO core.app_settings (key, value, updated_at)
				VALUES ($1, '1', now())
				ON CONFLICT (key) DO UPDATE SET value = '1', updated_at = now()`,
				secretClearedPrefix+su.key); err != nil {
				return err
			}
			continue
		}
		if su.val == "" {
			// Blank input without explicit clear preserves existing secret.
			continue
		}
		if r.kr == nil {
			return vault.ErrNoKeys
		}
		env, err := r.kr.Encrypt([]byte(su.val), appSecretAAD(su.key))
		if err != nil {
			return fmt.Errorf("storage: encrypt app secret %q: %w", su.key, err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO vault.app_secrets (key, key_id, alg, nonce, ciphertext, rotated_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, now(), now())
			ON CONFLICT (key) DO UPDATE SET
				key_id = EXCLUDED.key_id,
				alg = EXCLUDED.alg,
				nonce = EXCLUDED.nonce,
				ciphertext = EXCLUDED.ciphertext,
				rotated_at = now(),
				updated_at = now()`,
			su.key, env.KeyID, env.Alg, env.Nonce, env.Ciphertext); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM core.app_settings WHERE key = $1`, secretClearedPrefix+su.key); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}
