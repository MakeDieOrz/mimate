package query

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const maxHTTPQueryBodyBytes = 2 << 20 // 2 MiB

// HTTPQuerier implements Querier against a running MiMate server's read-only
// /api/v1/* endpoints using Bearer authentication (MIMATE_URL + MIMATE_API_TOKEN).
type HTTPQuerier struct {
	baseURL string
	token   string
	client  *http.Client
}

var _ Querier = (*HTTPQuerier)(nil)

// NewHTTPQuerier constructs a read-only HTTPQuerier for remote CLI and MCP usage.
func NewHTTPQuerier(baseURL, token string) (*HTTPQuerier, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	token = strings.TrimSpace(token)
	if baseURL == "" {
		return nil, fmt.Errorf("query: MIMATE_URL must not be empty")
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("query: invalid MIMATE_URL %q", baseURL)
	}
	if token == "" {
		return nil, fmt.Errorf("query: MIMATE_API_TOKEN is required when using MIMATE_URL")
	}
	return &HTTPQuerier{
		baseURL: baseURL,
		token:   token,
		client:  &http.Client{Timeout: 15 * time.Second},
	}, nil
}

func (h *HTTPQuerier) getJSON(ctx context.Context, path string, params url.Values, out any) error {
	endpoint := h.baseURL + path
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Accept", "application/json")

	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPQueryBodyBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxHTTPQueryBodyBytes {
		return fmt.Errorf("query: response from %s exceeded %d bytes", path, maxHTTPQueryBodyBytes)
	}
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("query: %s returned HTTP %d", path, resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("query: decode %s: %w", path, err)
	}
	return nil
}

func (h *HTTPQuerier) ListVehicles(ctx context.Context) ([]VehicleSummary, error) {
	var out []VehicleSummary
	err := h.getJSON(ctx, "/api/v1/vehicles", nil, &out)
	return out, err
}

func (h *HTTPQuerier) GetLatestStatus(ctx context.Context, vehicleID int64) (VehicleStatus, error) {
	if vehicleID <= 0 {
		vehicles, err := h.ListVehicles(ctx)
		if err != nil {
			return VehicleStatus{}, err
		}
		if len(vehicles) == 0 {
			return VehicleStatus{}, ErrNotFound
		}
		vehicleID = vehicles[0].ID
	}
	var out VehicleStatus
	err := h.getJSON(ctx, fmt.Sprintf("/api/v1/vehicles/%d/status", vehicleID), nil, &out)
	return out, err
}

func (h *HTTPQuerier) QueryTrips(ctx context.Context, filter TripFilter) ([]TripSummary, error) {
	p := url.Values{}
	if filter.VehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(filter.VehicleID, 10))
	}
	if filter.Limit > 0 {
		p.Set("limit", strconv.Itoa(filter.Limit))
	}
	if filter.From != nil {
		p.Set("from", filter.From.UTC().Format(time.RFC3339))
	}
	if filter.To != nil {
		p.Set("to", filter.To.UTC().Format(time.RFC3339))
	}
	var out []TripSummary
	err := h.getJSON(ctx, "/api/v1/trips", p, &out)
	return out, err
}

func (h *HTTPQuerier) QueryCharges(ctx context.Context, filter ChargeFilter) ([]ChargeSummary, error) {
	p := url.Values{}
	if filter.VehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(filter.VehicleID, 10))
	}
	if filter.Geofence != "" {
		p.Set("geofence", filter.Geofence)
	}
	if filter.Limit > 0 {
		p.Set("limit", strconv.Itoa(filter.Limit))
	}
	if filter.From != nil {
		p.Set("from", filter.From.UTC().Format(time.RFC3339))
	}
	if filter.To != nil {
		p.Set("to", filter.To.UTC().Format(time.RFC3339))
	}
	var out []ChargeSummary
	err := h.getJSON(ctx, "/api/v1/charges", p, &out)
	return out, err
}

func (h *HTTPQuerier) GetEfficiencyStats(ctx context.Context, vehicleID int64, limit int) ([]EfficiencyStat, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	if limit > 0 {
		p.Set("limit", strconv.Itoa(limit))
	}
	var out []EfficiencyStat
	err := h.getJSON(ctx, "/api/v1/efficiency", p, &out)
	return out, err
}

func (h *HTTPQuerier) GetParkingDrain(ctx context.Context, vehicleID int64, days int) ([]DrainSummary, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	if days > 0 {
		p.Set("days", strconv.Itoa(days))
	}
	var out []DrainSummary
	err := h.getJSON(ctx, "/api/v1/drain", p, &out)
	return out, err
}

func (h *HTTPQuerier) GetFootprintSummary(ctx context.Context, vehicleID int64) ([]FootprintEntry, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	var out []FootprintEntry
	err := h.getJSON(ctx, "/api/v1/footprint", p, &out)
	return out, err
}

func (h *HTTPQuerier) GetMaintenance(ctx context.Context, vehicleID int64) ([]MaintenanceSummary, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	var out []MaintenanceSummary
	err := h.getJSON(ctx, "/api/v1/maintenance", p, &out)
	return out, err
}

func (h *HTTPQuerier) ListHomeChargers(ctx context.Context) ([]HomeChargerSummary, error) {
	var out []HomeChargerSummary
	err := h.getJSON(ctx, "/api/v1/home-chargers", nil, &out)
	return out, err
}

func (h *HTTPQuerier) GetADProgress(ctx context.Context, vehicleID int64, limit int) ([]ADProgressEntry, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	if limit > 0 {
		p.Set("limit", strconv.Itoa(limit))
	}
	var out []ADProgressEntry
	err := h.getJSON(ctx, "/api/v1/ad-progress", p, &out)
	return out, err
}

func (h *HTTPQuerier) GetDailyADStats(ctx context.Context, vehicleID int64, limit int) ([]DailyADStat, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	if limit > 0 {
		p.Set("limit", strconv.Itoa(limit))
	}
	var out []DailyADStat
	err := h.getJSON(ctx, "/api/v1/daily-ad", p, &out)
	return out, err
}

func (h *HTTPQuerier) GetVehicleCare(ctx context.Context, vehicleID int64) (VehicleCareSummary, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	var out VehicleCareSummary
	err := h.getJSON(ctx, "/api/v1/care", p, &out)
	return out, err
}

func (h *HTTPQuerier) GetVehicleConfigs(ctx context.Context, vehicleID int64) ([]VehicleConfigSummary, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	var out []VehicleConfigSummary
	err := h.getJSON(ctx, "/api/v1/configs", p, &out)
	return out, err
}

func (h *HTTPQuerier) GetMonthlyReports(ctx context.Context, vehicleID int64, limit int) ([]MonthlyReportEntry, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	if limit > 0 {
		p.Set("limit", strconv.Itoa(limit))
	}
	var out []MonthlyReportEntry
	err := h.getJSON(ctx, "/api/v1/report", p, &out)
	return out, err
}

func (h *HTTPQuerier) QueryVehicleEvents(ctx context.Context, vehicleID int64, limit int) ([]VehicleEventSummary, error) {
	p := url.Values{}
	if vehicleID > 0 {
		p.Set("vehicle_id", strconv.FormatInt(vehicleID, 10))
	}
	if limit > 0 {
		p.Set("limit", strconv.Itoa(limit))
	}
	var out []VehicleEventSummary
	err := h.getJSON(ctx, "/api/v1/events", p, &out)
	return out, err
}

func (h *HTTPQuerier) GetSystemHealth(ctx context.Context) (SystemHealth, error) {
	var out SystemHealth
	err := h.getJSON(ctx, "/api/v1/health", nil, &out)
	return out, err
}
