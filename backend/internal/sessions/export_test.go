package sessions

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// SetBeforeLock installs a hook run between the checks made before the PIN
// and the locked authorization transaction, so tests can change the world in
// between.
func SetBeforeLock(s *Service, fn func()) { s.beforeLock = fn }

// SetWorkerHooks replaces the worker's ticker with ticks and reports each
// pass to after.
func SetWorkerHooks(w *Worker, ticks <-chan time.Time, after func(int, error)) {
	w.ticks, w.afterTick = ticks, after
}

// SetStopRetryWait replaces the wait between RemoteStop tries (10 s).
func SetStopRetryWait(s *Service, fn func(ctx context.Context, d time.Duration) bool) {
	s.retryWait = fn
}

// SetExpireHook runs fn before each stalled start ExpireStalledStarts handles.
func SetExpireHook(s *Service, fn func(id uuid.UUID)) { s.expireHook = fn }

// SetLoopHooks replaces the watchdog's ticker with ticks and reports each
// pass of RunWatchdog and RunReconciler to after.
func SetLoopHooks(s *Service, ticks <-chan time.Time, after func(what string, n int, err error)) {
	s.watchdogTicks, s.afterPass = ticks, after
}

// SetAfterStaffAudit runs fn after a staff action's audit row is written; an
// error rolls the action back.
func SetAfterStaffAudit(s *Service, fn func(action string) error) { s.afterStaffAudit = fn }

// Re-exported limits, so tests follow the constants.
const (
	StopTries         = stopTries
	StopRetryDelay    = stopRetryDelay
	MaxOrphanAttempts = maxOrphanAttempts
	MaxOrphansPerPass = maxOrphansPerPass
	AutoStopCap       = autoStopCap
	LostContactDefer  = lostContactDefer
)
