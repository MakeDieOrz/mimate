package xiaomi

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

var (
	ErrControlDisabled    = errors.New("xiaomi: opt-in control feature is disabled")
	ErrControlForbidden   = errors.New("xiaomi: control IID is permanently forbidden")
	ErrControlRateLimited = errors.New("xiaomi: control command cooldown active")
)

// Compile-time hardcoded Tier 1 allowlists.
// Door locks (2.1.3), trunk (2.8.3), windows (5.*), charge gun/port unlock (8.1.2),
// remote start (13.11.3), horn/flash (13.1.1), and all other actions are permanently forbidden.
var (
	climatePropertyIIDs = map[string]bool{
		"7.1.1":  true, // AC power (int 0/1)
		"7.2.3":  true, // Target cabin temp (float 16.0..32.0 step 0.5)
		"7.7.12": true, // AC max heat (int 0/1)
		"7.7.13": true, // AC max cool (int 0/1)
	}
	sentryPropertyIIDs = map[string]bool{
		"10.1.1": true, // Sentry mode toggle (int 0/1)
	}
	chargingPropertyIIDs = map[string]bool{
		"4.2.1":  true, // Charging start/stop (1=start, 2=stop)
		"4.2.12": true, // AC max charging current limit (int 6..32 A)
	}
	climateActionIIDs = map[string]bool{
		"13.10.1": true, // Defrost action (in: [{"name":"status","value":2|0}])
	}
)

// ControlPolicy configures opt-in Tier 1 controls (all disabled by default).
type ControlPolicy struct {
	EnableClimate  bool
	EnableSentry   bool
	EnableCharging bool
	Cooldown       time.Duration
}

// ControlGuard enforces compile-time IID allowlists, opt-in feature flags,
// temperature clamping, and per-command cooldown rate limiting.
type ControlGuard struct {
	client   *Client
	policy   ControlPolicy
	mu       sync.Mutex
	lastCall map[string]time.Time
	now      func() time.Time
}

var _ provider.ControlProvider = (*ControlGuard)(nil)

// NewControlGuard constructs a guarded Tier 1 controller wrapping client.
func NewControlGuard(client *Client, policy ControlPolicy) *ControlGuard {
	if policy.Cooldown <= 0 {
		policy.Cooldown = 3 * time.Second
	}
	return &ControlGuard{
		client:   client,
		policy:   policy,
		lastCall: make(map[string]time.Time),
		now:      time.Now,
	}
}

// ClampTargetTemp clamps cabin target temperature to [16.0, 32.0] °C at 0.5 °C increments.
func ClampTargetTemp(c float64) float64 {
	if c < 16.0 {
		return 16.0
	}
	if c > 32.0 {
		return 32.0
	}
	return math.Round(c*2.0) / 2.0
}

// ClampChargingCurrentA clamps AC charging current limit to [6, 32] A.
func ClampChargingCurrentA(amps int) int {
	if amps < 6 {
		return 6
	}
	if amps > 32 {
		return 32
	}
	return amps
}

func boolToInt(on bool) int {
	if on {
		return 1
	}
	return 0
}

func (g *ControlGuard) checkCooldown(vid, iid string) error {
	key := vid + ":" + iid
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if prev, ok := g.lastCall[key]; ok && now.Sub(prev) < g.policy.Cooldown {
		return ErrControlRateLimited
	}
	g.lastCall[key] = now
	return nil
}

