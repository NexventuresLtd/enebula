package admin_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
)

func TestMemberCreation_PasswordShownOnceAndWorksForStaffLogin(t *testing.T) {
	e := newEnv(t)
	s := e.site("Dove Hotel")
	actor, tok := e.staff(identity.RoleEnebulaAdmin, nil)
	path := "/api/v1/admin/organizations/" + s.org.ID.String() + "/members"

	r := e.do(http.MethodPost, path, tok, map[string]any{
		"email": "Manager@Dove.example", "full_name": "Dove Manager", "role": "partner_admin"})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status, "a reason is required")
	assert.Zero(t, e.count(`SELECT count(*) FROM users WHERE email = 'manager@dove.example'`))
	r = e.do(http.MethodPost, path, tok, map[string]any{
		"email": "Manager@Dove.example", "full_name": "Dove Manager", "role": "partner_admin",
		"reason": "Hotel manager onboarding"})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Equal(t, "no-store", r.header.Get("Cache-Control"))
	d := r.data()
	password, _ := d["initial_password"].(string)
	assert.GreaterOrEqual(t, len(password), 16)
	user := d["user"].(map[string]any)
	userID := uuid.MustParse(user["id"].(string))
	assert.Equal(t, "partner_admin", user["role"])
	assert.Equal(t, s.org.ID.String(), user["organization_id"])

	// Only the hash is stored, at the identity service's cost.
	var hash string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT password_hash FROM users WHERE id = $1`, userID).Scan(&hash))
	assert.NotEqual(t, password, hash)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)))
	assert.NotContains(t, e.logs.String(), password, "never logged")
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM organization_members WHERE organization_id = $1 AND user_id = $2
		AND role = 'partner_admin'`, s.org.ID, userID))

	// The manager can sign in (email is case-insensitive) and sees the hotel.
	pair, err := e.ids.StaffLogin(context.Background(), "manager@dove.example", password)
	require.NoError(t, err)
	r = e.do(http.MethodGet, "/api/v1/admin/fleet", pair.AccessToken, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Len(t, r.list(), 1)

	// Audited, with no password, hash or email in the detail.
	rows := e.auditRows("organization.member_create")
	require.Len(t, rows, 1)
	assert.Equal(t, actor.String(), rows[0]["actor_id"])
	assert.Equal(t, "organization:"+s.org.ID.String(), rows[0]["target"])
	assert.Equal(t, userID.String(), rows[0]["detail"].(map[string]any)["user_id"])
	for _, v := range rows[0]["detail"].(map[string]any) {
		assert.NotEqual(t, password, v)
	}
	assert.NotContains(t, rows[0]["detail"], "password")

	// The listing never shows the password again.
	r = e.do(http.MethodGet, path, tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	require.Len(t, r.list(), 1)
	assert.Equal(t, "manager@dove.example", r.list()[0].(map[string]any)["email"])
	assert.NotContains(t, string(r.raw), password)
	assert.NotContains(t, string(r.raw), "initial_password")

	// Duplicate email (any case): 409. Invalid role or email: 400. Unknown org: 404.
	r = e.do(http.MethodPost, path, tok, map[string]any{"email": "MANAGER@dove.example", "full_name": "X",
		"role": "partner_staff", "reason": "second account"})
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "email_taken", r.code())
	for _, b := range []map[string]any{
		{"email": "a@b.example", "full_name": "X", "role": "super_admin", "reason": "onboarding"},
		{"email": "a@b.example", "full_name": "X", "role": "customer", "reason": "onboarding"},
		{"email": "not-an-email", "full_name": "X", "role": "partner_staff", "reason": "onboarding"},
		{"email": "a@b.example", "full_name": "", "role": "partner_staff", "reason": "onboarding"},
	} {
		r = e.do(http.MethodPost, path, tok, b)
		assert.Equal(t, http.StatusBadRequest, r.status, "%v: %s", b, r.raw)
	}
	r = e.do(http.MethodPost, "/api/v1/admin/organizations/"+uuid.NewString()+"/members", tok,
		map[string]any{"email": "z@b.example", "full_name": "Z", "role": "partner_staff", "reason": "onboarding"})
	assert.Equal(t, http.StatusNotFound, r.status)

	// A station manager account is scoped to its organization too.
	r = e.do(http.MethodPost, path, tok, map[string]any{"email": "night@dove.example", "full_name": "Night Desk",
		"role": "station_manager", "reason": "night shift"})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	other := e.site("Not Dove Hotel")
	pair, err = e.ids.StaffLogin(context.Background(), "night@dove.example", r.data()["initial_password"].(string))
	require.NoError(t, err)
	r = e.do(http.MethodGet, "/api/v1/admin/fleet/"+other.charger.ID.String(), pair.AccessToken, nil)
	assert.Equal(t, http.StatusNotFound, r.status)
}

