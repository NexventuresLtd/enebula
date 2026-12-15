package admin_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
)

// replacePassword changes a temporary password through the API and returns
// the new session.
func replacePassword(e *env, token, temporary string) identity.TokenPair {
	e.t.Helper()
	r := e.do(http.MethodPost, "/api/v1/auth/password", token, map[string]any{
		"current_password": temporary, "new_password": "my very own passphrase"})
	require.Equal(e.t, http.StatusOK, r.status, "%s", r.raw)
	tok, _ := r.data()["access_token"].(string)
	require.NotEmpty(e.t, tok)
	return identity.TokenPair{AccessToken: tok}
}

func TestResetCustomerPassword_RecoversTheAccount(t *testing.T) {
	e := newEnv(t)
	actor, tok := e.staff(identity.RoleEnebulaAdmin, nil)
	u, _, oldTok := e.customerWithPhone("+250780000077")
	path := "/api/v1/admin/customers/" + u.String() + "/password/reset"

	r := e.do(http.MethodPost, path, tok, map[string]any{"reason": "Forgot password, identity checked"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, "no-store", r.header.Get("Cache-Control"))
	temp, _ := r.data()["temporary_password"].(string)
	require.GreaterOrEqual(t, len(temp), 16)
	assert.NotContains(t, e.logs.String(), temp)

	// Every older sign-in ends at once.
	assert.Equal(t, http.StatusUnauthorized, e.do(http.MethodGet, "/api/v1/auth/me", oldTok, nil).status)

	// Audited without the password.
	rows := e.auditRows("customer.password_reset")
	require.Len(t, rows, 1)
	assert.Equal(t, actor.String(), rows[0]["actor_id"])
	for _, v := range rows[0]["detail"].(map[string]any) {
		assert.NotEqual(t, temp, v)
	}

	// The detail says what is pending.
	d := e.do(http.MethodGet, "/api/v1/admin/customers/"+u.String(), tok, nil).data()["customer"].(map[string]any)
	assert.Equal(t, true, d["has_password"])
	assert.Equal(t, true, d["must_change_password"])
	assert.Nil(t, d["sign_in_locked_until"])

	// The customer signs in with it and replaces it.
	pair, err := e.ids.PasswordLogin(e.ctx, "0780000077", temp)
	require.NoError(t, err)
	replacePassword(e, pair.AccessToken, temp)
	assert.Zero(t, e.count(`SELECT count(*) FROM users WHERE id = $1 AND must_change_password`, u))

	// Staff are not reached through the customer route, nor the reverse.
	staff, _ := e.staff(identity.RoleSupportAgent, nil)
	r = e.do(http.MethodPost, "/api/v1/admin/customers/"+staff.String()+"/password/reset", tok, map[string]any{"reason": "wrong route"})
	assert.Equal(t, http.StatusNotFound, r.status)
	r = e.do(http.MethodPost, "/api/v1/admin/users/"+u.String()+"/password/reset", tok, map[string]any{"reason": "wrong route"})
	assert.Equal(t, http.StatusNotFound, r.status)
}

func TestResetStaffPassword_Rules(t *testing.T) {
	e := newEnv(t)
	superID, superTok := e.staff(identity.RoleSuperAdmin, nil)
	adminID, adminTok := e.staff(identity.RoleEnebulaAdmin, nil)
	path := func(id uuid.UUID) string { return "/api/v1/admin/users/" + id.String() + "/password/reset" }
	body := map[string]any{"reason": "Lost password"}

	r := e.do(http.MethodPost, path(adminID), adminTok, body)
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "cannot_reset_own_password", r.code())
	r = e.do(http.MethodPost, path(superID), adminTok, body)
	assert.Equal(t, http.StatusForbidden, r.status, "only a super_admin resets a super_admin")

	r = e.do(http.MethodPost, path(adminID), superTok, body)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, http.StatusUnauthorized, e.do(http.MethodGet, "/api/v1/auth/me", adminTok, nil).status)
	require.Len(t, e.auditRows("user.password_reset"), 1)
}

// A top-up still under way would be credited to a staff account.
func TestRoleChange_RefusesCustomerWithPendingTopup(t *testing.T) {
	e := newEnv(t)
	u, _, _ := e.customer()
	e.payment(u, 5000, "pending", e.clk.Now())
	r := e.do(http.MethodPatch, rolePath(u), e.admin(), map[string]any{"role": "support_agent", "reason": "Hired"})
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "customer_not_settled", r.code())
}
