package xiaomi

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultAccountHost = "account.xiaomi.com"
	DefaultMobileHost  = "mobile.iccc.xiaomiev.com"
	DefaultEVADHost    = "cloud.evad.xiaomi.com"
	DefaultCarshopHost = "carshop-api.retail.xiaomiev.com"
	DefaultRetailHost  = "api.retail.xiaomiev.com"
	ServiceID          = "iccc_app_api"

	EndpointLoginDevice       = "/mobile/clientbusiness/IcccUserDeviceService/loginDevice"
	EndpointCarList           = "/mobile/clientbusiness/IcccUserAuthService/getUserCarListV3"
	EndpointSub               = "/mobile/clientbusiness/IcccCarControlService/subscriptions"
	EndpointControlProperties = "/mobile/clientbusiness/IcccCarControlService/properties"
	EndpointControlActions    = "/mobile/clientbusiness/IcccCarControlService/actions"
	EndpointParkingSpot       = "/mobile/datasync/widget/parking-spot/query"
	EndpointParkingSpotV2     = "/mobile/datasync/parking-spot-number/query"

	EndpointTripList          = "/mobile/trip/list"
	EndpointTripDetail        = "/mobile/trip/detail"
	EndpointTripTrack         = "/mobile/trip/track"
	EndpointTripQueryMonths   = "/mobile/trip/queryTripMonths"
	EndpointTripMonthStats    = "/mobile/trip/queryMonthStats"
	EndpointChargeList        = "/mobile/data-stats/charging/chargeList"
	EndpointChargeQueryMonths = "/mobile/data-stats/charging/queryMonths"
	EndpointChargeMonthStats  = "/mobile/data-stats/charging/queryMonthStats"
	EndpointChargeYearStats   = "/mobile/data-stats/charging/queryYearStats"
	EndpointChargePrice       = "/mobile/data-stats/charging/chargePrice"
	EndpointHomePileList      = "/mobile/charging/pri/info/pile-list"
	EndpointHomePileInfo      = "/mobile/charging/pri/info/pile-info"
	EndpointHomePileStats     = "/mobile/charging/pri/info/charging-statistics"
	EndpointHomePileHistory   = "/mobile/charging/pri/info/charging-history"
	EndpointHomePileCarList   = "/mobile/charging/pri/info/car-list"
	EndpointPublicOrderList   = "/mobile/charging/v2/pub/app/orderList"
	EndpointStationSearch     = "/mobile/charging/v2/pub/station/search"
	EndpointStationDetail     = "/mobile/pile-info/pub/station"
	EndpointCarConfigs        = "/mobile/carconfigs/configs/get"
	EndpointOTAVersion        = "/mobile/ota-proxy/ota/version"
	EndpointOTAUpgradeDesc    = "/mobile/ota-proxy/ota/upgrade-desc"
	EndpointOTAUpgradeTask    = "/mobile/ota-proxy/ota/upgrade-task"
	EndpointSentryEventTotal  = "/mobile/sentry/eventTotal"
	EndpointParkingTime       = "/mobile/datasync/parking-time/query"
	EndpointPictureQuery      = "/mobile/datasync/picture/query"
	EndpointInboxMessages     = "/mobile/push/inbox/v2/messages"

	fdsAllowedSuffix         = ".fds.api.xiaomi.com"
	EndpointEVADPersonal     = "/manage/api/ad/getPersonalVehicleAdData"
	EndpointEVADPeriod       = "/manage/api/ad/getVehicleAdPeriodData"
	EndpointEVADOdometry     = "/manage/api/academy/getUserAdOdometry"
	EndpointMaintenancePlan  = "/mtop/carservice/maintenance/plan"
	EndpointTrafficCard      = "/mtop/service/queryTrafficCard"
	EndpointServiceTodoList  = "/mtop/service/todoList"
	EndpointServiceReminders = "/mtop/service/reminderList"
	EndpointEquityPackages   = "/mtop/carservice/equity/getAppPackageList"

	defaultUserAgent = "Mozilla/5.0 (Linux; Android 16; 2509FPN0BC) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36"
)

