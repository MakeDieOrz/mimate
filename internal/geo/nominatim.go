package geo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultNominatimURL is the public OpenStreetMap Nominatim endpoint.
	DefaultNominatimURL = "https://nominatim.openstreetmap.org"
	defaultUserAgent    = "MiMate-EV-Logger/0.20 (+https://github.com/MakeDieOrz/mimate)"
	defaultMinInterval  = 1100 * time.Millisecond
	maxNominatimBody    = 256 << 10
)

// ResolvedAddress holds a normalized, privacy-safe reverse-geocoded place label.
type ResolvedAddress struct {
	GridKey     string `json:"grid_key"`
	DisplayName string `json:"display_name"`
	ShortName   string `json:"short_name"`
	Province    string `json:"province"`
	City        string `json:"city"`
	District    string `json:"district"`
	Road        string `json:"road"`
	POIName     string `json:"poi_name"`
	Source      string `json:"source"`
}

// GridKey buckets WGS-84 coordinates into ~110m cells (0.001°) for cache reuse.
func GridKey(lat, lon float64) string {
	return fmt.Sprintf("%.3f,%.3f", lat, lon)
}

// NominatimClient queries an OpenStreetMap Nominatim server with strict rate limiting
// (>= 1.1s between outbound calls) and HTTPS validation for public hosts.
type NominatimClient struct {
	baseURL     string
	httpClient  *http.Client
	userAgent   string
	minInterval time.Duration

	mu      sync.Mutex
	lastReq time.Time
}

// NominatimOption customizes a NominatimClient.
type NominatimOption func(*NominatimClient)

// WithMinInterval overrides the minimum spacing between outbound requests (used in unit tests).
func WithMinInterval(d time.Duration) NominatimOption {
	return func(c *NominatimClient) {
		if d >= 0 {
			c.minInterval = d
		}
	}
}

// NewNominatimClient validates baseURL and builds a rate-limited Nominatim client.
// Empty baseURL defaults to https://nominatim.openstreetmap.org.
// Plain HTTP is permitted only for loopback or RFC1918 private self-hosted instances.
func NewNominatimClient(baseURL string, opts ...NominatimOption) (*NominatimClient, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		raw = DefaultNominatimURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("geo: invalid nominatim URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		// allowed everywhere
	case "http":
		if !isLoopbackOrPrivateHost(u.Hostname()) {
			return nil, fmt.Errorf("geo: nominatim HTTP is only allowed for loopback or private hosts")
		}
	default:
		return nil, fmt.Errorf("geo: unsupported nominatim URL scheme %q", u.Scheme)
	}
	c := &NominatimClient{
		baseURL: strings.TrimRight(raw, "/"),
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return errors.New("geo: nominatim redirect rejected")
			},
		},
		userAgent:   defaultUserAgent,
		minInterval: defaultMinInterval,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

func isLoopbackOrPrivateHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func (c *NominatimClient) waitRateLimit(ctx context.Context) error {
	if c.minInterval <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lastReq.IsZero() {
		wait := c.minInterval - time.Since(c.lastReq)
		if wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	c.lastReq = time.Now()
	return nil
}

// Reverse queries Nominatim /reverse for WGS-84 (lat, lon) coordinates without sending
// any account, vehicle, or user identifiers.
func (c *NominatimClient) Reverse(ctx context.Context, lat, lon float64) (ResolvedAddress, error) {
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return ResolvedAddress{}, fmt.Errorf("geo: invalid coordinates")
	}
	if err := c.waitRateLimit(ctx); err != nil {
		return ResolvedAddress{}, err
	}
	endpoint := fmt.Sprintf(
		"%s/reverse?format=jsonv2&lat=%.5f&lon=%.5f&zoom=18&addressdetails=1&accept-language=zh-CN",
		c.baseURL, lat, lon,
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ResolvedAddress{}, err
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.5")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return ResolvedAddress{}, fmt.Errorf("geo: nominatim request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return ResolvedAddress{}, fmt.Errorf("geo: nominatim HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxNominatimBody))
	if err != nil {
		return ResolvedAddress{}, fmt.Errorf("geo: read nominatim response: %w", err)
	}

	var payload struct {
		Name        string            `json:"name"`
		DisplayName string            `json:"display_name"`
		Address     map[string]string `json:"address"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ResolvedAddress{}, fmt.Errorf("geo: decode nominatim response: %w", err)
	}

	addr := payload.Address
	firstNonEmpty := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(addr[k]); v != "" {
				return v
			}
		}
		return ""
	}

	province := firstNonEmpty("state", "province", "region")
	city := firstNonEmpty("city", "municipality", "town", "prefecture")
	district := firstNonEmpty("city_district", "district", "county", "borough")
	road := firstNonEmpty("road", "pedestrian", "residential", "footway")

	if province == "" {
		switch strings.ToUpper(strings.TrimSpace(addr["ISO3166-2-lvl4"])) {
		case "CN-BJ":
			province = "北京市"
		case "CN-SH":
			province = "上海市"
		case "CN-TJ":
			province = "天津市"
		case "CN-CQ":
			province = "重庆市"
		}
	}
	if province == "" && payload.DisplayName != "" {
		for _, tok := range strings.Split(payload.DisplayName, ",") {
			t := strings.TrimSpace(tok)
			if t == "北京市" || t == "上海市" || t == "天津市" || t == "重庆市" {
				province = t
				break
			}
		}
	}
	isMunicipality := province == "北京市" || province == "上海市" || province == "天津市" || province == "重庆市"
	if district == "" && (strings.HasSuffix(city, "区") || strings.HasSuffix(city, "县") || strings.HasSuffix(city, "旗")) && (isMunicipality || (province != "" && city != province)) {
		district = city
		if isMunicipality {
			city = province
		} else {
			city = ""
			for _, tok := range strings.Split(payload.DisplayName, ",") {
				t := strings.TrimSpace(tok)
				if strings.HasSuffix(t, "市") && t != province && t != district {
					city = t
					break
				}
			}
		}
	}
	if district == "" {
		district = strings.TrimSpace(addr["suburb"])
	}

	if province == "" && strings.HasSuffix(city, "市") && (city == "北京市" || city == "上海市" || city == "天津市" || city == "重庆市") {
		province = city
	}
	if city == "" && province != "" {
		city = province
	}

	poi := strings.TrimSpace(payload.Name)
	if poi == city || poi == district || poi == road || poi == province {
		poi = ""
	}

	short := formatShortAddress(province, city, district, road, poi)
	if short == "" && payload.DisplayName != "" {
		parts := strings.Split(payload.DisplayName, ",")
		short = strings.TrimSpace(parts[0])
	}

	return ResolvedAddress{
		GridKey:     GridKey(lat, lon),
		DisplayName: strings.TrimSpace(payload.DisplayName),
		ShortName:   short,
		Province:    province,
		City:        city,
		District:    district,
		Road:        road,
		POIName:     poi,
		Source:      "nominatim",
	}, nil
}

func formatShortAddress(province, city, district, road, poi string) string {
	switch {
	case district != "" && poi != "":
		return district + " · " + poi
	case district != "" && road != "":
		return district + " · " + road
	case city != "" && district != "":
		return city + " · " + district
	case poi != "":
		return poi
	case road != "":
		return road
	case district != "":
		return district
	case city != "":
		return city
	default:
		return province
	}
}
