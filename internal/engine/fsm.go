package engine

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// VehicleActivity represents the inferred physical state of the vehicle.
type VehicleActivity string

const (
	ActivityUnknown  VehicleActivity = "Unknown"
	ActivityParked   VehicleActivity = "Parked"
	ActivityDriving  VehicleActivity = "Driving"
	ActivityCharging VehicleActivity = "Charging"
)

// CollectorState represents the scheduler's polling policy state.
// Suspended means MiMate has paused active polling; it does NOT assert that
// the vehicle itself is confirmed asleep.
type CollectorState string

const (
	StateUnknown      CollectorState = "Unknown"
	StateIdle         CollectorState = "Idle"
	StateDriving      CollectorState = "Driving"
	StateCharging     CollectorState = "Charging"
	StateSleepPending CollectorState = "SleepPending"
	StateSuspended    CollectorState = "Suspended"
	StateOffline      CollectorState = "Offline"
	StateAuthExpired  CollectorState = "AuthExpired"
	StateRateLimited  CollectorState = "RateLimited"
)

// Observation summarizes the latest signal fed into the FSM.
type Observation struct {
	Gear        string
	Locked      *bool
	IsCharging  bool
	Offline     bool
	AuthExpired bool
	RateLimited bool
	RetryAfter  time.Duration
}

// Config controls sleep-safe polling intervals and quiet hours.
type Config struct {
	DrivingInterval       time.Duration
	ChargingInterval      time.Duration
	IdleInterval          time.Duration
	IdleToSleepPending    time.Duration
	SleepPendingWindow    time.Duration
	BaseBackoff           time.Duration
	MaxBackoff            time.Duration
	QuietHoursEnabled     bool
	QuietStartHour        int // e.g. 23
	QuietEndHour          int // e.g. 7
	QuietStartMinute      int // minutes from local midnight [0..1439]
	QuietEndMinute        int // minutes from local midnight [0..1439]
	SafeFallbackPollEvery time.Duration
	Location              *time.Location
}

// DefaultConfig returns conservative, battery-friendly initial defaults.
func DefaultConfig() Config {
	return Config{
		DrivingInterval:       15 * time.Second,
		ChargingInterval:      45 * time.Second,
		IdleInterval:          60 * time.Second,
		IdleToSleepPending:    5 * time.Minute,
		SleepPendingWindow:    12 * time.Minute,
		BaseBackoff:           2 * time.Minute,
		MaxBackoff:            30 * time.Minute,
		QuietHoursEnabled:     false,
		QuietStartHour:        23,
		QuietEndHour:          7,
		QuietStartMinute:      23 * 60,
		QuietEndMinute:        7 * 60,
		SafeFallbackPollEvery: 5 * time.Minute, // 0 disables automatic wakeup probes while Suspended
		Location:              time.FixedZone("CST", 8*3600),
	}
}

// ParseQuietHoursMinutes parses "HH:MM-HH:MM" or "HH-HH" into minutes from midnight [0..1439].
func ParseQuietHoursMinutes(spec string) (startMin, endMin int, ok bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return 0, 0, false
	}
	left, right, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false
	}
	parseMin := func(s string) (int, bool) {
		s = strings.TrimSpace(s)
		hStr, mStr, hasColon := strings.Cut(s, ":")
		h, err := strconv.Atoi(strings.TrimSpace(hStr))
		if err != nil || h < 0 || h > 23 {
			return 0, false
		}
		m := 0
		if hasColon {
			m, err = strconv.Atoi(strings.TrimSpace(mStr))
			if err != nil || m < 0 || m > 59 {
				return 0, false
			}
		}
		return h*60 + m, true
	}
	sm, ok1 := parseMin(left)
	em, ok2 := parseMin(right)
	if !ok1 || !ok2 || sm == em {
		return 0, 0, false
	}
	return sm, em, true
}

// ParseQuietHours parses "HH:MM-HH:MM" or "HH-HH" into start/end hours [0..23].
func ParseQuietHours(spec string) (startHour, endHour int, ok bool) {
	sm, em, valid := ParseQuietHoursMinutes(spec)
	if !valid {
		return 0, 0, false
	}
	return sm / 60, em / 60, true
}

