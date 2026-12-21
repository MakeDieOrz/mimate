package publisher

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	ErrWebhookNotAllowed = errors.New("publisher: webhook target blocked by allowlist")
	ErrWebhookFailed     = errors.New("publisher: webhook returned non-2xx status")
)

// WebhookConfig configures an HMAC-SHA256 signed outbound webhook publisher.
// AllowedHosts is optional: when empty, LAN targets (e.g. local Home Assistant
// or Gotify) remain allowed; when non-empty, only listed hosts are permitted.
type WebhookConfig struct {
	URL          string
	Secret       string
	AllowedHosts []string
	Timeout      time.Duration
}

// WebhookPublisher sends signed read-only JSON events over HTTP(S).
type WebhookPublisher struct {
	cfg    WebhookConfig
	client *http.Client
}

// NewWebhookPublisher creates a WebhookPublisher.
func NewWebhookPublisher(cfg WebhookConfig) (*WebhookPublisher, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("publisher: invalid webhook URL")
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
			return nil, ErrWebhookNotAllowed
		}
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &WebhookPublisher{
		cfg:    cfg,
		client: &http.Client{Timeout: timeout},
	}, nil
}

// SignPayload returns the hex-encoded HMAC-SHA256 signature of payload.
func SignPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// Publish marshals and POSTs evt with X-MiMate-Signature-256 when Secret is set.
func (p *WebhookPublisher) Publish(ctx context.Context, evt Event) error {
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now().UTC()
	}
	body, err := json.Marshal(evt)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if p.cfg.Secret != "" {
		req.Header.Set("X-MiMate-Signature-256", "sha256="+SignPayload(p.cfg.Secret, body))
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: HTTP %d", ErrWebhookFailed, resp.StatusCode)
	}
	return nil
}
