package xiaomi

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

const (
	alnumChars  = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	tailChars   = alnumChars + "-_"
	maxBodySize = 1 << 20 // 1 MiB safety cap on upstream responses
)

func isValidCookieValue(v string) bool {
	if len(v) == 0 || len(v) > 4096 {
		return false
	}
	for i := 0; i < len(v); i++ {
		b := v[i]
		if b < 0x21 || b > 0x7e {
			return false
		}
		if b == '"' || b == ';' || b == ',' || b == '\\' {
			return false
		}
	}
	return true
}

// GenerateSharedDeviceID generates a cryptographically random Xiaomi EV
// app-style deviceId ("YSFTV<8 alnum>_<2 tail chars>") for shared-account mode,
// avoiding any need to packet-capture a phone's deviceId.
func GenerateSharedDeviceID() (string, error) {
	body := make([]byte, 8)
	for i := range body {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alnumChars))))
		if err != nil {
			return "", fmt.Errorf("xiaomi: generate deviceId: %w", err)
		}
		body[i] = alnumChars[n.Int64()]
	}
	tail := make([]byte, 2)
	for i := range tail {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(tailChars))))
		if err != nil {
			return "", fmt.Errorf("xiaomi: generate deviceId tail: %w", err)
		}
		tail[i] = tailChars[n.Int64()]
	}
	return fmt.Sprintf("YSFTV%s_%s", string(body), string(tail)), nil
}

// GenerateVirtualMobileID generates a cryptographically random uppercase RFC 4122
// UUID v4 matching the 36-char mobileId format expected by Xiaomi's ICCC gateway.
func GenerateVirtualMobileID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("xiaomi: generate mobileId: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // UUID version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08X-%04X-%04X-%04X-%012X",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// GenerateAppDeviceID generates a cryptographically random 16-character
// alphanumeric deviceId matching the format emitted by Xiaomi's native
// Passport SDK (iOS/Android).
func GenerateAppDeviceID() (string, error) {
	buf := make([]byte, 16)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alnumChars))))
		if err != nil {
			return "", fmt.Errorf("xiaomi: generate app deviceId: %w", err)
		}
		buf[i] = alnumChars[n.Int64()]
	}
	return string(buf), nil
}

// RegisterDevice registers the session's virtual mobileId with Xiaomi's ICCC
// device service (IcccUserDeviceService/loginDevice) so subsequent read-only
// vehicle API requests succeed without packet-capturing a phone's mobileId.
// Headers, User-Agent, Cookie, and JSON body are all derived from the same
// DeviceProfile to match real client captures.
func (c *Client) RegisterDevice(ctx context.Context, sess provider.ServiceSession) error {
	if sess.ServiceToken == "" || sess.MobileID == "" {
		return ErrInvalidInput
	}
	prof := ProfileFor(sess.DeviceProfile)
	slog.Info("register_device_start", "module", "xiaomi_auth", "profile", prof.Name)
	var regBytes [16]byte
	if _, err := rand.Read(regBytes[:]); err != nil {
		return fmt.Errorf("xiaomi: generate placeholder regId: %w", err)
	}
	body := map[string]interface{}{
		"deviceOsType":     prof.OS,
		"bundleName":       "com.mi.car.mobile",
		"deviceOsVersion":  prof.OSVersion,
		"deviceModel":      prof.Model,
		"deviceVendor":     prof.Vendor,
		"pushType":         prof.PushType,
		"infoBoxGroups":    []string{"interact", "notice", "car", "chosen"},
		"supportDuration":  1,
		"regId":            hex.EncodeToString(regBytes[:]),
		"deviceAppVersion": prof.AppVersion,
	}
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := c.postLoginDevice(ctx, EndpointLoginDevice, sess, prof, body, &env); err != nil {
		slog.Warn("register_device_failed", "module", "xiaomi_auth", "profile", prof.Name, "err", err.Error())
		return err
	}
	if env.Code != 0 && env.Code != 200 {
		slog.Warn("register_device_failed", "module", "xiaomi_auth", "profile", prof.Name, "code", env.Code)
		return fmt.Errorf("%w: loginDevice code %d", ErrInvalidResponse, env.Code)
	}
	slog.Info("register_device_ok", "module", "xiaomi_auth", "profile", prof.Name, "code", env.Code)
	return nil
}

