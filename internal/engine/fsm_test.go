package engine

import (
	"testing"
	"time"
)

func TestFSMDrivingToSuspendedAndWakeHint(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SafeFallbackPollEvery = 0
	cfg.IdleToSleepPending = 5 * time.Minute
	cfg.SleepPendingWindow = 10 * time.Minute
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	f := NewFSM(cfg, now)
	if st := f.Evaluate(now, Observation{Gear: "D"}); st != StateDriving || f.Activity != ActivityDriving {
		t.Fatalf("expected Driving, got %s/%s", st, f.Activity)
	}

	now = now.Add(time.Minute)
	if st := f.Evaluate(now, Observation{Gear: "P"}); st != StateIdle || f.Activity != ActivityParked {
		t.Fatalf("expected Idle/Parked, got %s/%s", st, f.Activity)
	}

	// After 5 minutes parked -> SleepPending (polling paused).
	now = now.Add(5 * time.Minute)
	if st := f.Evaluate(now, Observation{Gear: "P"}); st != StateSleepPending {
		t.Fatalf("expected SleepPending, got %s", st)
	}
	if _, ok := f.NextPollDelay(now); ok {
		t.Fatal("polling must be paused during SleepPending")
	}

	// After 10 minutes in SleepPending -> Suspended.
	now = now.Add(10 * time.Minute)
	if st := f.Evaluate(now, Observation{Gear: "P"}); st != StateSuspended {
		t.Fatalf("expected Suspended, got %s", st)
	}
	if _, ok := f.NextPollDelay(now); ok {
		t.Fatal("polling must stay paused during Suspended when fallback=0")
	}

	// WakeHint recovers Suspended -> Idle immediately.
	if !f.ApplyWakeHint(now.Add(time.Minute)) || f.CollectorState != StateIdle {
		t.Fatalf("expected WakeHint to move to Idle, got %s", f.CollectorState)
	}
}

func TestFSMAuthCircuitBreakerAndRateLimitBackoff(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseBackoff = 2 * time.Minute
	cfg.MaxBackoff = 10 * time.Minute
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	s := NewSleepSafeScheduler(cfg)
	if st := s.RecordObservation(1, now, Observation{RateLimited: true}); st != StateRateLimited {
		t.Fatalf("expected RateLimited, got %s", st)
	}
	if s.ShouldAllow(1, JobTelemetryLive, now.Add(time.Minute)) {
		t.Fatal("must block telemetry during rate limit backoff")
	}
	if !s.ShouldAllow(1, JobTelemetryLive, now.Add(3*time.Minute)) {
		t.Fatal("should allow telemetry after backoff expires")
	}

	// AuthExpired halts live polling and wake-hints.
	if st := s.RecordObservation(1, now.Add(4*time.Minute), Observation{AuthExpired: true}); st != StateAuthExpired {
		t.Fatalf("expected AuthExpired, got %s", st)
	}
	if s.WakeHint(1, now.Add(5*time.Minute)) {
		t.Fatal("WakeHint must not bypass AuthExpired circuit breaker")
	}
	if s.ShouldAllow(1, JobTelemetryLive, now.Add(time.Hour)) {
		t.Fatal("must block live polling while AuthExpired")
	}
	if !s.ShouldAllow(1, JobTokenRenew, now.Add(time.Hour)) {
		t.Fatal("token renewal must remain allowed in AuthExpired")
	}
}

func TestFSMQuietHoursSuppressesFallback(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := DefaultConfig()
	cfg.QuietHoursEnabled = true
	cfg.QuietStartHour = 23
	cfg.QuietEndHour = 7
	cfg.SafeFallbackPollEvery = 30 * time.Minute
	cfg.Location = loc

	f := NewFSM(cfg, time.Date(2026, 12, 21, 1, 0, 0, 0, loc))
	f.CollectorState = StateSuspended
	f.LastPollAt = time.Date(2026, 12, 20, 22, 0, 0, 0, loc)

	// 01:00 is in quiet hours -> denied.
	if _, ok := f.NextPollDelay(time.Date(2026, 12, 21, 1, 0, 0, 0, loc)); ok {
		t.Fatal("fallback poll must be suppressed during quiet hours")
	}
	// 08:00 is outside quiet hours -> allowed.
	if _, ok := f.NextPollDelay(time.Date(2026, 12, 21, 8, 0, 0, 0, loc)); !ok {
		t.Fatal("fallback poll should be allowed outside quiet hours")
	}
}