func rolePath(id uuid.UUID) string { return "/api/v1/admin/users/" + id.String() + "/role" }

func TestRoleChange_RevokesRefreshTokensAndFollowsRules(t *testing.T) {
	e := newEnv(t)
	superID, superTok := e.staff(identity.RoleSuperAdmin, nil)
	enebulaID, enebulaTok := e.staff(identity.RoleEnebulaAdmin, nil)
	cust, _, custTok := e.customer()
	require.Equal(t, 1, e.count(`SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND revoked_at IS NULL`, cust))

	// A customer promoted to support: every refresh family revoked, same transaction as the change.
	r := e.do(http.MethodPatch, rolePath(cust), enebulaTok, map[string]any{"role": "support_agent", "reason": "Hired as support"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, "support_agent", r.data()["role"])
	assert.Zero(t, e.count(`SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND revoked_at IS NULL`, cust))
	r = e.do(http.MethodGet, "/api/v1/auth/me", custTok, nil)
	assert.Equal(t, http.StatusUnauthorized, r.status, "the old access token no longer matches the role")
	rows := e.auditRows("user.role_change")
	require.Len(t, rows, 1)
	assert.Equal(t, enebulaID.String(), rows[0]["actor_id"])
	d := rows[0]["detail"].(map[string]any)
	assert.Equal(t, "customer", d["from"])
	assert.Equal(t, "support_agent", d["to"])

	// Nobody changes their own role.
	r = e.do(http.MethodPatch, rolePath(enebulaID), enebulaTok, map[string]any{"role": "super_admin", "reason": "promote me"})
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "cannot_change_own_role", r.code())
	// enebula_admin cannot create or modify a super_admin.
	target, _ := e.staff(identity.RoleOperationsManager, nil)
	r = e.do(http.MethodPatch, rolePath(target), enebulaTok, map[string]any{"role": "super_admin", "reason": "promote"})
	assert.Equal(t, http.StatusForbidden, r.status)
	r = e.do(http.MethodPatch, rolePath(superID), enebulaTok, map[string]any{"role": "support_agent", "reason": "demote"})
	assert.Equal(t, http.StatusForbidden, r.status)
	// super_admin may.
	r = e.do(http.MethodPatch, rolePath(target), superTok, map[string]any{"role": "super_admin", "reason": "promote"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	// Unknown roles are refused.
	r = e.do(http.MethodPatch, rolePath(target), superTok, map[string]any{"role": "root", "reason": "nope"})
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = e.do(http.MethodPatch, rolePath(target), superTok, map[string]any{"role": "support_agent"})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status, "a reason is required")
	r = e.do(http.MethodPatch, rolePath(uuid.New()), superTok, map[string]any{"role": "support_agent", "reason": "who"})
	assert.Equal(t, http.StatusNotFound, r.status)
}

func TestRoleChange_LastSuperAdminCannotBeDemoted(t *testing.T) {
	e := newEnv(t)
	last, _ := e.staff(identity.RoleSuperAdmin, nil)
	// Through the API the last super_admin is unreachable (nobody changes their
	// own role; enebula_admin cannot touch a super_admin), so the guard is
	// checked at the service with a caller that holds the role in its token.
	caller := identity.Principal{UserID: uuid.New(), Role: identity.RoleSuperAdmin}
	_, err := e.svc.ChangeRole(e.ctx, caller, last, identity.RoleEnebulaAdmin, "leave nobody in charge")
	assert.Equal(t, "last_super_admin", apiCode(err))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM users WHERE role = 'super_admin'`))
	assert.Empty(t, e.auditRows("user.role_change"))

	// Two super_admins demoting each other at the same time: at least one stays.
	a, aTok := e.staff(identity.RoleSuperAdmin, nil)
	e.exec(`UPDATE users SET role = 'enebula_admin' WHERE id = $1`, last)
	b, bTok := e.staff(identity.RoleSuperAdmin, nil)
	done := make(chan int, 2)
	go func() {
		done <- e.do(http.MethodPatch, rolePath(b), aTok, map[string]any{"role": "enebula_admin", "reason": "race a"}).status
	}()
	go func() {
		done <- e.do(http.MethodPatch, rolePath(a), bTok, map[string]any{"role": "enebula_admin", "reason": "race b"}).status
	}()
	s1, s2 := <-done, <-done
	assert.False(t, s1 == http.StatusOK && s2 == http.StatusOK, "both demotions cannot succeed (%d, %d)", s1, s2)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM users WHERE role = 'super_admin'`))
}

func apiCode(err error) string {
	var ae *httpx.APIError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}
