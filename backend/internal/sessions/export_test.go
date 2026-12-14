package sessions

import "time"

// SetBeforeLock installs a hook run between the checks made before the PIN
// and the locked authorization transaction, so tests can change the world in
// between.
func SetBeforeLock(s *Service, fn func()) { s.beforeLock = fn }

// SetWorkerHooks replaces the worker's ticker with ticks and reports each
// pass to after.
func SetWorkerHooks(w *Worker, ticks <-chan time.Time, after func(int, error)) {
	w.ticks, w.afterTick = ticks, after
}
