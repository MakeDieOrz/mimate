package engine

import (
	"sync"
	"time"
)

// JobKind identifies every upstream request category gated by the global scheduler.
type JobKind string

const (
	JobTelemetryLive JobKind = "telemetry_live"
	JobHistorySync   JobKind = "history_sync"
	JobManualRefresh JobKind = "manual_refresh"
	JobTokenRenew    JobKind = "token_renew"
)

// SleepSafeScheduler enforces global sleep-safe gating across all background
// jobs (live polling, history sync, manual refresh) so no subsystem can bypass
// sleep protection.
type SleepSafeScheduler struct {
	mu   sync.Mutex
	fsms map[int64]*FSM
	cfg  Config
}

// NewSleepSafeScheduler creates a scheduler with the supplied default FSM config.
func NewSleepSafeScheduler(cfg Config) *SleepSafeScheduler {
	return &SleepSafeScheduler{
		fsms: make(map[int64]*FSM),
		cfg:  cfg,
	}
}

// UpdateConfig hot-reloads the sleep-safe FSM configuration for both future and
// already-tracked vehicles without resetting their current states.
func (s *SleepSafeScheduler) UpdateConfig(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
	for _, f := range s.fsms {
		f.cfg = cfg
	}
}

func (s *SleepSafeScheduler) getLocked(vehicleID int64, now time.Time) *FSM {
	f, ok := s.fsms[vehicleID]
	if !ok {
		f = NewFSM(s.cfg, now)
		s.fsms[vehicleID] = f
	}
	return f
}

// ShouldAllow reports whether jobKind is permitted for vehicleID at now.
func (s *SleepSafeScheduler) ShouldAllow(vehicleID int64, jobKind JobKind, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.getLocked(vehicleID, now)

	switch jobKind {
	case JobTokenRenew:
		// Single renewal attempt is allowed even in AuthExpired state.
		return f.CollectorState != StateRateLimited || now.After(f.BackoffUntil)
	case JobHistorySync:
		// Cloud history sync is disallowed during rate limits or auth expiration.
		return f.CollectorState != StateAuthExpired &&
			(f.CollectorState != StateRateLimited || now.After(f.BackoffUntil))
	case JobTelemetryLive, JobManualRefresh:
		_, ok := f.NextPollDelay(now)
		return ok
	default:
		return false
	}
}

// RecordObservation updates a vehicle's FSM after a poll or sync attempt.
func (s *SleepSafeScheduler) RecordObservation(vehicleID int64, now time.Time, obs Observation) CollectorState {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.getLocked(vehicleID, now)
	f.MarkPolled(now)
	return f.Evaluate(now, obs)
}

// WakeHint handles an external wake notification (e.g. phone Bluetooth shortcut).
func (s *SleepSafeScheduler) WakeHint(vehicleID int64, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getLocked(vehicleID, now).ApplyWakeHint(now)
}

// Snapshot returns the current CollectorState and VehicleActivity for a vehicle.
func (s *SleepSafeScheduler) Snapshot(vehicleID int64, now time.Time) (CollectorState, VehicleActivity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.getLocked(vehicleID, now)
	return f.CollectorState, f.Activity
}
