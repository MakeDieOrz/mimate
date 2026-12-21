package publisher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	ErrBarkNotAllowed = errors.New("publisher: bark target blocked by allowlist")
	ErrBarkFailed     = errors.New("publisher: bark returned non-2xx status")
)

// BarkConfig configures the native zero-dependency Bark iOS push publisher.
// URL must include the device key path or /push endpoint (e.g. https://api.day.app/<key>
// or https://bark.example.com/<key>). Never log URL directly.
type BarkConfig struct {
	URL                 string
	Group               string
	Sound               string
	Icon                string
	TimeSensitiveEvents []string
	AllowedHosts        []string
	Timeout             time.Duration
}

// BarkPayload matches the Bark HTTP JSON push API schema.
type BarkPayload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Group string `json:"group,omitempty"`
	Level string `json:"level,omitempty"`
	Sound string `json:"sound,omitempty"`
	Icon  string `json:"icon,omitempty"`
}

// BarkPublisher sends formatted read-only alert notifications directly to Bark.
type BarkPublisher struct {
	endpoint      string
	group         string
	sound         string
	icon          string
	timeSensitive map[string]bool
	client        *http.Client
}

// NewBarkPublisher validates cfg and constructs a BarkPublisher.
// Error messages intentionally omit URL/device-key values.
func NewBarkPublisher(cfg BarkConfig) (*BarkPublisher, error) {
	rawURL := strings.TrimSpace(cfg.URL)
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("publisher: invalid bark URL")
	}
	if strings.Trim(u.Path, "/") == "" {
		return nil, errors.New("publisher: bark URL must include device key path")
	}
	if len(cfg.AllowedHosts) > 0 {
		allowed := false
		host := strings.ToLower(u.Hostname())
		for _, h := range cfg.AllowedHosts {
			if strings.ToLower(strings.TrimSpace(h)) == host {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, ErrBarkNotAllowed
		}
	}

	group := strings.TrimSpace(cfg.Group)
	if group == "" {
		group = "MiMate"
	}
	tsEvents := cfg.TimeSensitiveEvents
	if len(tsEvents) == 0 {
		tsEvents = []string{"auth_expired", "sentry_event"}
	}
	tsMap := make(map[string]bool, len(tsEvents))
	for _, ev := range tsEvents {
		ev = strings.TrimSpace(ev)
		if ev != "" {
			tsMap[ev] = true
		}
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &BarkPublisher{
		endpoint:      strings.TrimRight(rawURL, "/"),
		group:         group,
		sound:         strings.TrimSpace(cfg.Sound),
		icon:          strings.TrimSpace(cfg.Icon),
		timeSensitive: tsMap,
		client:        &http.Client{Timeout: timeout},
	}, nil
}

// FormatBarkEvent renders a secret-free MiMate event into a BarkPayload.
func FormatBarkEvent(evt Event, group, sound, icon string, timeSensitive map[string]bool) BarkPayload {
	var title, body string
	switch evt.Type {
	case "auth_expired":
		title = "MiMate · 账号鉴权失效"
		body = fmt.Sprintf("账号 #%v 登录态已失效，请重新登录并更新凭据。", evt.Payload["account_id"])
	case "sentry_event":
		title = "MiMate · 哨兵模式触发"
		body = fmt.Sprintf("车辆 #%d 今日新增哨兵事件（今日 %v 次 / 累计 %v 次）。", evt.VehicleID, evt.Payload["day_count"], evt.Payload["total_count"])
	case "ota_update":
		summary := fmt.Sprint(evt.Payload["summary"])
		if evt.Payload["summary"] == nil {
			summary = ""
		}
		if runes := []rune(summary); len(runes) > 140 {
			summary = string(runes[:140])
		}
		title = "MiMate · 发现车机新版本"
		body = fmt.Sprintf("车辆 #%d 检测到版本 %v：%s", evt.VehicleID, evt.Payload["version"], summary)
	case "maintenance_due":
		title = "MiMate · 保养耗材提醒"
		pct := 0.0
		switch v := evt.Payload["remaining_pct"].(type) {
		case float64:
			pct = v
		case int:
			pct = float64(v)
		}
		body = fmt.Sprintf("车辆 #%d %v 剩余 %.1f%%，建议关注保养。", evt.VehicleID, evt.Payload["name"], pct)
	case "charging_started":
		title = "MiMate · 开始充电"
		body = fmt.Sprintf("车辆 #%d 已开始充电（SOC %v%%）。", evt.VehicleID, evt.Payload["soc_percent"])
	case "charging_completed":
		title = "MiMate · 充电结束"
		body = fmt.Sprintf("车辆 #%d 充电已结束（SOC %v%%）。", evt.VehicleID, evt.Payload["soc_percent"])
	case "test_notification":
		title = "MiMate · 告警通道测试"
		body = "告警推送测试成功，当前通道工作正常。"
	default:
		title = "MiMate · " + evt.Type
		b, _ := json.Marshal(evt.Payload)
		body = string(b)
	}

	level := "active"
	if timeSensitive[evt.Type] {
		level = "timeSensitive"
	}
	return BarkPayload{
		Title: title,
		Body:  body,
		Group: group,
		Level: level,
		Sound: sound,
		Icon:  icon,
	}
}

// Publish formats and POSTs evt as JSON to the configured Bark endpoint.
func (p *BarkPublisher) Publish(ctx context.Context, evt Event) error {
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now().UTC()
	}
	payload := FormatBarkEvent(evt, p.group, p.sound, p.icon, p.timeSensitive)
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("publisher: failed to build bark request")
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := p.client.Do(req)
	if err != nil {
		return errors.New("publisher: bark request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: HTTP %d", ErrBarkFailed, resp.StatusCode)
	}
	return nil
}