var allowedCarshopPaths = map[string]bool{
	EndpointMaintenancePlan: true,
}

var allowedRetailPaths = map[string]bool{
	EndpointTrafficCard:      true,
	EndpointServiceTodoList:  true,
	EndpointServiceReminders: true,
	EndpointEquityPackages:   true,
}

var (
	ErrRedirectRejected = errors.New("xiaomi: HTTP redirect rejected")
	ErrUntrustedHost    = errors.New("xiaomi: untrusted upstream host")
	ErrUnauthorized     = errors.New("xiaomi: unauthorized (401)")
	ErrIdentityMismatch = errors.New("xiaomi: account identity mismatch during token renewal")
	ErrReauthRequired   = errors.New("xiaomi: reauthorization required")
	ErrInvalidResponse  = errors.New("xiaomi: invalid upstream response")
	ErrInvalidInput     = errors.New("xiaomi: invalid input parameter")
)

// Client talks strictly to read-only Xiaomi account and EV status endpoints.
// It enforces system TLS verification, exact HTTPS host allowlists, and rejects
// all HTTP redirects to prevent credential leakage.
type Client struct {
	httpClient   *http.Client
	accountBase  string
	mobileBase   string
	evadBase     string
	carshopBase  string
	retailBase   string
	fdsTestBase  string
	allowedHosts map[string]bool
	userAgent    string
	deviceHeader map[string]string
}

// Option customizes a Client (used primarily for unit tests with httptest.Server).
type Option func(*Client)

// WithHTTPClient overrides the underlying HTTP client.
// Production code must rely on the hardened default client.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			clone := *hc
			clone.CheckRedirect = rejectRedirect
			c.httpClient = &clone
		}
	}
}

// WithBaseURLs overrides account and mobile base URLs and updates the allowlist
// strictly to those URLs' hosts (for unit testing only).
func WithBaseURLs(accountURL, mobileURL string) Option {
	return func(c *Client) {
		c.accountBase = strings.TrimRight(accountURL, "/")
		c.mobileBase = strings.TrimRight(mobileURL, "/")
		c.allowedHosts = make(map[string]bool)
		if u, err := url.Parse(c.accountBase); err == nil && u.Host != "" {
			c.allowedHosts[strings.ToLower(u.Host)] = true
		}
		if u, err := url.Parse(c.mobileBase); err == nil && u.Host != "" {
			c.allowedHosts[strings.ToLower(u.Host)] = true
		}
	}
}

// WithExtraBaseURLs overrides EVAD, carshop, and retail base URLs and registers
// their hosts in the allowlist (for unit testing only).
func WithExtraBaseURLs(evadURL, carshopURL, retailURL string) Option {
	return func(c *Client) {
		register := func(raw string, target *string) {
			if raw == "" {
				return
			}
			trimmed := strings.TrimRight(raw, "/")
			*target = trimmed
			if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
				c.allowedHosts[strings.ToLower(u.Host)] = true
			}
		}
		register(evadURL, &c.evadBase)
		register(carshopURL, &c.carshopBase)
		register(retailURL, &c.retailBase)
	}
}

// WithFDSTestURL allows a specific httptest server base URL for parking photo download tests.
func WithFDSTestURL(raw string) Option {
	return func(c *Client) {
		c.fdsTestBase = strings.TrimRight(raw, "/")
	}
}

func (c *Client) validateFDSURL(raw string) (*url.URL, error) {
	if raw == "" || strings.ContainsAny(raw, "\\#\r\n\t ") {
		return nil, ErrUntrustedHost
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: parse error", ErrUntrustedHost)
	}
	if c.fdsTestBase != "" {
		if tb, terr := url.Parse(c.fdsTestBase); terr == nil && strings.EqualFold(u.Host, tb.Host) && u.Scheme == tb.Scheme {
			return u, nil
		}
	}
	if u.Scheme != "https" {
		return nil, ErrUntrustedHost
	}
	host := strings.ToLower(u.Hostname())
	if len(host) <= len(fdsAllowedSuffix) || !strings.HasSuffix(host, fdsAllowedSuffix) {
		return nil, ErrUntrustedHost
	}
	return u, nil
}

