package engine

import (
	"testing"
	"time"
)

func TestFSMDrivingToSuspendedAndWakeHint(t *testing.T) {
	cfg := DefaultConfig()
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