// ConfigFromValues builds an FSM Config from DefaultConfig() overridden by typed
// runtime settings values (always using FixedZone CST for scratch container safety).
func ConfigFromValues(quietHours string, safeFallbackMin, idleToSleepMin, sleepPendingMin int) Config {
	cfg := DefaultConfig()
	if sm, em, ok := ParseQuietHoursMinutes(quietHours); ok {
		cfg.QuietHoursEnabled = true
		cfg.QuietStartMinute = sm
		cfg.QuietEndMinute = em
		cfg.QuietStartHour = sm / 60
		cfg.QuietEndHour = em / 60
	}
	if safeFallbackMin >= 0 {
		cfg.SafeFallbackPollEvery = time.Duration(safeFallbackMin) * time.Minute
	}
	if idleToSleepMin > 0 {
		cfg.IdleToSleepPending = time.Duration(idleToSleepMin) * time.Minute
	}
	if sleepPendingMin > 0 {
		cfg.SleepPendingWindow = time.Duration(sleepPendingMin) * time.Minute
	}
	return cfg
}

// ConfigFromEnv builds an FSM Config from DefaultConfig() overridden by optional
// MIMATE_QUIET_HOURS, MIMATE_SAFE_FALLBACK_MINUTES, MIMATE_IDLE_TO_SLEEP_MINUTES,
// and MIMATE_SLEEP_PENDING_MINUTES environment variables.
func ConfigFromEnv() Config {
	safeFallback := -1
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("MIMATE_SAFE_FALLBACK_MINUTES"))); err == nil && v >= 0 {
		safeFallback = v
	}
	idleToSleep := 0
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("MIMATE_IDLE_TO_SLEEP_MINUTES"))); err == nil && v > 0 {
		idleToSleep = v
	}
	sleepPending := 0
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("MIMATE_SLEEP_PENDING_MINUTES"))); err == nil && v > 0 {
		sleepPending = v
	}
	return ConfigFromValues(os.Getenv("MIMATE_QUIET_HOURS"), safeFallback, idleToSleep, sleepPending)
}

// FSM tracks decoupled collector state and vehicle activity for one vehicle.
type FSM struct {
	cfg            Config
	CollectorState CollectorState
	Activity       VehicleActivity
	EnteredAt      time.Time
	LastPollAt     time.Time
	BackoffUntil   time.Time
	FailureCount   int
}

// NewFSM initializes a vehicle FSM in the conservative Unknown state.
func NewFSM(cfg Config, now time.Time) *FSM {
	return &FSM{
		cfg:            cfg,
		CollectorState: StateUnknown,
		Activity:       ActivityUnknown,
		EnteredAt:      now,
	}
}

// Evaluate transitions the FSM using a new observation.
func (f *FSM) Evaluate(now time.Time, obs Observation) CollectorState {
	if obs.AuthExpired {
		f.transition(now, StateAuthExpired, f.Activity)
		return f.CollectorState
	}
	if obs.RateLimited {
		f.FailureCount++
		delay := obs.RetryAfter
		if delay <= 0 {
			delay = f.expBackoff()
		}
		f.BackoffUntil = now.Add(delay)
		f.transition(now, StateRateLimited, f.Activity)
		return f.CollectorState
	}
	if obs.Offline {
		f.FailureCount++
		f.BackoffUntil = now.Add(f.expBackoff())
		f.transition(now, StateOffline, f.Activity)
		return f.CollectorState
	}

	// Valid observation resets error backoff.
	f.FailureCount = 0
	f.BackoffUntil = time.Time{}

	if isDrivingGear(obs.Gear) {
		f.transition(now, StateDriving, ActivityDriving)
		return f.CollectorState
	}
	if obs.IsCharging {
		f.transition(now, StateCharging, ActivityCharging)
		return f.CollectorState
	}

	// Parked / non-charging progression.
	f.Activity = ActivityParked
	switch f.CollectorState {
	case StateUnknown, StateDriving, StateCharging, StateOffline, StateAuthExpired, StateRateLimited:
		f.transition(now, StateIdle, ActivityParked)
	case StateIdle:
		if now.Sub(f.EnteredAt) >= f.cfg.IdleToSleepPending {
			f.transition(now, StateSleepPending, ActivityParked)
		}
	case StateSleepPending:
		if now.Sub(f.EnteredAt) >= f.cfg.SleepPendingWindow {
			f.transition(now, StateSuspended, ActivityParked)
		}
	case StateSuspended:
		// Remain Suspended until woken by WakeHint or safe fallback check.
	}
	return f.CollectorState
}

