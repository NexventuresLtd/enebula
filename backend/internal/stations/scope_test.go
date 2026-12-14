package stations_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/stations"
)

func ids(r resp) []string {
	out := []string{}
	for _, it := range r.list() {
		out = append(out, it.(map[string]any)["id"].(string))
	}
	return out
}

func TestPartnerSeesOnlyOwnStations(t *testing.T) {
	a := newAPI(t)
	mine := a.fixture("Mine Hotel")
	theirs := a.fixture("Their Hotel")

	for _, role := range []identity.Role{identity.RolePartnerAdmin, identity.RolePartnerStaff, identity.RoleStationManager} {
		t.Run(string(role), func(t *testing.T) {
			tok := a.user(role, &mine.org.ID)

			// Lists hold only the caller's organization, whatever the filter says.
			r := a.do(http.MethodGet, "/api/v1/admin/stations", tok, nil)
			require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
			assert.Equal(t, []string{mine.station.ID.String()}, ids(r))
			assert.EqualValues(t, 1, r.meta()["total"])
			r = a.do(http.MethodGet, "/api/v1/admin/stations?organization_id="+theirs.org.ID.String(), tok, nil)
			require.Equal(t, http.StatusOK, r.status)
			assert.Empty(t, r.list(), "filtering on another organization does not widen the scope")

			r = a.do(http.MethodGet, "/api/v1/admin/chargers", tok, nil)
			require.Equal(t, http.StatusOK, r.status)
			assert.Equal(t, []string{mine.charger.ID.String()}, ids(r))
			r = a.do(http.MethodGet, "/api/v1/admin/connectors", tok, nil)
			require.Equal(t, http.StatusOK, r.status)
			assert.Equal(t, []string{mine.connector.ID.String()}, ids(r))
			r = a.do(http.MethodGet, "/api/v1/admin/organizations", tok, nil)
			require.Equal(t, http.StatusOK, r.status)
			assert.Equal(t, []string{mine.org.ID.String()}, ids(r))

			// Detail of own rows works; another organization's rows are 404.
			for _, p := range []string{
				"/api/v1/admin/stations/" + mine.station.ID.String(),
				"/api/v1/admin/chargers/" + mine.charger.ID.String(),
				"/api/v1/admin/connectors/" + mine.connector.ID.String(),
				"/api/v1/admin/organizations/" + mine.org.ID.String(),
			} {
				assert.Equal(t, http.StatusOK, a.do(http.MethodGet, p, tok, nil).status, p)
			}
			for _, p := range []string{
				"/api/v1/admin/stations/" + theirs.station.ID.String(),
				"/api/v1/admin/chargers/" + theirs.charger.ID.String(),
				"/api/v1/admin/connectors/" + theirs.connector.ID.String(),
				"/api/v1/admin/organizations/" + theirs.org.ID.String(),
			} {
				r := a.do(http.MethodGet, p, tok, nil)
				assert.Equal(t, http.StatusNotFound, r.status, "%s: %s", p, r.raw)
				assert.Equal(t, "not_found", r.code())
			}
			// Unknown ids answer exactly the same.
			r = a.do(http.MethodGet, "/api/v1/admin/stations/"+uuid.NewString(), tok, nil)
			assert.Equal(t, http.StatusNotFound, r.status)
		})
	}

	t.Run("no organization means nothing", func(t *testing.T) {
		tok := a.user(identity.RolePartnerAdmin, nil)
		for _, p := range []string{"/api/v1/admin/stations", "/api/v1/admin/chargers",
			"/api/v1/admin/connectors", "/api/v1/admin/organizations"} {
			r := a.do(http.MethodGet, p, tok, nil)
			require.Equal(t, http.StatusOK, r.status, p)
			assert.Empty(t, r.list(), p)
			assert.EqualValues(t, 0, r.meta()["total"], p)
		}
		r := a.do(http.MethodGet, "/api/v1/admin/stations/"+mine.station.ID.String(), tok, nil)
		assert.Equal(t, http.StatusNotFound, r.status)
	})

	t.Run("staff see everything", func(t *testing.T) {
		for _, role := range []identity.Role{identity.RoleSuperAdmin, identity.RoleEnebulaAdmin,
			identity.RoleOperationsManager, identity.RoleSupportAgent} {
			// Even with a membership, staff roles are not narrowed.
			tok := a.user(role, &mine.org.ID)
			r := a.do(http.MethodGet, "/api/v1/admin/stations", tok, nil)
			require.Equal(t, http.StatusOK, r.status)
			assert.ElementsMatch(t, []string{mine.station.ID.String(), theirs.station.ID.String()}, ids(r), role)
			r = a.do(http.MethodGet, "/api/v1/admin/chargers/"+theirs.charger.ID.String(), tok, nil)
			assert.Equal(t, http.StatusOK, r.status, role)
		}
	})
}

func TestScopeFor(t *testing.T) {
	org := uuid.New()
	for _, role := range []identity.Role{identity.RoleSuperAdmin, identity.RoleEnebulaAdmin,
		identity.RoleOperationsManager, identity.RoleSupportAgent} {
		sc := stations.ScopeFor(identity.Principal{Role: role, OrgID: &org})
		assert.True(t, sc.All(), role)
	}
	for _, role := range []identity.Role{identity.RolePartnerAdmin, identity.RolePartnerStaff, identity.RoleStationManager} {
		sc := stations.ScopeFor(identity.Principal{Role: role, OrgID: &org})
		assert.False(t, sc.All(), role)
		got, ok := sc.Org()
		assert.True(t, ok)
		assert.Equal(t, org, got)
		sc = stations.ScopeFor(identity.Principal{Role: role})
		_, ok = sc.Org()
		assert.False(t, ok)
		assert.True(t, sc.None(), "nil OrgID sees nothing")
	}
	assert.True(t, stations.ScopeFor(identity.Principal{Role: identity.RoleCustomer}).None())
	assert.True(t, stations.ScopeFor(identity.Principal{Role: "made_up"}).None(), "unknown roles fail closed")
}

