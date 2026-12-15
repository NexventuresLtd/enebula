package identity_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// Staff change their own password like customers do, and wrong guesses with a
// stolen access token run into the same lock.
func TestStaffPasswordChange(t *testing.T) {
	h := newHarness(t, devCfg())
	h.addStaff("desk@example.test", "first staff password", "support_agent", bcrypt.MinCost)
	pair, err := h.svc.StaffLogin(t.Context(), "desk@example.test", "first staff password")
	require.NoError(t, err)

	r := h.do(http.MethodPost, "/api/v1/auth/password", map[string]any{
		"current_password": "not it at all", "new_password": "second staff password"}, withBearer(pair.AccessToken))
	assert.Equal(t, http.StatusForbidden, r.status)
	r = h.do(http.MethodPost, "/api/v1/auth/password", map[string]any{
		"new_password": "second staff password"}, withBearer(pair.AccessToken))
	assert.Equal(t, "current_password_required", r.errCode())
	r = h.do(http.MethodPost, "/api/v1/auth/password", map[string]any{
		"current_password": "first staff password", "new_password": "second staff password"}, withBearer(pair.AccessToken))
	require.Equal(t, http.StatusOK, r.status)

	_, err = h.svc.StaffLogin(t.Context(), "desk@example.test", "first staff password")
	assert.Error(t, err)
	_, err = h.svc.StaffLogin(t.Context(), "desk@example.test", "second staff password")
	assert.NoError(t, err)
	r = h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(pair.AccessToken))
	assert.Equal(t, http.StatusUnauthorized, r.status, "older sign-ins ended")
}
