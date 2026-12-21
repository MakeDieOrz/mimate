package xiaomi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

func TestControlGuardDisabledByDefault(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL))
	g := NewControlGuard(c, ControlPolicy{})
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}

	if err := g.SetACPower(context.Background(), sess, "V1", true); !errors.Is(err, ErrControlDisabled) {
		t.Fatalf("expected ErrControlDisabled, got %v", err)
	}
	if _, err := g.SetTargetTemp(context.Background(), sess, "V1", 21); !errors.Is(err, ErrControlDisabled) {
		t.Fatalf("expected ErrControlDisabled, got %v", err)
	}
	if err := g.SetMaxHeat(context.Background(), sess, "V1", true); !errors.Is(err, ErrControlDisabled) {
		t.Fatalf("expected ErrControlDisabled, got %v", err)
	}
	if err := g.SetMaxCool(context.Background(), sess, "V1", true); !errors.Is(err, ErrControlDisabled) {
		t.Fatalf("expected ErrControlDisabled, got %v", err)
	}
	if err := g.SetDefrost(context.Background(), sess, "V1", true); !errors.Is(err, ErrControlDisabled) {
		t.Fatalf("expected ErrControlDisabled, got %v", err)
	}
	if err := g.SetSentryMode(context.Background(), sess, "V1", true); !errors.Is(err, ErrControlDisabled) {
		t.Fatalf("expected ErrControlDisabled, got %v", err)
	}
	if err := g.SetChargingPower(context.Background(), sess, "V1", false); !errors.Is(err, ErrControlDisabled) {
		t.Fatalf("expected ErrControlDisabled for SetChargingPower, got %v", err)
	}
	if _, err := g.SetChargingCurrentA(context.Background(), sess, "V1", 16); !errors.Is(err, ErrControlDisabled) {
		t.Fatalf("expected ErrControlDisabled for SetChargingCurrentA, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected zero HTTP hits when disabled, got %d", hits.Load())
	}
}

