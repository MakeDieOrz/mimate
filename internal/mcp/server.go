package mcp

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mimate/mimate/internal/query"
)

const (
	ProtocolVersion = "2024-11-05"
	ServerName      = "mimate"
	ServerVersion   = "1.0.0-rc.2"
)

// Server exposes strictly read-only, zero-wake MCP tools backed by query.Querier.
// It never holds Xiaomi credentials and never calls upstream vehicle APIs.
type Server struct {
	querier query.Querier
	tools   []toolDef
}

type toolDef struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"inputSchema"`
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  interface{}     `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// NewServer constructs a read-only MCP Server backed by q.
func NewServer(q query.Querier) *Server {
	return &Server{
		querier: q,
		tools:   defaultTools(),
	}
}

func defaultTools() []toolDef {
	vehicleIDProp := map[string]interface{}{
		"type":        "integer",
		"description": "Optional vehicle ID (0 or omitted selects the default/all vehicles).",
	}
	return []toolDef{
		{
			Name:        "list_vehicles",
			Description: "List bound Xiaomi vehicles and their current sleep-safe collector state (read-only, zero-wake).",
			InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			Name:        "get_vehicle_status",
			Description: "Get the latest locally cached vehicle status including SOC, range, odometer, tire pressures, parking spot, observed_at, and collector_state. Never wakes the vehicle.",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"vehicle_id": vehicleIDProp},
			},
		},
		{
			Name:        "query_trips",
			Description: "Query recorded or reconciled historical drives from analytics.v_drives.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"vehicle_id": vehicleIDProp,
					"limit":      map[string]interface{}{"type": "integer", "description": "Maximum number of trips (default 20, max 200)."},
				},
			},
		},
		{
			Name:        "query_charges",
			Description: "Query charging sessions and time-of-use electricity cost from analytics.v_charges.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"vehicle_id": vehicleIDProp,
					"geofence":   map[string]interface{}{"type": "string", "description": "Optional geofence name filter (e.g. Home)."},
					"limit":      map[string]interface{}{"type": "integer", "description": "Maximum number of sessions (default 20, max 200)."},
				},
			},
		},
		{
			Name:        "get_efficiency_stats",
			Description: "Get monthly energy consumption and assisted-driving distance statistics.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"vehicle_id": vehicleIDProp,
					"limit":      map[string]interface{}{"type": "integer", "description": "Number of months (default 12)."},
				},
			},
		},
		{
			Name:        "get_parking_drain",
			Description: "Get recent parking sessions, vampire drain, and collector sleep ratio.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"vehicle_id": vehicleIDProp,
					"days":       map[string]interface{}{"type": "integer", "description": "Lookback window in days (default 30)."},
				},
			},
		},
		{
			Name:        "get_footprint_summary",
			Description: "Get visited provinces and cities aggregated from historical drives.",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"vehicle_id": vehicleIDProp},
			},
		},
		{
			Name:        "get_maintenance",
			Description: "Get vehicle consumable remaining life percentages and maintenance warnings (read-only, zero-wake).",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"vehicle_id": vehicleIDProp},
			},
		},
		{
			Name:        "list_home_chargers",
			Description: "List bound residential wallbox chargers and monthly/yearly metered energy totals.",
			InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			Name:        "get_ad_progress",
			Description: "Get daily assisted-driving cumulative mileage snapshots (HNOA/CNOA/LCC/ACC/parking).",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"vehicle_id": vehicleIDProp,
					"limit":      map[string]interface{}{"type": "integer", "description": "Maximum number of snapshots (default 30)."},
				},
			},
		},
		{
			Name:        "get_daily_ad",
			Description: "Get daily assisted-driving vs manual driving mileage and ratio for the last 30 days.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"vehicle_id": vehicleIDProp,
					"limit":      map[string]interface{}{"type": "integer", "description": "Maximum number of days (default 30)."},
				},
			},
		},
		{
			Name:        "get_vehicle_care",
			Description: "Get service/insurance reminders, warranty/equity packages, and latest network/sentry counters (read-only, zero-wake).",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"vehicle_id": vehicleIDProp},
			},
		},
		{
			Name:        "get_vehicle_configs",
			Description: "Get cached vehicle hardware and option configuration dictionary.",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"vehicle_id": vehicleIDProp},
			},
		},
		{
			Name:        "get_monthly_report",
			Description: "Get monthly driving reports with mileage, AD ratio, energy breakdown, charging costs, top destination, and EV-vs-ICE savings estimate.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"vehicle_id": vehicleIDProp,
					"limit":      map[string]interface{}{"type": "integer", "description": "Number of months (default 12)."},
				},
			},
		},
		{
			Name:        "query_vehicle_events",
			Description: "Query deduplicated vehicle inbox notifications and OTA version change events.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"vehicle_id": vehicleIDProp,
					"limit":      map[string]interface{}{"type": "integer", "description": "Maximum number of events (default 20, max 200)."},
				},
			},
		},
		{
			Name:        "get_system_health",
			Description: "Get 24-hour sync run counts, errors, rate limits, auth status, and average latency.",
			InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
	}
}

