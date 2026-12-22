package xiaomi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

var vinRE = regexp.MustCompile(`^[A-HJ-NPR-Z0-9]{17}$`)

type rawCarItem struct {
	VID        string `json:"vid"`
	CarName    string `json:"carName"`
	CarModel   string `json:"carModel"`
	CarPlate   string `json:"carPlate"`
	VIN        string `json:"vin"`
	EncodeVIN  string `json:"encodeVin"`
	OTAVersion string `json:"otaVersion"`
}

func (c *Client) doJSON(ctx context.Context, method, baseURL, path string, query url.Values, sess provider.ServiceSession, body interface{}, extraHeaders map[string]string, out interface{}) error {
	rawURL := baseURL + path
	if len(query) > 0 {
		rawURL += "?" + query.Encode()
	}
	if _, err := c.validateAllowedURL(rawURL); err != nil {
		return err
	}

	var reader io.Reader
	if body != nil && method != http.MethodGet {
		payload, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return err
	}
	prof := ProfileFor(sess.DeviceProfile)
	for k, v := range prof.MobileHeaders() {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", prof.MobileUA)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("request-source", "app")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if sess.MobileID != "" {
		req.Header.Set("mobileid", sess.MobileID)
	}
	req.Header.Set("Cookie", buildSessionCookie(sess))
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		slog.Warn("upstream_http_error",
			"module", "xiaomi",
			"method", method,
			"path", path,
			"profile", prof.Name,
			"http_status", 0,
			"latency_ms", latency,
			"err", err.Error(),
		)
		return fmt.Errorf("xiaomi: request %s failed: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		detail := readSafeErrorDetail(resp.Body)
		slog.Warn("upstream_http_error",
			"module", "xiaomi",
			"method", method,
			"path", path,
			"profile", prof.Name,
			"http_status", resp.StatusCode,
			"latency_ms", latency,
			"detail", detail,
		)
		if detail != "" {
			return fmt.Errorf("%w: %s", ErrUnauthorized, detail)
		}
		return ErrUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		detail := readSafeErrorDetail(resp.Body)
		slog.Warn("upstream_http_error",
			"module", "xiaomi",
			"method", method,
			"path", path,
			"profile", prof.Name,
			"http_status", resp.StatusCode,
			"latency_ms", latency,
			"detail", detail,
		)
		if detail != "" {
			return fmt.Errorf("%w: %s HTTP %d (%s)", ErrInvalidResponse, path, resp.StatusCode, detail)
		}
		return fmt.Errorf("%w: %s HTTP %d", ErrInvalidResponse, path, resp.StatusCode)
	}
	slog.Debug("upstream_http_ok",
		"module", "xiaomi",
		"method", method,
		"path", path,
		"profile", prof.Name,
		"http_status", resp.StatusCode,
		"latency_ms", latency,
	)

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return fmt.Errorf("%w: read %s", ErrInvalidResponse, path)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: decode %s", ErrInvalidResponse, path)
	}
	return nil
}

func (c *Client) postMobile(ctx context.Context, path string, sess provider.ServiceSession, body interface{}, out interface{}) error {
	return c.doJSON(ctx, http.MethodPost, c.mobileBase, path, nil, sess, body, nil, out)
}