func (g *ControlGuard) setPropertyChecked(ctx context.Context, sess provider.ServiceSession, vid, iid string, value interface{}) error {
	if vid == "" {
		return ErrInvalidInput
	}
	isClimate := climatePropertyIIDs[iid]
	isSentry := sentryPropertyIIDs[iid]
	isCharging := chargingPropertyIIDs[iid]
	if !isClimate && !isSentry && !isCharging {
		return fmt.Errorf("%w: property %s", ErrControlForbidden, iid)
	}
	if isClimate && !g.policy.EnableClimate {
		return ErrControlDisabled
	}
	if isSentry && !g.policy.EnableSentry {
		return ErrControlDisabled
	}
	if isCharging && !g.policy.EnableCharging {
		return ErrControlDisabled
	}
	if err := g.checkCooldown(vid, iid); err != nil {
		return err
	}
	reqID, err := GenerateVirtualMobileID()
	if err != nil {
		return err
	}
	body := map[string]interface{}{
		"mobileId":  sess.MobileID,
		"requestId": reqID + "-mobile",
		"params": []map[string]interface{}{
			{"iid": iid, "value": value, "vid": vid},
		},
	}
	var env struct {
		Code int `json:"code"`
	}
	if err := g.client.postMobile(ctx, EndpointControlProperties, sess, body, &env); err != nil {
		return err
	}
	return checkMobileOK(EndpointControlProperties, env.Code)
}

func (g *ControlGuard) runActionChecked(ctx context.Context, sess provider.ServiceSession, vid, iid string, statusVal int) error {
	if vid == "" {
		return ErrInvalidInput
	}
	if !climateActionIIDs[iid] {
		return fmt.Errorf("%w: action %s", ErrControlForbidden, iid)
	}
	if !g.policy.EnableClimate {
		return ErrControlDisabled
	}
	if err := g.checkCooldown(vid, iid); err != nil {
		return err
	}
	reqID, err := GenerateVirtualMobileID()
	if err != nil {
		return err
	}
	body := map[string]interface{}{
		"mobileId":  sess.MobileID,
		"vid":       vid,
		"iid":       iid,
		"in":        []map[string]interface{}{{"name": "status", "value": statusVal}},
		"requestId": reqID + "-mobile",
	}
	var env struct {
		Code int `json:"code"`
	}
	if err := g.client.postMobile(ctx, EndpointControlActions, sess, body, &env); err != nil {
		return err
	}
	return checkMobileOK(EndpointControlActions, env.Code)
}

func (g *ControlGuard) SetACPower(ctx context.Context, sess provider.ServiceSession, vid string, on bool) error {
	return g.setPropertyChecked(ctx, sess, vid, "7.1.1", boolToInt(on))
}

func (g *ControlGuard) SetTargetTemp(ctx context.Context, sess provider.ServiceSession, vid string, tempC float64) (float64, error) {
	clamped := ClampTargetTemp(tempC)
	if err := g.setPropertyChecked(ctx, sess, vid, "7.2.3", clamped); err != nil {
		return 0, err
	}
	return clamped, nil
}

func (g *ControlGuard) SetMaxHeat(ctx context.Context, sess provider.ServiceSession, vid string, on bool) error {
	return g.setPropertyChecked(ctx, sess, vid, "7.7.12", boolToInt(on))
}

func (g *ControlGuard) SetMaxCool(ctx context.Context, sess provider.ServiceSession, vid string, on bool) error {
	return g.setPropertyChecked(ctx, sess, vid, "7.7.13", boolToInt(on))
}

func (g *ControlGuard) SetDefrost(ctx context.Context, sess provider.ServiceSession, vid string, on bool) error {
	status := 0
	if on {
		status = 2
	}
	return g.runActionChecked(ctx, sess, vid, "13.10.1", status)
}

func (g *ControlGuard) SetSentryMode(ctx context.Context, sess provider.ServiceSession, vid string, on bool) error {
	return g.setPropertyChecked(ctx, sess, vid, "10.1.1", boolToInt(on))
}

func (g *ControlGuard) SetChargingPower(ctx context.Context, sess provider.ServiceSession, vid string, on bool) error {
	val := 2 // stop charging
	if on {
		val = 1 // start charging
	}
	return g.setPropertyChecked(ctx, sess, vid, "4.2.1", val)
}

func (g *ControlGuard) SetChargingCurrentA(ctx context.Context, sess provider.ServiceSession, vid string, amps int) (int, error) {
	clamped := ClampChargingCurrentA(amps)
	if err := g.setPropertyChecked(ctx, sess, vid, "4.2.12", clamped); err != nil {
		return 0, err
	}
	return clamped, nil
}
