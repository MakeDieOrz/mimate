package xiaomi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

const (
	maxQRImageBytes = 512 << 10 // 512 KiB safety cap
	lpAllowedSuffix = ".lp.account.xiaomi.com"
)

// QRLoginInit holds the server-fetched Xiaomi official QR image and long-poll URL.
type QRLoginInit struct {
	LPURL         string
	QRImagePNG    []byte
	TimeoutSec    int
	Tips          string
	DeviceID      string
	DeviceProfile string
}

func (c *Client) validateLPURL(raw string) (*url.URL, error) {
	if raw == "" || strings.ContainsAny(raw, "\\#\r\n\t ") {
		return nil, ErrUntrustedHost
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: parse error", ErrUntrustedHost)
	}
	// Allow test loopback servers matching c.accountBase.
	if acctParsed, perr := url.Parse(c.accountBase); perr == nil &&
		u.Scheme == acctParsed.Scheme &&
		strings.EqualFold(u.Host, acctParsed.Host) {
		if u.Scheme != "https" {
			return u, nil
		}
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("%w: lp scheme %q", ErrUntrustedHost, u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "lp.account.xiaomi.com" || strings.HasSuffix(host, lpAllowedSuffix) || host == DefaultAccountHost {
		return u, nil
	}
	return nil, fmt.Errorf("%w: lp host %q", ErrUntrustedHost, host)
}

// StartQRLogin requests an official Xiaomi Passport QR code for sid=iccc_app_api
// and downloads the PNG image server-side so the Admin UI can render it strictly
// under CSP `img-src 'self' data:`.
func (c *Client) StartQRLogin(ctx context.Context, deviceID, profile string) (QRLoginInit, error) {
	if deviceID == "" {
		gen, err := GenerateAppDeviceID()
		if err != nil {
			return QRLoginInit{}, err
		}
		deviceID = gen
	}
	prof := ProfileFor(profile)

	callback := url.QueryEscape(c.mobileBase + "/mobile/sts")
	initURL := fmt.Sprintf(
		"%s/longPolling/loginUrl?_group=DEFAULT&_qrsize=240&sid=%s&callback=%s&_json=true&serviceParam=%s",
		c.accountBase,
		ServiceID,
		callback,
		url.QueryEscape(`{"checkSafePhone":false}`),
	)
	if _, err := c.validateAllowedURL(initURL); err != nil {
		return QRLoginInit{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, initURL, nil)
	if err != nil {
		return QRLoginInit{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", prof.PassportUA)
	req.Header.Set("Cookie", fmt.Sprintf("deviceId=%s; sdkVersion=%s", deviceID, prof.SDKVersion))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return QRLoginInit{}, fmt.Errorf("xiaomi: QR loginUrl request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return QRLoginInit{}, fmt.Errorf("%w: QR loginUrl HTTP %d", ErrInvalidResponse, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return QRLoginInit{}, fmt.Errorf("%w: read QR loginUrl", ErrInvalidResponse)
	}
	var payload struct {
		Code        int    `json:"code"`
		Description string `json:"desc"`
		QR          string `json:"qr"`
		LP          string `json:"lp"`
		Timeout     int    `json:"timeout"`
		QRTips      string `json:"qrTips"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("&&&START&&&")), &payload); err != nil {
		return QRLoginInit{}, fmt.Errorf("%w: QR loginUrl invalid JSON", ErrInvalidResponse)
	}
	if payload.Code != 0 || payload.QR == "" || payload.LP == "" {
		return QRLoginInit{}, fmt.Errorf("%w: QR loginUrl code %d: %s", ErrInvalidResponse, payload.Code, payload.Description)
	}

	qrURL, err := c.validateAllowedURL(payload.QR)
	if err != nil {
		return QRLoginInit{}, err
	}
	lpURL, err := c.validateLPURL(payload.LP)
	if err != nil {
		return QRLoginInit{}, err
	}

	imgReq, err := http.NewRequestWithContext(ctx, http.MethodGet, qrURL.String(), nil)
	if err != nil {
		return QRLoginInit{}, err
	}
	imgReq.Header.Set("User-Agent", prof.PassportUA)
	imgResp, err := c.httpClient.Do(imgReq)
	if err != nil {
		return QRLoginInit{}, fmt.Errorf("xiaomi: QR image fetch failed: %w", err)
	}
	defer imgResp.Body.Close()
	if imgResp.StatusCode != http.StatusOK {
		return QRLoginInit{}, fmt.Errorf("%w: QR image HTTP %d", ErrInvalidResponse, imgResp.StatusCode)
	}
	pngBytes, err := io.ReadAll(io.LimitReader(imgResp.Body, maxQRImageBytes))
	if err != nil || len(pngBytes) == 0 {
		return QRLoginInit{}, fmt.Errorf("%w: empty QR image", ErrInvalidResponse)
	}

	timeout := payload.Timeout
	if timeout < 60 {
		timeout = 60
	} else if timeout > 300 {
		timeout = 300
	}

	return QRLoginInit{
		LPURL:         lpURL.String(),
		QRImagePNG:    pngBytes,
		TimeoutSec:    timeout,
		Tips:          payload.QRTips,
		DeviceID:      deviceID,
		DeviceProfile: prof.Name,
	}, nil
}

// PollQRLogin long-polls Xiaomi's official LP endpoint until the user confirms
// the QR login on their phone, ctx expires, or an upstream error occurs.
func (c *Client) PollQRLogin(ctx context.Context, init QRLoginInit) (provider.AccountCredentials, error) {
	lpURL, err := c.validateLPURL(init.LPURL)
	if err != nil {
		return provider.AccountCredentials{}, err
	}
	prof := ProfileFor(init.DeviceProfile)

	pollClient := &http.Client{
		Transport:     c.httpClient.Transport,
		Timeout:       65 * time.Second,
		CheckRedirect: rejectRedirect,
	}

	for {
		if ctx.Err() != nil {
			return provider.AccountCredentials{}, ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, lpURL.String(), nil)
		if err != nil {
			return provider.AccountCredentials{}, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", prof.PassportUA)
		req.Header.Set("Cookie", fmt.Sprintf("deviceId=%s; sdkVersion=%s", init.DeviceID, prof.SDKVersion))

		resp, err := pollClient.Do(req)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() && ctx.Err() == nil {
				continue
			}
			if ctx.Err() != nil {
				return provider.AccountCredentials{}, ctx.Err()
			}
			return provider.AccountCredentials{}, fmt.Errorf("xiaomi: QR poll failed: %w", err)
		}

		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
		cookies := parseSetCookies(resp.Header.Values("Set-Cookie"))
		_ = resp.Body.Close()
		if rerr != nil {
			return provider.AccountCredentials{}, fmt.Errorf("%w: read QR poll", ErrInvalidResponse)
		}
		if resp.StatusCode != http.StatusOK {
			return provider.AccountCredentials{}, fmt.Errorf("%w: QR poll HTTP %d", ErrInvalidResponse, resp.StatusCode)
		}

		var payload struct {
			Code        int         `json:"code"`
			Desc        string      `json:"desc"`
			Description string      `json:"description"`
			PassToken   string      `json:"passToken"`
			UserID      interface{} `json:"userId"`
			CUserID     interface{} `json:"cUserId"`
		}
		if err := json.Unmarshal(bytes.TrimPrefix(body, []byte("&&&START&&&")), &payload); err != nil {
			return provider.AccountCredentials{}, fmt.Errorf("%w: QR poll invalid JSON", ErrInvalidResponse)
		}
		if payload.Code == 70016 || payload.Code == 70022 {
			select {
			case <-ctx.Done():
				return provider.AccountCredentials{}, ctx.Err()
			case <-time.After(1 * time.Second):
				continue
			}
		}
		if payload.Code != 0 {
			msg := payload.Desc
			if msg == "" {
				msg = payload.Description
			}
			return provider.AccountCredentials{}, fmt.Errorf("%w: QR login failed (%d): %s", ErrReauthRequired, payload.Code, msg)
		}

		passToken := payload.PassToken
		if passToken == "" {
			passToken = cookies["passToken"]
		}
		userID := stringifyScalar(payload.UserID)
		if userID == "" {
			userID = cookies["userId"]
		}
		cUserID := stringifyScalar(payload.CUserID)
		if cUserID == "" {
			cUserID = cookies["cUserId"]
		}
		if passToken == "" || userID == "" {
			return provider.AccountCredentials{}, ErrReauthRequired
		}
		return provider.AccountCredentials{
			PassToken:       passToken,
			UserID:          userID,
			DeviceID:        init.DeviceID,
			DeviceProfile:   prof.Name,
			ExpectedCUserID: cUserID,
		}, nil
	}
}