func TestParseQuietHoursAndIdleQuietSuspend(t *testing.T) {
	sh, eh, ok := ParseQuietHours("00:00-06:00")
	if !ok || sh != 0 || eh != 6 {
		t.Fatalf("unexpected ParseQuietHours result: %d-%d ok=%v", sh, eh, ok)
	}
	sh, eh, ok = ParseQuietHours("23-7")
	if !ok || sh != 23 || eh != 7 {
		t.Fatalf("unexpected ParseQuietHours short form: %d-%d ok=%v", sh, eh, ok)
	}
	if _, _, ok := ParseQuietHours("05:00-05:00"); ok {
		t.Fatal("expected equal start/end hours to be rejected")
	}

	loc := time.FixedZone("CST", 8*3600)
	t.Setenv("MIMATE_QUIET_HOURS", "00:00-06:00")
	t.Setenv("MIMATE_IDLE_TO_SLEEP_MINUTES", "4")
	cfg := ConfigFromEnv()
	if !cfg.QuietHoursEnabled || cfg.QuietStartHour != 0 || cfg.QuietEndHour != 6 || cfg.IdleToSleepPending != 4*time.Minute {
		t.Fatalf("unexpected ConfigFromEnv: %+v", cfg)
	}

	quietTime := time.Date(2026, 12, 21, 2, 30, 0, 0, loc)
	f := NewFSM(cfg, quietTime)
	f.Evaluate(quietTime, Observation{Gear: "P"}) // Idle / Parked
	if _, allow := f.NextPollDelay(quietTime); allow || f.CollectorState != StateSuspended {
		t.Fatalf("expected parked Idle to immediately suspend in quiet hours, state=%s allow=%v", f.CollectorState, allow)
	}

	// Driving and Charging must remain allowed during quiet hours.
	fDrive := NewFSM(cfg, quietTime)
	fDrive.Evaluate(quietTime, Observation{Gear: "D"})
	if _, allow := fDrive.NextPollDelay(quietTime); !allow {
		t.Fatal("Driving must remain allowed during quiet hours")
	}
	fChg := NewFSM(cfg, quietTime)
	fChg.Evaluate(quietTime, Observation{Gear: "P", IsCharging: true})
	if _, allow := fChg.NextPollDelay(quietTime); !allow {
		t.Fatal("Charging must remain allowed during quiet hours")
	}
}

func TestSchedulerUpdateConfigHotReload(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	quietTime := time.Date(2026, 12, 21, 2, 0, 0, 0, loc)
	sched := NewSleepSafeScheduler(ConfigFromValues("", 0, 5, 12))

	// Initially quiet hours disabled -> parked Idle polls are allowed once interval elapses.
	sched.RecordObservation(1, quietTime, Observation{Gear: "P"})
	if !sched.ShouldAllow(1, JobTelemetryLive, quietTime.Add(2*time.Minute)) {
		t.Fatal("expected polling allowed before quiet hours enabled")
	}

	// Enable quiet hours covering 00:00-06:00 via hot-reload.
	sched.UpdateConfig(ConfigFromValues("00:00-06:00", 0, 5, 12))
	if sched.ShouldAllow(1, JobTelemetryLive, quietTime.Add(2*time.Minute)) {
		t.Fatal("expected parked Idle vehicle to suspend immediately after hot-reloading quiet hours")
	}
	if st, _ := sched.Snapshot(1, quietTime.Add(2*time.Minute)); st != StateSuspended {
		t.Fatalf("expected Suspended state after quiet-hours hot reload, got %s", st)
	}

	// Wake back to Idle, disable quiet hours with fallback enabled -> polls allowed again.
	sched.WakeHint(1, quietTime.Add(3*time.Minute))
	sched.UpdateConfig(ConfigFromValues("", 30, 5, 12))
	if !sched.ShouldAllow(1, JobTelemetryLive, quietTime.Add(4*time.Minute)) {
		t.Fatal("expected polling allowed after disabling quiet hours via UpdateConfig")
	}
}