func TestControlGuardAllowlistClampingDefrostAndRedlines(t *testing.T) {
	var lastPath string
	var lastBody map[string]interface{}
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		lastPath = r.URL.Path
		lastBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "message": "ok"})
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	c := NewClient(WithBaseURLs(srv.URL, srv.URL))
	g := NewControlGuard(c, ControlPolicy{EnableClimate: true, EnableSentry: true, EnableCharging: true, Cooldown: 3 * time.Second})
	g.now = func() time.Time { return now }
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}

	// Temperature clamping & 0.5 rounding.
	if got, err := g.SetTargetTemp(context.Background(), sess, "V1", 10.0); err != nil || got != 16.0 {
		t.Fatalf("expected 16.0 clamp, got %v err=%v", got, err)
	}
	// Cooldown blocks immediate repeat.
	if _, err := g.SetTargetTemp(context.Background(), sess, "V1", 35.0); !errors.Is(err, ErrControlRateLimited) {
		t.Fatalf("expected ErrControlRateLimited, got %v", err)
	}
	now = now.Add(4 * time.Second)
	if got, err := g.SetTargetTemp(context.Background(), sess, "V1", 35.0); err != nil || got != 32.0 {
		t.Fatalf("expected 32.0 clamp, got %v err=%v", got, err)
	}
	now = now.Add(4 * time.Second)
	if got, err := g.SetTargetTemp(context.Background(), sess, "V1", 20.3); err != nil || got != 20.5 {
		t.Fatalf("expected 20.5 rounding, got %v err=%v", got, err)
	}

	// Defrost uses actions 13.10.1 with status=2 (ON) / 0 (OFF).
	if err := g.SetDefrost(context.Background(), sess, "V1", true); err != nil {
		t.Fatalf("SetDefrost(true) error: %v", err)
	}
	if lastPath != EndpointControlActions || lastBody["iid"] != "13.10.1" {
		t.Fatalf("expected action 13.10.1, got path=%s body=%+v", lastPath, lastBody)
	}
	inList := lastBody["in"].([]interface{})
	if inList[0].(map[string]interface{})["value"].(float64) != 2 {
		t.Fatalf("expected defrost ON status=2, got %+v", inList)
	}
	now = now.Add(4 * time.Second)
	if err := g.SetDefrost(context.Background(), sess, "V1", false); err != nil {
		t.Fatalf("SetDefrost(false) error: %v", err)
	}
	inList = lastBody["in"].([]interface{})
	if inList[0].(map[string]interface{})["value"].(float64) != 0 {
		t.Fatalf("expected defrost OFF status=0, got %+v", inList)
	}

	// AC power, max heat, max cool, sentry switch.
	if err := g.SetACPower(context.Background(), sess, "V1", true); err != nil {
		t.Fatalf("SetACPower error: %v", err)
	}
	if err := g.SetMaxHeat(context.Background(), sess, "V1", true); err != nil {
		t.Fatalf("SetMaxHeat error: %v", err)
	}
	if err := g.SetMaxCool(context.Background(), sess, "V1", true); err != nil {
		t.Fatalf("SetMaxCool error: %v", err)
	}
	if err := g.SetSentryMode(context.Background(), sess, "V1", true); err != nil {
		t.Fatalf("SetSentryMode error: %v", err)
	}

	// Charging power (1=start, 2=stop) & AC current clamping [6, 32] A.
	if got, err := g.SetChargingCurrentA(context.Background(), sess, "V1", 2); err != nil || got != 6 {
		t.Fatalf("expected current clamp 2->6, got %d err=%v", got, err)
	}
	if _, err := g.SetChargingCurrentA(context.Background(), sess, "V1", 16); !errors.Is(err, ErrControlRateLimited) {
		t.Fatalf("expected cooldown on charging current, got %v", err)
	}
	now = now.Add(4 * time.Second)
	if got, err := g.SetChargingCurrentA(context.Background(), sess, "V1", 50); err != nil || got != 32 {
		t.Fatalf("expected current clamp 50->32, got %d err=%v", got, err)
	}
	now = now.Add(4 * time.Second)
	if got, err := g.SetChargingCurrentA(context.Background(), sess, "V1", 16); err != nil || got != 16 {
		t.Fatalf("expected current 16, got %d err=%v", got, err)
	}
	if err := g.SetChargingPower(context.Background(), sess, "V1", false); err != nil {
		t.Fatalf("SetChargingPower(false) error: %v", err)
	}
	params := lastBody["params"].([]interface{})
	p0 := params[0].(map[string]interface{})
	if p0["iid"] != "4.2.1" || p0["value"].(float64) != 2 {
		t.Fatalf("expected stop charging 4.2.1=2, got %+v", p0)
	}
	now = now.Add(4 * time.Second)
	if err := g.SetChargingPower(context.Background(), sess, "V1", true); err != nil {
		t.Fatalf("SetChargingPower(true) error: %v", err)
	}
	params = lastBody["params"].([]interface{})
	p0 = params[0].(map[string]interface{})
	if p0["iid"] != "4.2.1" || p0["value"].(float64) != 1 {
		t.Fatalf("expected start charging 4.2.1=1, got %+v", p0)
	}

	beforeForbidden := hits.Load()
	for _, badProp := range []string{"2.1.3", "2.8.3", "5.1.1", "8.1.2", "13.11.3", "7.1.4"} {
		if err := g.setPropertyChecked(context.Background(), sess, "V1", badProp, 1); !errors.Is(err, ErrControlForbidden) {
			t.Fatalf("expected ErrControlForbidden for %s, got %v", badProp, err)
		}
	}
	if err := g.runActionChecked(context.Background(), sess, "V1", "13.1.1", 1); !errors.Is(err, ErrControlForbidden) {
		t.Fatalf("expected ErrControlForbidden for action 13.1.1, got %v", err)
	}
	if hits.Load() != beforeForbidden {
		t.Fatalf("forbidden IIDs must never send HTTP requests")
	}
}
