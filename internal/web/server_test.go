package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/query"
)

func TestSecurityHeadersAndBearerEnforcement(t *testing.T) {
	sched := engine.NewSleepSafeScheduler(engine.DefaultConfig())
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
		APIToken:      "ro-token",
		WakeToken:     "wake-token",
		EnableHTTPMCP: true,
	}, query.NewMockQuerier(), sched)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()

	// Security headers on /healthz
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rw.Code != http.StatusOK || rw.Header().Get("X-Frame-Options") != "DENY" || rw.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: code=%d headers=%v", rw.Code, rw.Header())
	}

	// /api/v1/vehicles requires Bearer APIToken.
	rw2 := httptest.NewRecorder()
	h.ServeHTTP(rw2, httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil))
	if rw2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rw2.Code)
	}

	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/vehicles", nil)
	reqOK.Header.Set("Authorization", "Bearer ro-token")
	rw3 := httptest.NewRecorder()
	h.ServeHTTP(rw3, reqOK)
	if rw3.Code != http.StatusOK || !strings.Contains(rw3.Body.String(), "Demo SU7 Max") {
		t.Fatalf("expected 200 with vehicles, got %d: %s", rw3.Code, rw3.Body.String())
	}

	// wake-hint requires WakeToken (rejects APIToken when WakeToken differs).
	reqBadWake := httptest.NewRequest(http.MethodPost, "/api/v1/vehicles/1/wake-hint", nil)
	reqBadWake.Header.Set("Authorization", "Bearer ro-token")
	rw4 := httptest.NewRecorder()
	h.ServeHTTP(rw4, reqBadWake)
	if rw4.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using readonly token on wake-hint, got %d", rw4.Code)
	}

	// Transition vehicle 1 to Suspended and verify wake-hint wakes it.
	now := time.Now().UTC()
	sched.RecordObservation(1, now, engine.Observation{Gear: "P"})
	sched.RecordObservation(1, now.Add(6*time.Minute), engine.Observation{Gear: "P"})
	sched.RecordObservation(1, now.Add(20*time.Minute), engine.Observation{Gear: "P"})
	reqWake := httptest.NewRequest(http.MethodPost, "/api/v1/vehicles/1/wake-hint", nil)
	reqWake.Header.Set("Authorization", "Bearer wake-token")
	rw5 := httptest.NewRecorder()
	h.ServeHTTP(rw5, reqWake)
	if rw5.Code != http.StatusOK || !strings.Contains(rw5.Body.String(), `"collector_state":"Idle"`) {
		t.Fatalf("expected wake-hint to move to Idle, got %d: %s", rw5.Code, rw5.Body.String())
	}
}

func TestLoginRejectsMissingCSRF(t *testing.T) {
	srv, err := NewServer(Config{
		AdminUser:     "admin",
		AdminPassword: "strong-password-123",
	}, query.NewMockQuerier(), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	form := url.Values{"username": {"admin"}, "password": {"strong-password-123"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rw := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rw, req)
	if rw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing CSRF token, got %d", rw.Code)
	}
}