// ApplyWakeHint wakes a Suspended or SleepPending collector back into Idle
// (e.g., invoked by a phone shortcut connecting to car Bluetooth).
func (f *FSM) ApplyWakeHint(now time.Time) bool {
	if f.CollectorState == StateAuthExpired {
		return false
	}
	if f.CollectorState == StateSuspended || f.CollectorState == StateSleepPending || f.CollectorState == StateOffline {
		f.FailureCount = 0
		f.BackoffUntil = time.Time{}
		f.transition(now, StateIdle, f.Activity)
		return true
	}
	return false
}

// MarkPolled records that an upstream poll was attempted at now.
func (f *FSM) MarkPolled(now time.Time) {
	f.LastPollAt = now
}

// NextPollDelay returns the recommended wait interval for active polling, or
// (0, false) if polling is currently disallowed.
func (f *FSM) NextPollDelay(now time.Time) (time.Duration, bool) {
	if f.CollectorState == StateAuthExpired {
		return 0, false
	}
	if f.CollectorState == StateRateLimited || f.CollectorState == StateOffline {
		if now.Before(f.BackoffUntil) {
			return f.BackoffUntil.Sub(now), false
		}
		return 0, true
	}
	if f.CollectorState == StateSleepPending {
		if now.Sub(f.EnteredAt) >= f.cfg.SleepPendingWindow {
			f.transition(now, StateSuspended, ActivityParked)
		} else {
			return f.cfg.SleepPendingWindow - now.Sub(f.EnteredAt), false
		}
	}
	if f.CollectorState == StateIdle && f.Activity == ActivityParked && f.inQuietHours(now) {
		f.transition(now, StateSuspended, ActivityParked)
		return 0, false
	}
	if f.CollectorState == StateSuspended {
		if f.inQuietHours(now) || f.cfg.SafeFallbackPollEvery <= 0 {
			return 0, false
		}
		if f.LastPollAt.IsZero() || now.Sub(f.LastPollAt) >= f.cfg.SafeFallbackPollEvery {
			return 0, true
		}
		return f.cfg.SafeFallbackPollEvery - now.Sub(f.LastPollAt), false
	}

	var interval time.Duration
	switch f.CollectorState {
	case StateDriving:
		interval = f.cfg.DrivingInterval
	case StateCharging:
		interval = f.cfg.ChargingInterval
	default:
		interval = f.cfg.IdleInterval
	}
	if f.LastPollAt.IsZero() || now.Sub(f.LastPollAt) >= interval {
		return 0, true
	}
	return interval - now.Sub(f.LastPollAt), false
}

func (f *FSM) transition(now time.Time, state CollectorState, activity VehicleActivity) {
	if f.CollectorState != state {
		f.CollectorState = state
		f.EnteredAt = now
	}
	f.Activity = activity
}

func (f *FSM) expBackoff() time.Duration {
	base := f.cfg.BaseBackoff
	if base <= 0 {
		base = time.Minute
	}
	maxB := f.cfg.MaxBackoff
	if maxB < base {
		maxB = 30 * time.Minute
	}
	d := base
	for i := 1; i < f.FailureCount && d < maxB; i++ {
		d *= 2
	}
	if d > maxB {
		d = maxB
	}
	return d
}

func (f *FSM) inQuietHours(now time.Time) bool {
	if !f.cfg.QuietHoursEnabled {
		return false
	}
	loc := f.cfg.Location
	if loc == nil {
		loc = time.Local
	}
	t := now.In(loc)
	curMin := t.Hour()*60 + t.Minute()
	startMin, endMin := f.cfg.QuietStartMinute, f.cfg.QuietEndMinute
	if startMin == 0 && endMin == 0 {
		startMin = f.cfg.QuietStartHour * 60
		endMin = f.cfg.QuietEndHour * 60
	}
	if startMin == endMin {
		return false
	}
	if startMin < endMin {
		return curMin >= startMin && curMin < endMin
	}
	return curMin >= startMin || curMin < endMin
}

func isDrivingGear(gear string) bool {
	return gear == "D" || gear == "R" || gear == "N"
}
