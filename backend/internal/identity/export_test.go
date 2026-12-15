package identity

// Test hooks for identity_test.

// SetCompareHook installs f around every bcrypt comparison the service makes
// (password sign-in, password change). real is false for the dummy
// comparisons that equalise the work; hash is what the password is compared
// with.
func SetCompareHook(s *Service, f func(real bool, hash []byte)) { s.compareHook = f }