func TestFSMDefaultFallbackAndMinuteQuietHours(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := DefaultConfig()
	if cfg.SafeFallbackPollEvery != 5*time.Minute {
		t.Fatalf("expected default SafeFallbackPollEvery=5m, got %v", cfg.SafeFallbackPollEvery)
	}
	cfg.Location = loc

	// Suspended vehicle allows fallback probe after 5m, wakes to Driving when gear=D, stays Suspended when parked.
	base := time.Date(2026, 12, 23, 9, 0, 0, 0, loc)
	f := NewFSM(cfg, base)
	f.CollectorState = StateSuspended
	f.Activity = ActivityParked
	f.LastPollAt = base
	if _, ok := f.NextPollDelay(base.Add(4 * time.Minute)); ok {
		t.Fatal("fallback probe must wait full 5m interval")
	}
	if _, ok := f.NextPollDelay(base.Add(5 * time.Minute)); !ok {
		t.Fatal("fallback probe should fire after 5m when outside quiet hours")
	}
	if st := f.Evaluate(base.Add(5*time.Minute), Observation{Gear: "P"}); st != StateSuspended {
		t.Fatalf("expected parked observation during fallback to stay Suspended, got %s", st)
	}
	if st := f.Evaluate(base.Add(10*time.Minute), Observation{Gear: "D"}); st != StateDriving {
		t.Fatalf("expected Driving observation during fallback to resume Driving, got %s", st)
	}

	// Minute-precision quiet hours: 23:30-06:30 and same-hour 00:15-00:45.
	sm, em, ok := ParseQuietHoursMinutes("23:30-06:30")
	if !ok || sm != 23*60+30 || em != 6*60+30 {
		t.Fatalf("unexpected ParseQuietHoursMinutes(23:30-06:30): %d-%d ok=%v", sm, em, ok)
	}
	qCfg := ConfigFromValues("23:30-06:30", 5, 5, 12)
	qf := NewFSM(qCfg, base)
	qf.CollectorState = StateSuspended
	qf.LastPollAt = time.Date(2026, 12, 23, 22, 0, 0, 0, loc)
	if _, allow := qf.NextPollDelay(time.Date(2026, 12, 23, 23, 29, 0, 0, loc)); !allow {
		t.Fatal("23:29 must be outside 23:30-06:30 quiet window")
	}
	if _, allow := qf.NextPollDelay(time.Date(2026, 12, 23, 23, 30, 0, 0, loc)); allow {
		t.Fatal("23:30 must be inside 23:30-06:30 quiet window")
	}
	if _, allow := qf.NextPollDelay(time.Date(2026, 12, 24, 6, 29, 0, 0, loc)); allow {
		t.Fatal("06:29 must be inside 23:30-06:30 quiet window")
	}
	if _, allow := qf.NextPollDelay(time.Date(2026, 12, 24, 6, 30, 0, 0, loc)); !allow {
		t.Fatal("06:30 must be outside 23:30-06:30 quiet window")
	}

	sameHour := ConfigFromValues("00:15-00:45", 5, 5, 12)
	sf := NewFSM(sameHour, base)
	sf.CollectorState = StateSuspended
	sf.LastPollAt = time.Date(2026, 12, 22, 23, 0, 0, 0, loc)
	if _, allow := sf.NextPollDelay(time.Date(2026, 12, 23, 0, 20, 0, 0, loc)); allow {
		t.Fatal("00:20 must be inside same-hour quiet window 00:15-00:45")
	}
	if _, allow := sf.NextPollDelay(time.Date(2026, 12, 23, 0, 50, 0, 0, loc)); !allow {
		t.Fatal("00:50 must be outside same-hour quiet window 00:15-00:45")
	}
}