// TestAdminRoutesRBAC: every route against every role. Allowed reads answer
// 200; allowed writes get past the permission check and fail validation (400)
// on an empty body; everything else is 403.
func TestAdminRoutesRBAC(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("RBAC Org")
	tokens := map[identity.Role]string{}
	for _, role := range identity.AllRoles {
		org := &f.org.ID
		tokens[role] = a.user(role, org)
	}
	tariffID := uuid.Nil
	{
		r := a.do(http.MethodPost, "/api/v1/admin/tariffs", tokens[identity.RoleSuperAdmin], map[string]any{
			"name": "t", "scope": "organization", "target_id": f.org.ID})
		require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
		tariffID = uuid.MustParse(r.data()["id"].(string))
	}

	staffRead := []identity.Role{identity.RoleSuperAdmin, identity.RoleEnebulaAdmin, identity.RoleOperationsManager,
		identity.RoleStationManager, identity.RolePartnerAdmin, identity.RolePartnerStaff, identity.RoleSupportAgent}
	orgsWrite := []identity.Role{identity.RoleSuperAdmin, identity.RoleEnebulaAdmin}
	stationsWrite := []identity.Role{identity.RoleSuperAdmin, identity.RoleEnebulaAdmin, identity.RoleOperationsManager}
	tariffsWrite := stationsWrite

	routes := []struct {
		method, path string
		allowed      []identity.Role
		okStatus     int
	}{
		{http.MethodGet, "/api/v1/admin/organizations", staffRead, 200},
		{http.MethodGet, "/api/v1/admin/organizations/" + f.org.ID.String(), staffRead, 200},
		{http.MethodPost, "/api/v1/admin/organizations", orgsWrite, 400},
		{http.MethodPatch, "/api/v1/admin/organizations/" + f.org.ID.String(), orgsWrite, 400},
		{http.MethodGet, "/api/v1/admin/organizations/" + f.org.ID.String() + "/agreements", tariffsWrite, 200},
		{http.MethodPost, "/api/v1/admin/organizations/" + f.org.ID.String() + "/agreements", tariffsWrite, 400},
		{http.MethodGet, "/api/v1/admin/stations", staffRead, 200},
		{http.MethodGet, "/api/v1/admin/stations/" + f.station.ID.String(), staffRead, 200},
		{http.MethodPost, "/api/v1/admin/stations", stationsWrite, 400},
		{http.MethodPatch, "/api/v1/admin/stations/" + f.station.ID.String(), stationsWrite, 400},
		{http.MethodGet, "/api/v1/admin/chargers", staffRead, 200},
		{http.MethodGet, "/api/v1/admin/chargers/" + f.charger.ID.String(), staffRead, 200},
		{http.MethodPost, "/api/v1/admin/chargers", stationsWrite, 400},
		{http.MethodPatch, "/api/v1/admin/chargers/" + f.charger.ID.String(), stationsWrite, 400},
		{http.MethodPost, "/api/v1/admin/chargers/" + uuid.NewString() + "/credentials/rotate", stationsWrite, 404},
		{http.MethodGet, "/api/v1/admin/connectors", staffRead, 200},
		{http.MethodGet, "/api/v1/admin/connectors/" + f.connector.ID.String(), staffRead, 200},
		{http.MethodPost, "/api/v1/admin/connectors", stationsWrite, 400},
		{http.MethodPatch, "/api/v1/admin/connectors/" + f.connector.ID.String(), stationsWrite, 400},
		{http.MethodGet, "/api/v1/admin/tariffs", tariffsWrite, 200},
		{http.MethodGet, "/api/v1/admin/tariffs/" + tariffID.String(), tariffsWrite, 200},
		{http.MethodPost, "/api/v1/admin/tariffs", tariffsWrite, 400},
		{http.MethodPatch, "/api/v1/admin/tariffs/" + tariffID.String(), tariffsWrite, 400},
		{http.MethodPost, "/api/v1/admin/tariffs/" + tariffID.String() + "/versions", tariffsWrite, 400},
		{http.MethodPatch, "/api/v1/admin/tariffs/" + tariffID.String() + "/versions/" + uuid.NewString(), tariffsWrite, 400},
	}
	for _, rt := range routes {
		for _, role := range identity.AllRoles {
			name := fmt.Sprintf("%s %s as %s", rt.method, rt.path, role)
			var body any
			if rt.method != http.MethodGet {
				body = map[string]any{"enabled": "not a bool"} // invalid for every write
				if rt.method == http.MethodPost {
					body = map[string]any{}
				}
			}
			r := a.do(rt.method, rt.path, tokens[role], body)
			want := http.StatusForbidden
			for _, ok := range rt.allowed {
				if ok == role {
					want = rt.okStatus
				}
			}
			assert.Equal(t, want, r.status, "%s: %s", name, r.raw)
		}
		r := a.do(rt.method, rt.path, "", nil)
		assert.Equal(t, http.StatusUnauthorized, r.status, "%s %s without a token", rt.method, rt.path)
	}
}
