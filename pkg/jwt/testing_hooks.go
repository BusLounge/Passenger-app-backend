package jwt

import "time"

// Test hooks: the tests live in test/, outside this package, so the few private
// pieces they check are exposed here. Do not use these outside tests.

// SettingsForTest returns the secrets and expiries the service was built with.
func (s *Service) SettingsForTest() (accessSecret, refreshSecret string, accessExpiry, refreshExpiry time.Duration) {
	return s.accessSecret, s.refreshSecret, s.accessTokenExpiry, s.refreshTokenExpiry
}