// ServeStdio serves newline-delimited JSON-RPC 2.0 MCP requests over stdio.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		resp := s.HandleJSON(ctx, []byte(line))
		if resp == nil {
			continue
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

// HTTPHandler returns a Streamable HTTP handler guarded by a static Bearer token.
func (s *Server) HTTPHandler(bearerToken string) http.Handler {
	return s.HTTPHandlerFunc(func() string { return bearerToken })
}

// HTTPHandlerFunc returns a Streamable HTTP handler guarded by a dynamically evaluated
// Bearer token function so token rotations take effect immediately without restart.
func (s *Server) HTTPHandlerFunc(tokenFn func() string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var bearerToken string
		if tokenFn != nil {
			bearerToken = strings.TrimSpace(tokenFn())
		}
		if bearerToken == "" {
			http.Error(w, "MCP HTTP endpoint disabled (no token configured)", http.StatusServiceUnavailable)
			return
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		expected := "Bearer " + bearerToken
		if subtle.ConstantTimeCompare([]byte(auth), []byte(expected)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		resp := s.HandleJSON(r.Context(), body)
		if resp == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
}

// HandleJSON processes a single JSON-RPC 2.0 message and returns nil for notifications.
func (s *Server) HandleJSON(ctx context.Context, raw []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return &rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}}
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32600, Message: "invalid request"}}
	}
	// Notifications have no ID.
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return nil
	}

	switch req.Method {
	case "initialize":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"protocolVersion": ProtocolVersion,
				"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}, "resources": map[string]interface{}{}},
				"serverInfo":      map[string]string{"name": ServerName, "version": ServerVersion},
			},
		}
	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]interface{}{}}
	case "tools/list":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]interface{}{"tools": s.tools}}
	case "resources/list":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]interface{}{"resources": []interface{}{}}}
	case "tools/call":
		res, err := s.callTool(ctx, req.Params)
		if err != nil {
			return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: err.Error()}}
		}
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res}
	default:
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found"}}
	}
}

func (s *Server) callTool(ctx context.Context, rawParams json.RawMessage) (interface{}, error) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return nil, fmt.Errorf("invalid tools/call params")
	}

	var args struct {
		VehicleID int64  `json:"vehicle_id"`
		Limit     int    `json:"limit"`
		Days      int    `json:"days"`
		Geofence  string `json:"geofence"`
	}
	if len(p.Arguments) > 0 && string(p.Arguments) != "null" {
		if err := json.Unmarshal(p.Arguments, &args); err != nil {
			return nil, fmt.Errorf("invalid tool arguments")
		}
	}

	var data interface{}
	var err error
	switch p.Name {
	case "list_vehicles":
		data, err = s.querier.ListVehicles(ctx)
	case "get_vehicle_status":
		data, err = s.querier.GetLatestStatus(ctx, args.VehicleID)
	case "query_trips":
		data, err = s.querier.QueryTrips(ctx, query.TripFilter{VehicleID: args.VehicleID, Limit: args.Limit})
	case "query_charges":
		data, err = s.querier.QueryCharges(ctx, query.ChargeFilter{VehicleID: args.VehicleID, Geofence: args.Geofence, Limit: args.Limit})
	case "get_efficiency_stats":
		data, err = s.querier.GetEfficiencyStats(ctx, args.VehicleID, args.Limit)
	case "get_parking_drain":
		data, err = s.querier.GetParkingDrain(ctx, args.VehicleID, args.Days)
	case "get_footprint_summary":
		data, err = s.querier.GetFootprintSummary(ctx, args.VehicleID)
	case "get_maintenance":
		data, err = s.querier.GetMaintenance(ctx, args.VehicleID)
	case "list_home_chargers":
		data, err = s.querier.ListHomeChargers(ctx)
	case "get_ad_progress":
		data, err = s.querier.GetADProgress(ctx, args.VehicleID, args.Limit)
	case "get_daily_ad":
		data, err = s.querier.GetDailyADStats(ctx, args.VehicleID, args.Limit)
	case "get_vehicle_care":
		data, err = s.querier.GetVehicleCare(ctx, args.VehicleID)
	case "get_vehicle_configs":
		data, err = s.querier.GetVehicleConfigs(ctx, args.VehicleID)
	case "get_monthly_report":
		data, err = s.querier.GetMonthlyReports(ctx, args.VehicleID, args.Limit)
	case "query_vehicle_events":
		data, err = s.querier.QueryVehicleEvents(ctx, args.VehicleID, args.Limit)
	case "get_system_health":
		data, err = s.querier.GetSystemHealth(ctx)
	default:
		return nil, fmt.Errorf("unknown tool: %s", p.Name)
	}

	if err != nil {
		return map[string]interface{}{
			"isError": true,
			"content": []map[string]string{{"type": "text", "text": err.Error()}},
		}, nil
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"content": []map[string]string{{"type": "text", "text": string(encoded)}},
	}, nil
}
