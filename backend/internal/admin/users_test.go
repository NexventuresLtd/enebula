package admin_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
)

const usersPath = "/api/v1/admin/users"

func emails(r resp) []string {
	out := []string{}
	for _, it := range r.list() {
		out = append(out, it.(map[string]any)["email"].(string))
	}
	return out
}

func TestCreateUser_EnebulaStaffAndHotelStaff(t *testing.T) {
	e := newEnv(t)
	s := e.site("Dove Hotel")
	actor, tok := e.staff(identity.RoleEnebulaAdmin, nil)
	_, superTok := e.staff(identity.RoleSuperAdmin, nil)

	r := e.do(http.MethodPost, usersPath, tok, map[string]any{"email": "Agent@Enebula.example", "full_name": "Aline Agent",
		"role": "support_agent", "reason": "New support hire"})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Equal(t, "no-store", r.header.Get("Cache-Control"))
	user := r.data()["user"].(map[string]any)
	password := r.data()["initial_password"].(string)
	assert.GreaterOrEqual(t, len(password), 16)
	assert.Equal(t, "agent@enebula.example", user["email"])
	assert.Nil(t, user["organization_id"])
	assert.Equal(t, true, user["must_change_password"])
	id := uuid.MustParse(user["id"].(string))
	assert.Zero(t, e.count(`SELECT count(*) FROM organization_members WHERE user_id = $1`, id))
	assert.NotContains(t, e.logs.String(), password)

	rows := e.auditRows("user.create")
	require.Len(t, rows, 1)
	assert.Equal(t, actor.String(), rows[0]["actor_id"])
	assert.Equal(t, "user:"+id.String(), rows[0]["target"])
	assert.NotContains(t, rows[0]["detail"], "password")
	assert.NotContains(t, rows[0]["detail"], "email")

	pair, err := e.ids.StaffLogin(context.Background(), "agent@enebula.example", password)
	require.NoError(t, err)
	r = e.do(http.MethodGet, "/api/v1/admin/fleet", pair.AccessToken, nil)
	assert.Equal(t, "password_change_required", r.code(), "the temporary password opens nothing")

	// Hotel staff belong to their organization.
	r = e.do(http.MethodPost, usersPath, tok, map[string]any{"email": "desk@dove.example", "full_name": "Night Desk",
		"role": "station_manager", "organization_id": s.org.ID.String(), "reason": "Night shift"})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	user = r.data()["user"].(map[string]any)
	assert.Equal(t, s.org.ID.String(), user["organization_id"])
	assert.Equal(t, "Dove Hotel", user["organization_name"])

	base := func(over map[string]any) map[string]any {
		b := map[string]any{"email": "x@y.example", "full_name": "X", "role": "support_agent", "reason": "onboarding"}
		for k, v := range over {
			b[k] = v
		}
		return b
	}
	for name, tc := range map[string]struct {
		token  string
		over   map[string]any
		status int
		code   string
	}{
		"hotel role without an organization": {tok, map[string]any{"role": "partner_admin"}, 400, ""},
		"Enebula role with an organization":  {tok, map[string]any{"organization_id": s.org.ID.String()}, 400, ""},
		"customer is not staff":              {tok, map[string]any{"role": "customer"}, 400, ""},
		"unknown role":                       {tok, map[string]any{"role": "root"}, 400, ""},
		"bad email":                          {tok, map[string]any{"email": "nope"}, 400, ""},
		"no reason":                          {tok, map[string]any{"reason": ""}, 422, ""},
		"unknown organization":               {tok, map[string]any{"role": "partner_staff", "organization_id": uuid.NewString()}, 404, ""},
		"email taken":                        {tok, map[string]any{"email": "AGENT@enebula.example"}, 409, "email_taken"},
		"only a super_admin makes another":   {tok, map[string]any{"role": "super_admin"}, 403, "forbidden"},
	} {
		t.Run(name, func(t *testing.T) {
			r := e.do(http.MethodPost, usersPath, tc.token, base(tc.over))
			assert.Equal(t, tc.status, r.status, "%s", r.raw)
			if tc.code != "" {
				assert.Equal(t, tc.code, r.code())
			}
		})
	}
	assert.Zero(t, e.count(`SELECT count(*) FROM users WHERE email = 'x@y.example'`))
	r = e.do(http.MethodPost, usersPath, superTok, base(map[string]any{"role": "super_admin"}))
	assert.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
}

func TestListUsers_FiltersAndSummary(t *testing.T) {
	e := newEnv(t)
	s := e.site("Dove Hotel")
	_, tok := e.staff(identity.RoleSuperAdmin, nil)
	e.customer()
	create := func(email, name, role string, org any) string {
		b := map[string]any{"email": email, "full_name": name, "role": role, "reason": "onboarding"}
		if org != nil {
			b["organization_id"] = org
		}
		r := e.do(http.MethodPost, usersPath, tok, b)
		require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
		return r.data()["user"].(map[string]any)["id"].(string)
	}
	ops := create("ops@enebula.example", "Olivier 100% Ops", "operations_manager", nil)
	create("desk@dove.example", "Night Desk", "station_manager", s.org.ID.String())
	r := e.do(http.MethodPost, usersPath+"/"+ops+"/suspend", tok, map[string]any{"reason": "Left"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	all := e.do(http.MethodGet, usersPath, tok, nil)
	require.Equal(t, http.StatusOK, all.status, "%s", all.raw)
	assert.Len(t, all.list(), 3, "no customers")
	assert.NotContains(t, string(all.raw), "password_hash")

	assert.Equal(t, []string{"desk@dove.example"}, emails(e.do(http.MethodGet, usersPath+"?role=station_manager", tok, nil)))
	assert.Equal(t, []string{"ops@enebula.example"}, emails(e.do(http.MethodGet, usersPath+"?status=suspended", tok, nil)))
	assert.Equal(t, []string{"desk@dove.example"}, emails(e.do(http.MethodGet, usersPath+"?q=night", tok, nil)))
	assert.Equal(t, []string{"desk@dove.example"}, emails(e.do(http.MethodGet, usersPath+"?q=DOVE.ex", tok, nil)))
	assert.Equal(t, []string{"desk@dove.example"}, emails(e.do(http.MethodGet, usersPath+"?q=dove+hotel", tok, nil)), "by organization")
	assert.Equal(t, []string{"ops@enebula.example"}, emails(e.do(http.MethodGet, usersPath+"?q=100%25", tok, nil)), "a wildcard is plain text")
	page := e.do(http.MethodGet, usersPath+"?limit=1", tok, nil)
	assert.Len(t, page.list(), 1)
	assert.EqualValues(t, 3, page.body["meta"].(map[string]any)["total"])
	for _, bad := range []string{"?role=customer", "?role=root", "?status=gone"} {
		assert.Equal(t, http.StatusBadRequest, e.do(http.MethodGet, usersPath+bad, tok, nil).status, bad)
	}

	sum := e.do(http.MethodGet, usersPath+"/summary", tok, nil)
	require.Equal(t, http.StatusOK, sum.status, "%s", sum.raw)
	d := sum.data()
	assert.EqualValues(t, 3, d["total"])
	assert.EqualValues(t, 1, d["suspended"])
	assert.EqualValues(t, 1, d["waiting_first_sign_in"], "active, and still on the temporary password")
	by := d["by_role"].(map[string]any)
	assert.EqualValues(t, 1, by["station_manager"])
	assert.EqualValues(t, 0, by["support_agent"], "every staff role is listed")
	assert.NotContains(t, by, "customer")
}