// NewClient constructs a hardened read-only Xiaomi EV API client.
func NewClient(opts ...Option) *Client {
	hc := &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: rejectRedirect,
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     60 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}
	c := &Client{
		httpClient:  hc,
		accountBase: "https://" + DefaultAccountHost,
		mobileBase:  "https://" + DefaultMobileHost,
		evadBase:    "https://" + DefaultEVADHost,
		carshopBase: "https://" + DefaultCarshopHost,
		retailBase:  "https://" + DefaultRetailHost,
		allowedHosts: map[string]bool{
			DefaultAccountHost:       true,
			"cn.account.xiaomi.com":  true,
			"api.account.xiaomi.com": true,
			"fe.account.xiaomi.com":  true,
			"id.mi.com":              true,
			"verify.sec.xiaomi.com":  true,
			DefaultMobileHost:        true,
			DefaultEVADHost:          true,
			DefaultCarshopHost:       true,
			DefaultRetailHost:        true,
		},
		userAgent: defaultUserAgent,
		deviceHeader: map[string]string{
			"deviceappversioncode": "26072022",
			"deviceappversionname": "2.7.0",
			"deviceappversion":     "2.7.0",
			"deviceostype":         "android",
			"androidsdkversion":    "36",
			"accept-language":      "zh-CN",
			"devicevendor":         "Xiaomi",
			"devicemodel":          "2509FPN0BC",
			"deviceosversion":      "BP2A.250605.031.A3",
			"devicereleasechannel": "1",
			"devicepackagetype":    "1",
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func rejectRedirect(_ *http.Request, _ []*http.Request) error {
	return ErrRedirectRejected
}

func (c *Client) validateAllowedURL(raw string) (*url.URL, error) {
	if raw == "" || strings.ContainsAny(raw, "\\\r\n\t ") {
		return nil, ErrUntrustedHost
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: parse error", ErrUntrustedHost)
	}
	// Strip URL fragments (never transmitted over HTTP, used by Xiaomi Passport SPA notificationUrl routes).
	u.Fragment = ""
	host := strings.ToLower(u.Host)
	hostNoPort := strings.ToLower(u.Hostname())
	allowed := c.allowedHosts[host] || c.allowedHosts[hostNoPort]
	if !allowed {
		return nil, fmt.Errorf("%w: host %q", ErrUntrustedHost, hostNoPort)
	}
	if u.Scheme != "https" {
		// Allow non-HTTPS only when the target host matches an explicitly injected test base URL scheme.
		matched := false
		for _, base := range []string{c.accountBase, c.mobileBase, c.evadBase, c.carshopBase, c.retailBase} {
			if base == "" {
				continue
			}
			if parsed, perr := url.Parse(base); perr == nil && strings.EqualFold(u.Host, parsed.Host) && u.Scheme == parsed.Scheme {
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("%w: scheme %q", ErrUntrustedHost, u.Scheme)
		}
	}
	if !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return nil, fmt.Errorf("%w: invalid path", ErrUntrustedHost)
	}
	return u, nil
}

func (c *Client) validateSTSLocations(raw string) (*url.URL, error) {
	if raw == "" || strings.ContainsAny(raw, "\\#\r\n\t ") {
		return nil, ErrUntrustedHost
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: parse error", ErrUntrustedHost)
	}
	// Production enforces HTTPS strictly; tests using httptest.Server may use http on an allowlisted loopback host.
	if u.Scheme != "https" {
		mobileParsed, perr := url.Parse(c.mobileBase)
		if perr != nil || u.Scheme != mobileParsed.Scheme {
			return nil, ErrUntrustedHost
		}
	}
	host := strings.ToLower(u.Host)
	mobileParsed, err := url.Parse(c.mobileBase)
	if err != nil {
		return nil, ErrUntrustedHost
	}
	expectedHost := strings.ToLower(mobileParsed.Host)
	if host != expectedHost && host != expectedHost+":443" {
		return nil, ErrUntrustedHost
	}
	if !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return nil, ErrUntrustedHost
	}
	for k := range u.Query() {
		if k == "clientSign" {
			return nil, ErrUntrustedHost
		}
	}
	return u, nil
}