// postLoginDevice sends IcccUserDeviceService/loginDevice using headers,
// User-Agent, and minimal Cookie matching the real mobile app capture (no
// mobile_id cookie, no androidsdkversion on iOS/iPad).
func (c *Client) postLoginDevice(ctx context.Context, path string, sess provider.ServiceSession, prof DeviceProfile, body interface{}, out interface{}) error {
	rawURL := c.mobileBase + path
	if _, err := c.validateAllowedURL(rawURL); err != nil {
		return err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	for k, v := range prof.LoginDeviceHeaders() {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", prof.LoginDeviceUA)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	if sess.MobileID != "" {
		req.Header.Set("mobileid", sess.MobileID)
	}
	parts := make([]string, 0, 3)
	if sess.ServiceToken != "" {
		parts = append(parts, "serviceToken="+sess.ServiceToken)
	}
	if sess.CUserID != "" {
		parts = append(parts, "cUserId="+sess.CUserID)
	}
	if sess.MobileID != "" {
		parts = append(parts, "mobileId="+sess.MobileID)
	}
	req.Header.Set("Cookie", strings.Join(parts, ";"))

	slog.Info("login_device_http_start",
		"module", "xiaomi",
		"path", path,
		"profile", prof.Name,
	)
	start := time.Now()
	resp, err := c.httpClient.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		slog.Warn("login_device_http_failed",
			"module", "xiaomi",
			"path", path,
			"profile", prof.Name,
			"http_status", 0,
			"latency_ms", latency,
			"err", err.Error(),
		)
		return fmt.Errorf("xiaomi: request %s failed: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		detail := readSafeErrorDetail(resp.Body)
		slog.Warn("login_device_http_failed",
			"module", "xiaomi",
			"path", path,
			"profile", prof.Name,
			"http_status", resp.StatusCode,
			"latency_ms", latency,
			"detail", detail,
		)
		if detail != "" {
			return fmt.Errorf("%w: %s", ErrUnauthorized, detail)
		}
		return ErrUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		detail := readSafeErrorDetail(resp.Body)
		slog.Warn("login_device_http_failed",
			"module", "xiaomi",
			"path", path,
			"profile", prof.Name,
			"http_status", resp.StatusCode,
			"latency_ms", latency,
			"detail", detail,
		)
		if detail != "" {
			return fmt.Errorf("%w: %s HTTP %d (%s)", ErrInvalidResponse, path, resp.StatusCode, detail)
		}
		return fmt.Errorf("%w: %s HTTP %d", ErrInvalidResponse, path, resp.StatusCode)
	}
	slog.Info("login_device_http_ok",
		"module", "xiaomi",
		"path", path,
		"profile", prof.Name,
		"http_status", resp.StatusCode,
		"latency_ms", latency,
	)
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return fmt.Errorf("%w: read %s", ErrInvalidResponse, path)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: decode %s", ErrInvalidResponse, path)
	}
	return nil
}

func (c *Client) getMobile(ctx context.Context, path string, query url.Values, sess provider.ServiceSession, out interface{}) error {
	return c.doJSON(ctx, http.MethodGet, c.mobileBase, path, query, sess, nil, nil, out)
}

func (c *Client) postEVAD(ctx context.Context, path, vid string, sess provider.ServiceSession, body interface{}, out interface{}) error {
	if !strings.HasPrefix(path, "/manage/api/") {
		return ErrUntrustedHost
	}
	rawURL := c.evadBase + path
	if _, err := c.validateAllowedURL(rawURL); err != nil {
		return err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header["content-type"] = []string{"application/json"}
	req.Header["accept"] = []string{"application/json"}
	req.Header["user-agent"] = []string{"Dart/3.6 (dart:io)"}
	req.Header["cookie"] = []string{"cUserId=" + sess.CUserID + ";serviceToken=" + sess.ServiceToken}
	req.Header["sid"] = []string{ServiceID}
	req.Header["serviceid"] = []string{"idcp-manage"}
	req.Header["platform"] = []string{"ios"}
	req.Header["platformversion"] = []string{"15"}
	req.Header["version"] = []string{"v1"}
	req.Header["vid"] = []string{vid}
	req.Header["servicetoken"] = []string{sess.ServiceToken}

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		slog.Warn("upstream_http_error",
			"module", "xiaomi",
			"method", http.MethodPost,
			"path", path,
			"http_status", 0,
			"latency_ms", latency,
			"err", err.Error(),
		)
		return fmt.Errorf("xiaomi: request %s failed: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		detail := readSafeErrorDetail(resp.Body)
		slog.Warn("upstream_http_error",
			"module", "xiaomi",
			"method", http.MethodPost,
			"path", path,
			"http_status", resp.StatusCode,
			"latency_ms", latency,
			"detail", detail,
		)
		if detail != "" {
			return fmt.Errorf("%w: %s", ErrUnauthorized, detail)
		}
		return ErrUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		detail := readSafeErrorDetail(resp.Body)
		slog.Warn("upstream_http_error",
			"module", "xiaomi",
			"method", http.MethodPost,
			"path", path,
			"http_status", resp.StatusCode,
			"latency_ms", latency,
			"detail", detail,
		)
		if detail != "" {
			return fmt.Errorf("%w: %s HTTP %d (%s)", ErrInvalidResponse, path, resp.StatusCode, detail)
		}
		return fmt.Errorf("%w: %s HTTP %d", ErrInvalidResponse, path, resp.StatusCode)
	}
	slog.Debug("upstream_http_ok",
		"module", "xiaomi",
		"method", http.MethodPost,
		"path", path,
		"http_status", resp.StatusCode,
		"latency_ms", latency,
	)

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return fmt.Errorf("%w: read %s", ErrInvalidResponse, path)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: decode %s", ErrInvalidResponse, path)
	}
	return nil
}