// ExchangePassToken trades a long-lived Xiaomi passToken + userId + deviceId
// for a short-lived iccc_app_api serviceToken via Xiaomi's STS handshake.
// It rejects untrusted hosts, redirects, and userId/cUserId mismatches.
func (c *Client) ExchangePassToken(ctx context.Context, creds provider.AccountCredentials) (provider.ServiceSession, error) {
	if !isValidCookieValue(creds.PassToken) || !isValidCookieValue(creds.UserID) || !isValidCookieValue(creds.DeviceID) {
		return provider.ServiceSession{}, ErrInvalidInput
	}

	start := time.Now()
	prof := ProfileFor(creds.DeviceProfile)
	slog.Info("sts_exchange_start", "module", "xiaomi_auth", "profile", prof.Name)
	loginURL := fmt.Sprintf("%s/pass/serviceLogin?_json=true&appName=com.mi.car.mobile&sid=%s&_locale=zh_CN", c.accountBase, ServiceID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loginURL, nil)
	if err != nil {
		return provider.ServiceSession{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", prof.PassportUA)
	req.Header.Set("Cookie", fmt.Sprintf("passToken=%s; userId=%s; deviceId=%s; sdkVersion=%s", creds.PassToken, creds.UserID, creds.DeviceID, prof.SDKVersion))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, ErrRedirectRejected) {
			slog.Warn("sts_exchange_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "service_login", "err", ErrRedirectRejected.Error())
			return provider.ServiceSession{}, ErrRedirectRejected
		}
		slog.Warn("sts_exchange_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "service_login", "err", err.Error())
		return provider.ServiceSession{}, fmt.Errorf("xiaomi: account login request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		slog.Warn("sts_service_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "http_status", resp.StatusCode, "has_notification_url", false)
		return provider.ServiceSession{}, ErrReauthRequired
	}
	if resp.StatusCode != http.StatusOK {
		slog.Warn("sts_service_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "http_status", resp.StatusCode, "has_notification_url", false)
		return provider.ServiceSession{}, fmt.Errorf("%w: account HTTP %d", ErrInvalidResponse, resp.StatusCode)
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return provider.ServiceSession{}, fmt.Errorf("%w: read body", ErrInvalidResponse)
	}
	rawBody = bytes.TrimPrefix(rawBody, []byte("&&&START&&&"))

	var payload struct {
		Code            *int        `json:"code"`
		UserID          interface{} `json:"userId"`
		CUserID         interface{} `json:"cUserId"`
		Nonce           interface{} `json:"nonce"`
		SSecurity       string      `json:"ssecurity"`
		Location        string      `json:"location"`
		NotificationURL string      `json:"notificationUrl"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		slog.Warn("sts_service_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "http_status", resp.StatusCode, "reason", "invalid_json")
		return provider.ServiceSession{}, fmt.Errorf("%w: invalid JSON", ErrInvalidResponse)
	}

	if payload.NotificationURL != "" {
		slog.Warn("sts_service_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "http_status", resp.StatusCode, "has_notification_url", true)
		return provider.ServiceSession{}, ErrReauthRequired
	}
	if payload.Code == nil {
		slog.Warn("sts_service_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "http_status", resp.StatusCode, "reason", "missing_code")
		return provider.ServiceSession{}, ErrInvalidResponse
	}
	switch *payload.Code {
	case 0:
	case 1, 401, 70016:
		slog.Warn("sts_service_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "http_status", resp.StatusCode, "code", *payload.Code, "has_notification_url", false)
		return provider.ServiceSession{}, ErrReauthRequired
	default:
		slog.Warn("sts_service_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "http_status", resp.StatusCode, "code", *payload.Code, "has_notification_url", false)
		return provider.ServiceSession{}, fmt.Errorf("%w: account code %d", ErrInvalidResponse, *payload.Code)
	}

	if payload.UserID != nil && stringifyScalar(payload.UserID) != creds.UserID {
		return provider.ServiceSession{}, ErrIdentityMismatch
	}
	accountCUserID := ""
	if payload.CUserID != nil {
		accountCUserID = stringifyScalar(payload.CUserID)
		if creds.ExpectedCUserID != "" && accountCUserID != creds.ExpectedCUserID {
			return provider.ServiceSession{}, ErrIdentityMismatch
		}
	}

	stsBase, err := c.validateSTSLocations(payload.Location)
	if err != nil {
		return provider.ServiceSession{}, err
	}
	nonceStr := stringifyScalar(payload.Nonce)
	if nonceStr == "" || !isValidCookieValue(payload.SSecurity) {
		return provider.ServiceSession{}, ErrInvalidResponse
	}

	sum := sha1.Sum([]byte(fmt.Sprintf("nonce=%s&%s", nonceStr, payload.SSecurity)))
	clientSign := base64.StdEncoding.EncodeToString(sum[:])

	q := stsBase.RawQuery
	if q != "" {
		q += "&"
	}
	stsBase.RawQuery = q + "clientSign=" + url.QueryEscape(clientSign)

	stsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, stsBase.String(), nil)
	if err != nil {
		return provider.ServiceSession{}, err
	}
	stsReq.Header.Set("User-Agent", prof.PassportUA)

	stsResp, err := c.httpClient.Do(stsReq)
	if err != nil {
		if errors.Is(err, ErrRedirectRejected) {
			return provider.ServiceSession{}, ErrRedirectRejected
		}
		return provider.ServiceSession{}, fmt.Errorf("xiaomi: STS exchange failed: %w", err)
	}
	defer stsResp.Body.Close()

	if stsResp.StatusCode != http.StatusOK {
		slog.Warn("sts_exchange_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "sts_callback", "http_status", stsResp.StatusCode)
		return provider.ServiceSession{}, fmt.Errorf("%w: STS HTTP %d", ErrInvalidResponse, stsResp.StatusCode)
	}

	cookies := parseSetCookies(stsResp.Header.Values("Set-Cookie"))
	cUserID := cookies["cUserId"]
	if cUserID == "" || !isValidCookieValue(cUserID) {
		slog.Warn("sts_exchange_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "sts_identity", "reason", "missing_cuserid")
		return provider.ServiceSession{}, ErrIdentityMismatch
	}
	if creds.ExpectedCUserID != "" && cUserID != creds.ExpectedCUserID {
		slog.Warn("sts_exchange_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "sts_identity", "reason", "cuserid_mismatch")
		return provider.ServiceSession{}, ErrIdentityMismatch
	}
	if accountCUserID != "" && accountCUserID != cUserID {
		slog.Warn("sts_exchange_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "sts_identity", "reason", "account_cuserid_mismatch")
		return provider.ServiceSession{}, ErrIdentityMismatch
	}

	tokenSet := make(map[string]struct{})
	for _, k := range []string{"serviceToken", ServiceID + "_serviceToken"} {
		if v := cookies[k]; v != "" {
			if !isValidCookieValue(v) {
				slog.Warn("sts_exchange_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "sts_token", "reason", "invalid_cookie")
				return provider.ServiceSession{}, ErrInvalidResponse
			}
			tokenSet[v] = struct{}{}
		}
	}
	if len(tokenSet) != 1 {
		slog.Warn("sts_exchange_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "sts_token", "reason", "unexpected_token_count", "count", len(tokenSet))
		return provider.ServiceSession{}, ErrInvalidResponse
	}
	var serviceToken string
	for v := range tokenSet {
		serviceToken = v
	}

	mobileID := creds.MobileID
	if mobileID == "" {
		mobileID = creds.DeviceID
	}
	slog.Info("sts_exchange_ok",
		"module", "xiaomi_auth",
		"profile", prof.Name,
		"latency_ms", time.Since(start).Milliseconds(),
	)
	return provider.ServiceSession{
		ServiceToken:  serviceToken,
		CUserID:       cUserID,
		MobileID:      mobileID,
		DeviceProfile: prof.Name,
		Ssecurity:     payload.SSecurity,
		PH:            cookies[ServiceID+"_ph"],
		SLH:           cookies[ServiceID+"_slh"],
	}, nil
}

// PassportSession retains cookies across a two-step SMS login flow.
type PassportSession struct {
	Context       string
	IdentityBase  string
	DeviceID      string
	DeviceProfile string
	passportUA    string
	DirectCreds   *provider.AccountCredentials
	client        *http.Client
}

// LoginStart initiates username/password login on account.xiaomi.com using the
// default android virtual device profile.
func (c *Client) LoginStart(ctx context.Context, username, password string) (*PassportSession, provider.LoginChallenge, error) {
	return c.LoginStartWithProfile(ctx, username, password, "", "")
}

// LoginStartWithProfile initiates username/password login on account.xiaomi.com
// with a pre-seeded deviceId and sdkVersion cookie and native Passport SDK User-Agent,
// matching the real app login flow to avoid triggering account-wide session resets.
func (c *Client) LoginStartWithProfile(ctx context.Context, username, password, deviceID, profile string) (*PassportSession, provider.LoginChallenge, error) {
	if username == "" || password == "" {
		return nil, provider.LoginChallenge{}, ErrInvalidInput
	}
	if deviceID == "" {
		gen, err := GenerateAppDeviceID()
		if err != nil {
			return nil, provider.LoginChallenge{}, err
		}
		deviceID = gen
	}
	prof := ProfileFor(profile)
	slog.Info("sms_login_start", "module", "xiaomi_auth", "profile", prof.Name)

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	if acctURL, perr := url.Parse(c.accountBase); perr == nil {
		jar.SetCookies(acctURL, []*http.Cookie{
			{Name: "deviceId", Value: deviceID, Path: "/"},
			{Name: "sdkVersion", Value: prof.SDKVersion, Path: "/"},
		})
	}
	hc := &http.Client{
		Timeout:       c.httpClient.Timeout,
		Transport:     c.httpClient.Transport,
		Jar:           jar,
		CheckRedirect: rejectRedirect,
	}

	initURL := fmt.Sprintf("%s/pass/serviceLogin?sid=%s&_json=true", c.accountBase, ServiceID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, initURL, nil)
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	req.Header.Set("User-Agent", prof.PassportUA)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	var step1 struct {
		QS       string `json:"qs"`
		Sign     string `json:"_sign"`
		Callback string `json:"callback"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("&&&START&&&")), &step1); err != nil {
		return nil, provider.LoginChallenge{}, ErrInvalidResponse
	}

	pwHash := md5.Sum([]byte(password))
	form := url.Values{
		"_json":    {"true"},
		"qs":       {step1.QS},
		"sid":      {ServiceID},
		"_sign":    {step1.Sign},
		"callback": {step1.Callback},
		"user":     {username},
		"hash":     {strings.ToUpper(hex.EncodeToString(pwHash[:]))},
	}
	authReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.accountBase+"/pass/serviceLoginAuth2", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	authReq.Header.Set("User-Agent", prof.PassportUA)
	authReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	authResp, err := hc.Do(authReq)
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	defer authResp.Body.Close()

	authBody, err := io.ReadAll(io.LimitReader(authResp.Body, maxBodySize))
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	var step2 struct {
		Code            int         `json:"code"`
		Description     string      `json:"description"`
		NotificationURL string      `json:"notificationUrl"`
		PassToken       string      `json:"passToken"`
		UserID          interface{} `json:"userId"`
		CUserID         interface{} `json:"cUserId"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(authBody, []byte("&&&START&&&")), &step2); err != nil {
		return nil, provider.LoginChallenge{}, ErrInvalidResponse
	}
	if step2.Code != 0 {
		slog.Warn("sms_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "serviceLoginAuth2", "code", step2.Code)
		return nil, provider.LoginChallenge{}, fmt.Errorf("%w: %s", ErrReauthRequired, step2.Description)
	}
	if step2.NotificationURL == "" {
		collected := parseSetCookies(authResp.Header.Values("Set-Cookie"))
		acctURL, _ := url.Parse(c.accountBase)
		passToken := step2.PassToken
		userID := stringifyScalar(step2.UserID)
		cUserID := stringifyScalar(step2.CUserID)
		if passToken == "" {
			passToken = collected["passToken"]
		}
		if userID == "" {
			userID = collected["userId"]
		}
		if cUserID == "" {
			cUserID = collected["cUserId"]
		}
		if acctURL != nil {
			for _, ck := range jar.Cookies(acctURL) {
				switch ck.Name {
				case "passToken":
					if passToken == "" {
						passToken = ck.Value
					}
				case "userId":
					if userID == "" {
						userID = ck.Value
					}
				case "cUserId":
					if cUserID == "" {
						cUserID = ck.Value
					}
				}
			}
		}
		ps := &PassportSession{
			DeviceID:      deviceID,
			DeviceProfile: prof.Name,
			passportUA:    prof.PassportUA,
			client:        hc,
		}
		if passToken != "" && userID != "" {
			ps.DirectCreds = &provider.AccountCredentials{
				PassToken:       passToken,
				UserID:          userID,
				DeviceID:        deviceID,
				DeviceProfile:   prof.Name,
				ExpectedCUserID: cUserID,
			}
		}
		slog.Info("sms_login_challenge", "module", "xiaomi_auth", "profile", prof.Name, "need_sms", false)
		return ps, provider.LoginChallenge{NeedCode: false}, nil
	}

	// Step 2b: Visit notificationUrl (up to 5 allowlisted hops) to obtain identity_session cookie.
	notifURL := step2.NotificationURL
	if strings.HasPrefix(notifURL, "/") && !strings.HasPrefix(notifURL, "//") {
		notifURL = c.accountBase + notifURL
	}
	notifHost := ""
	if nu, nerr := url.Parse(notifURL); nerr == nil {
		notifHost = strings.ToLower(nu.Hostname())
	}
	parsed, err := c.followAllowlistedGETWithUA(ctx, hc, notifURL, 5, nil, prof.PassportUA)
	if err != nil {
		slog.Warn("sms_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "notification_url", "notify_host", notifHost, "err", err.Error())
		return nil, provider.LoginChallenge{}, err
	}
	verifyCtx := parsed.Query().Get("context")
	if verifyCtx == "" {
		if orig, perr := url.Parse(notifURL); perr == nil {
			verifyCtx = orig.Query().Get("context")
		}
	}
	if verifyCtx == "" {
		return nil, provider.LoginChallenge{}, fmt.Errorf("%w: missing verification context", ErrInvalidResponse)
	}

	identityBase := c.accountBase
	if parsed != nil && parsed.Scheme != "" && parsed.Host != "" {
		candidate := parsed.Scheme + "://" + parsed.Host
		if candidate != c.accountBase {
			identityBase = candidate
			jar.SetCookies(&url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: "/"}, []*http.Cookie{
				{Name: "deviceId", Value: deviceID, Path: "/"},
				{Name: "sdkVersion", Value: prof.SDKVersion, Path: "/"},
			})
		}
	}

	// Step 2c: Warm up identity/list and verifyPhone(_flag=4) as expected by Xiaomi Passport.
	listURL := fmt.Sprintf("%s/identity/list?sid=%s&supportedMask=0&_locale=zh_CN&context=%s",
		identityBase, ServiceID, url.QueryEscape(verifyCtx))
	if err := c.drainGETWithUA(ctx, hc, listURL, prof.PassportUA); err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	vp4URL := fmt.Sprintf("%s/identity/auth/verifyPhone?_flag=4&_json=true", identityBase)
	if err := c.drainGETWithUA(ctx, hc, vp4URL, prof.PassportUA); err != nil {
		return nil, provider.LoginChallenge{}, err
	}

	// Step 2d: Request SMS verification ticket.
	sendForm := url.Values{"retry": {"0"}, "icode": {""}, "_json": {"true"}}
	sendURL := fmt.Sprintf("%s/identity/auth/sendPhoneTicket?sid=%s&context=%s&_locale=zh_CN",
		identityBase, ServiceID, url.QueryEscape(verifyCtx))
	sendReq, err := http.NewRequestWithContext(ctx, http.MethodPost, sendURL, strings.NewReader(sendForm.Encode()))
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	sendReq.Header.Set("User-Agent", prof.PassportUA)
	sendReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sendResp, err := hc.Do(sendReq)
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	defer sendResp.Body.Close()

	sendBody, err := io.ReadAll(io.LimitReader(sendResp.Body, maxBodySize))
	if err != nil {
		return nil, provider.LoginChallenge{}, err
	}
	var ticketResp struct {
		Code        int    `json:"code"`
		Desc        string `json:"desc"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(sendBody, []byte("&&&START&&&")), &ticketResp); err != nil {
		return nil, provider.LoginChallenge{}, fmt.Errorf("%w: sendPhoneTicket invalid JSON", ErrInvalidResponse)
	}
	if ticketResp.Code != 0 {
		msg := ticketResp.Desc
		if msg == "" {
			msg = ticketResp.Description
		}
		slog.Warn("sms_login_failed", "module", "xiaomi_auth", "profile", prof.Name, "step", "sendPhoneTicket", "code", ticketResp.Code)
		return nil, provider.LoginChallenge{}, fmt.Errorf("%w: SMS send failed (%d): %s", ErrReauthRequired, ticketResp.Code, msg)
	}
	slog.Info("sms_login_challenge", "module", "xiaomi_auth", "profile", prof.Name, "need_sms", true, "notify_host", notifHost)

	return &PassportSession{
		Context:       verifyCtx,
		IdentityBase:  identityBase,
		DeviceID:      deviceID,
		DeviceProfile: prof.Name,
		passportUA:    prof.PassportUA,
		client:        hc,
	}, provider.LoginChallenge{NeedCode: true, Context: verifyCtx}, nil
}

// LoginVerifySMS submits the SMS OTP code to finish login and returns account credentials.
func (c *Client) LoginVerifySMS(ctx context.Context, ps *PassportSession, code, deviceID string) (provider.AccountCredentials, error) {
	if ps == nil || ps.client == nil || code == "" {
		return provider.AccountCredentials{}, ErrInvalidInput
	}
	if ps.DeviceID != "" {
		deviceID = ps.DeviceID
	} else if deviceID == "" {
		gen, err := GenerateAppDeviceID()
		if err != nil {
			return provider.AccountCredentials{}, err
		}
		deviceID = gen
	}
	ua := ps.passportUA
	if ua == "" {
		ua = c.userAgent
	}
	profName := NormalizeDeviceProfile(ps.DeviceProfile)
	slog.Info("sms_verify_start", "module", "xiaomi_auth", "profile", profName)

	identityBase := ps.IdentityBase
	if identityBase == "" {
		identityBase = c.accountBase
	}
	verifyURL := fmt.Sprintf("%s/identity/auth/verifyPhone?_flag=8&_json=true&sid=%s&context=%s&mask=0&_locale=zh_CN",
		identityBase, ServiceID, url.QueryEscape(ps.Context))
	form := url.Values{
		"_flag":  {"8"},
		"ticket": {code},
		"trust":  {"true"},
		"_json":  {"true"},
		"ick":    {""},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, verifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return provider.AccountCredentials{}, err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := ps.client.Do(req)
	if err != nil {
		slog.Warn("sms_verify_failed", "module", "xiaomi_auth", "profile", profName, "step", "verifyPhone", "err", err.Error())
		return provider.AccountCredentials{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		slog.Warn("sms_verify_failed", "module", "xiaomi_auth", "profile", profName, "step", "read_body", "err", err.Error())
		return provider.AccountCredentials{}, err
	}
	var out struct {
		Location string `json:"location"`
	}
	_ = json.Unmarshal(bytes.TrimPrefix(body, []byte("&&&START&&&")), &out)
	loc := out.Location
	if loc == "" {
		loc = resp.Header.Get("Location")
	}
	if loc == "" {
		slog.Warn("sms_verify_failed", "module", "xiaomi_auth", "profile", profName, "step", "verifyPhone", "http_status", resp.StatusCode, "reason", "missing_location")
		return provider.AccountCredentials{}, ErrReauthRequired
	}

	collected := parseSetCookies(resp.Header.Values("Set-Cookie"))
	if _, err := c.followAllowlistedGETWithUA(ctx, ps.client, loc, 6, collected, ua); err != nil {
		slog.Warn("sms_verify_failed", "module", "xiaomi_auth", "profile", profName, "step", "follow_location", "err", err.Error())
		return provider.AccountCredentials{}, err
	}

	u, err := url.Parse(c.accountBase)
	if err != nil {
		return provider.AccountCredentials{}, err
	}
	passToken := collected["passToken"]
	userID := collected["userId"]
	cUserID := collected["cUserId"]
	cookieURLs := []*url.URL{u}
	if identityBase != c.accountBase {
		if iu, ierr := url.Parse(identityBase); ierr == nil {
			cookieURLs = append(cookieURLs, iu)
		}
	}
	for _, cu := range cookieURLs {
		for _, ck := range ps.client.Jar.Cookies(cu) {
			switch ck.Name {
			case "passToken":
				if ck.Value != "" {
					passToken = ck.Value
				}
			case "userId":
				if ck.Value != "" {
					userID = ck.Value
				}
			case "cUserId":
				if ck.Value != "" {
					cUserID = ck.Value
				}
			}
		}
	}
	if passToken == "" {
		slog.Warn("sms_verify_failed", "module", "xiaomi_auth", "profile", profName, "step", "cookies", "reason", "missing_token")
		return provider.AccountCredentials{}, ErrReauthRequired
	}
	slog.Info("sms_verify_ok", "module", "xiaomi_auth", "profile", profName)
	return provider.AccountCredentials{
		PassToken:       passToken,
		UserID:          userID,
		DeviceID:        deviceID,
		DeviceProfile:   profName,
		ExpectedCUserID: cUserID,
	}, nil
}

func (c *Client) drainGETWithUA(ctx context.Context, hc *http.Client, rawURL, ua string) error {
	u, err := c.validateAllowedURL(rawURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	if ua == "" {
		ua = c.userAgent
	}
	req.Header.Set("User-Agent", ua)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodySize))
	return nil
}

func (c *Client) followAllowlistedGETWithUA(ctx context.Context, hc *http.Client, rawURL string, maxHops int, collected map[string]string, ua string) (*url.URL, error) {
	cur := rawURL
	var lastURL *url.URL
	if ua == "" {
		ua = c.userAgent
	}
	for hop := 0; hop <= maxHops; hop++ {
		u, err := c.validateAllowedURL(cur)
		if err != nil {
			return nil, err
		}
		lastURL = u
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", ua)
		resp, err := hc.Do(req)
		if err != nil && !errors.Is(err, ErrRedirectRejected) {
			return nil, err
		}
		if resp == nil {
			return nil, ErrRedirectRejected
		}
		for k, v := range parseSetCookies(resp.Header.Values("Set-Cookie")) {
			if collected != nil && v != "" {
				collected[k] = v
			}
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodySize))
		_ = resp.Body.Close()

		nxt := resp.Header.Get("Location")
		if nxt == "" || resp.StatusCode < 300 || resp.StatusCode >= 400 {
			return lastURL, nil
		}
		if resolved, rerr := u.Parse(nxt); rerr == nil {
			cur = resolved.String()
		} else {
			return nil, ErrUntrustedHost
		}
	}
	return nil, ErrRedirectRejected
}

func parseSetCookies(values []string) map[string]string {
	out := make(map[string]string, len(values))
	for _, line := range values {
		pair := strings.TrimSpace(strings.SplitN(line, ";", 2)[0])
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		// Do not overwrite an already-captured non-empty cookie with a later empty clearing header
		// (Xiaomi's /mobile/sts returns a valid iccc_app_api_slh followed by an empty one).
		if v == "" && out[k] != "" {
			continue
		}
		out[k] = v
	}
	return out
}

func stringifyScalar(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return fmt.Sprintf("%.0f", t)
	case json.Number:
		return t.String()
	default:
		return ""
	}
}
