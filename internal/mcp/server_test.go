package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mimate/mimate/internal/query"
)

func TestMCPStdioAndToolsCall(t *testing.T) {
	srv := NewServer(query.NewMockQuerier())
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_vehicle_status","arguments":{"vehicle_id":1}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_maintenance","arguments":{"vehicle_id":1}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_home_chargers","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_daily_ad","arguments":{"vehicle_id":1}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"get_vehicle_care","arguments":{"vehicle_id":1}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"get_vehicle_configs","arguments":{"vehicle_id":1}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"get_monthly_report","arguments":{"vehicle_id":1}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"nonexistent","arguments":{}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 10 {
		t.Fatalf("expected 10 responses (notification skipped), got %d: %s", len(lines), out.String())
	}

	var listResp struct {
		Result struct {
			Tools []toolDef `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 16 {
		t.Fatalf("expected 16 read-only tools, got %d", len(listResp.Result.Tools))
	}

	// Ensure no secrets appear in vehicle status tool output.
	if strings.Contains(strings.ToLower(lines[2]), "passtoken") || strings.Contains(strings.ToLower(lines[2]), "servicetoken") {
		t.Fatalf("credential leak detected in tool output: %s", lines[2])
	}
	if !strings.Contains(lines[3], "CABIN_AIR_FILTER") {
		t.Fatalf("expected maintenance tool output, got: %s", lines[3])
	}
	if !strings.Contains(lines[4], "Demo Home Wallbox") {
		t.Fatalf("expected home chargers tool output, got: %s", lines[4])
	}
	if !strings.Contains(lines[5], "ad_mileage_km") {
		t.Fatalf("expected daily AD tool output, got: %s", lines[5])
	}
	if !strings.Contains(lines[6], "rem-demo-1") || !strings.Contains(lines[6], "eq-demo-1") {
		t.Fatalf("expected care tool output, got: %s", lines[6])
	}
	if !strings.Contains(lines[7], "config_1") {
		t.Fatalf("expected configs tool output, got: %s", lines[7])
	}
	if !strings.Contains(lines[8], "estimated_savings_rmb") {
		t.Fatalf("expected monthly report tool output, got: %s", lines[8])
	}
	// Ensure unknown tool returns JSON-RPC error.
	if !strings.Contains(lines[9], `"error"`) {
		t.Fatalf("expected error for unknown tool, got: %s", lines[9])
	}
}

func TestMCPHTTPBearerAuth(t *testing.T) {
	srv := NewServer(query.NewMockQuerier())
	h := srv.HTTPHandler("secret-mcp-token")

	body := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	req1 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, req1)
	if w1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", w1.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req2.Header.Set("Authorization", "Bearer secret-mcp-token")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", w2.Code)
	}
}

func TestMCPHTTPDynamicTokenRotation(t *testing.T) {
	srv := NewServer(query.NewMockQuerier())
	current := ""
	h := srv.HTTPHandlerFunc(func() string { return current })
	body := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	// Empty token -> 503.
	w0 := httptest.NewRecorder()
	h.ServeHTTP(w0, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body)))
	if w0.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when token empty, got %d", w0.Code)
	}

	// Rotate to tok-1.
	current = "tok-1"
	req1 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req1.Header.Set("Authorization", "Bearer tok-1")
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200 with tok-1, got %d", w1.Code)
	}

	// Rotate to tok-2; tok-1 must fail immediately.
	current = "tok-2"
	reqOld := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	reqOld.Header.Set("Authorization", "Bearer tok-1")
	wOld := httptest.NewRecorder()
	h.ServeHTTP(wOld, reqOld)
	if wOld.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with revoked tok-1, got %d", wOld.Code)
	}

	reqNew := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	reqNew.Header.Set("Authorization", "Bearer tok-2")
	wNew := httptest.NewRecorder()
	h.ServeHTTP(wNew, reqNew)
	if wNew.Code != http.StatusOK {
		t.Fatalf("expected 200 with tok-2, got %d", wNew.Code)
	}
}
