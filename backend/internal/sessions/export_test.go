package sessions

// SetBeforeLock installs a hook run between the checks made before the PIN
// and the locked authorization transaction, so tests can change the world in
// between.
func SetBeforeLock(s *Service, fn func()) { s.beforeLock = fn }