func (c *Client) postCarshopReadOnly(ctx context.Context, path string, sess provider.ServiceSession, body interface{}, out interface{}) error {
	if !allowedCarshopPaths[path] {
		return ErrUntrustedHost
	}
	extraHeaders := map[string]string{
		"x-user-agent": "channel/car platform/carlife.ios",
	}
	return c.doJSON(ctx, http.MethodPost, c.carshopBase, path, nil, sess, body, extraHeaders, out)
}

func (c *Client) postRetailReadOnly(ctx context.Context, path string, sess provider.ServiceSession, body interface{}, out interface{}) error {
	if !allowedRetailPaths[path] {
		return ErrUntrustedHost
	}
	xua := "channel/car platform/car.ios"
	if path == EndpointServiceTodoList || path == EndpointServiceReminders {
		xua = "channel/car platform/carlife.ios"
	}
	extraHeaders := map[string]string{
		"x-user-agent": xua,
	}
	return c.doJSON(ctx, http.MethodPost, c.retailBase, path, nil, sess, body, extraHeaders, out)
}

func readSafeErrorDetail(r io.Reader) string {
	raw, err := io.ReadAll(io.LimitReader(r, 4096))
	if err != nil || len(raw) == 0 {
		return ""
	}
	var payload struct {
		Code    interface{} `json:"code"`
		Message string      `json:"message"`
		Msg     string      `json:"msg"`
		Desc    string      `json:"desc"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	var parts []string
	if payload.Code != nil {
		if codeStr := stringifyScalar(payload.Code); codeStr != "" {
			parts = append(parts, "code="+codeStr)
		}
	}
	text := payload.Message
	if text == "" {
		text = payload.Msg
	}
	if text == "" {
		text = payload.Desc
	}
	if text != "" {
		if len(text) > 120 {
			text = text[:120]
		}
		parts = append(parts, "message="+text)
	}
	return strings.Join(parts, " ")
}

func buildSessionCookie(sess provider.ServiceSession) string {
	var parts []string
	if sess.ServiceToken != "" {
		parts = append(parts, "serviceToken="+sess.ServiceToken)
	}
	if sess.CUserID != "" {
		parts = append(parts, "cUserId="+sess.CUserID)
	}
	if sess.MobileID != "" {
		parts = append(parts, "mobileId="+sess.MobileID)
		parts = append(parts, "mobile_id="+sess.MobileID)
	}
	if sess.PH != "" {
		parts = append(parts, ServiceID+"_ph="+sess.PH)
	}
	if sess.SLH != "" {
		parts = append(parts, ServiceID+"_slh="+sess.SLH)
	}
	if sess.Ssecurity != "" {
		parts = append(parts, "ssecurity="+sess.Ssecurity)
	}
	return strings.Join(parts, ";")
}

// ListVehicles calls getUserCarListV3 and merges owned + authorized shared cars.
func (c *Client) ListVehicles(ctx context.Context, sess provider.ServiceSession) ([]provider.Vehicle, error) {
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["viewList"] = []string{"SIDE_VIEW_DARK", "TOP_VIEW_DARK", "OBLIQUE_VIEW_HALF"}
	var env struct {
		Code int `json:"code"`
		Data struct {
			OwnCarList        []rawCarItem `json:"ownCarList"`
			AuthorizedCarList []rawCarItem `json:"authorizedCarList"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointCarList, sess, body, &env); err != nil {
		return nil, err
	}
	if env.Code != 0 && env.Code != 200 {
		return nil, fmt.Errorf("%w: getUserCarListV3 code %d", ErrInvalidResponse, env.Code)
	}

	seen := make(map[string]bool)
	vehicles := make([]provider.Vehicle, 0, len(env.Data.OwnCarList)+len(env.Data.AuthorizedCarList))
	appendList := func(list []rawCarItem, source string) {
		for _, item := range list {
			if item.VID == "" || seen[item.VID] {
				continue
			}
			seen[item.VID] = true
			vehicles = append(vehicles, provider.Vehicle{
				VID:             item.VID,
				Name:            item.CarName,
				Model:           item.CarModel,
				Plate:           item.CarPlate,
				VIN:             decodeVIN(item.VIN, item.EncodeVIN),
				OTAVersion:      item.OTAVersion,
				OwnershipSource: source,
			})
		}
	}
	appendList(env.Data.OwnCarList, "own")
	appendList(env.Data.AuthorizedCarList, "authorized")
	return vehicles, nil
}

func decodeVIN(plain, encoded string) string {
	if vinRE.MatchString(plain) {
		return plain
	}
	if encoded == "" {
		return ""
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	s := string(decoded)
	if !vinRE.MatchString(s) {
		return ""
	}
	return s
}
