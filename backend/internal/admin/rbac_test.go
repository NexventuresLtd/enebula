package admin_test

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
)

// The access table, written from the requirements and not from the code:
// which roles may call each admin route. Staff are the Enebula roles that see
// the whole network; partner and station roles are tenants.
var (
	R = struct {
		super, enebula, ops, station, pAdmin, pStaff, customer, support identity.Role
	}{
		identity.RoleSuperAdmin, identity.RoleEnebulaAdmin, identity.RoleOperationsManager, identity.RoleStationManager,
		identity.RolePartnerAdmin, identity.RolePartnerStaff, identity.RoleCustomer, identity.RoleSupportAgent,
	}
	chargersRead  = roles(R.super, R.enebula, R.ops, R.station, R.pAdmin, R.pStaff, R.support)
	staffRead     = roles(R.super, R.enebula, R.ops, R.support) // chargers:read + the whole network
	control       = roles(R.super, R.enebula, R.ops, R.station) // chargers:control (tenant scoped)
	networkWrite  = roles(R.super, R.enebula, R.ops)            // stations:write
	tariffsWrite  = roles(R.super, R.enebula, R.ops)            // tariffs:write
	orgsWrite     = roles(R.super, R.enebula)                   // orgs:write
	customersRead = roles(R.super, R.enebula, R.ops, R.support) // customers:read (staff only)
	walletAdjust  = roles(R.super, R.enebula)                   // wallet:adjust
	financeRead   = roles(R.super, R.enebula, R.ops)            // finance:read
	auditRead     = roles(R.super, R.enebula, R.ops)            // audit:read
	pinReset      = roles(R.super, R.enebula)                   // customers:read and wallet:adjust
	_             = []identity.Role{R.customer}                 // customers reach no admin route
)

func roles(rs ...identity.Role) map[identity.Role]bool {
	m := map[identity.Role]bool{}
	for _, r := range rs {
		m[r] = true
	}
	return m
}

var adminAccess = map[string]map[identity.Role]bool{
	// stations (Task 7)
	"GET /api/v1/admin/organizations":                     chargersRead,
	"POST /api/v1/admin/organizations":                    orgsWrite,
	"GET /api/v1/admin/organizations/:id":                 chargersRead,
	"PATCH /api/v1/admin/organizations/:id":               orgsWrite,
	"GET /api/v1/admin/stations":                          chargersRead,
	"POST /api/v1/admin/stations":                         networkWrite,
	"GET /api/v1/admin/stations/:id":                      chargersRead,
	"PATCH /api/v1/admin/stations/:id":                    networkWrite,
	"GET /api/v1/admin/chargers":                          chargersRead,
	"POST /api/v1/admin/chargers":                         networkWrite,
	"GET /api/v1/admin/chargers/:id":                      chargersRead,
	"PATCH /api/v1/admin/chargers/:id":                    networkWrite,
	"POST /api/v1/admin/chargers/:id/credentials/rotate":  networkWrite,
	"GET /api/v1/admin/connectors":                        chargersRead,
	"POST /api/v1/admin/connectors":                       networkWrite,
	"GET /api/v1/admin/connectors/:id":                    chargersRead,
	"PATCH /api/v1/admin/connectors/:id":                  networkWrite,
	"POST /api/v1/admin/stations/:id/qr":                  networkWrite,
	"POST /api/v1/admin/connectors/:id/qr":                networkWrite,
	"GET /api/v1/admin/tariffs":                           tariffsWrite,
	"POST /api/v1/admin/tariffs":                          tariffsWrite,
	"GET /api/v1/admin/tariffs/:id":                       tariffsWrite,
	"PATCH /api/v1/admin/tariffs/:id":                     tariffsWrite,
	"POST /api/v1/admin/tariffs/:id/versions":             tariffsWrite,
	"PATCH /api/v1/admin/tariffs/:id/versions/:versionId": tariffsWrite,
	"GET /api/v1/admin/organizations/:id/agreements":      tariffsWrite,
	"POST /api/v1/admin/organizations/:id/agreements":     tariffsWrite,
	// admin (Task 18)
	"GET /api/v1/admin/dashboard":                         staffRead,
	"GET /api/v1/admin/fleet":                             chargersRead,
	"GET /api/v1/admin/fleet/:id":                         chargersRead,
	"GET /api/v1/admin/sessions":                          chargersRead,
	"GET /api/v1/admin/sessions/:id":                      chargersRead,
	"POST /api/v1/admin/sessions/:id/resolve":             walletAdjust,
	"GET /api/v1/admin/receipts/:id":                      chargersRead,
	"POST /api/v1/admin/chargers/:id/remote-start":        control,
	"POST /api/v1/admin/chargers/:id/remote-stop":         control,
	"POST /api/v1/admin/chargers/:id/reset":               control,
	"POST /api/v1/admin/chargers/:id/change-availability": control,
	"GET /api/v1/admin/alerts":                            chargersRead,
	"POST /api/v1/admin/alerts/:id/acknowledge":           control,
	"GET /api/v1/admin/customers":                         customersRead,
	"GET /api/v1/admin/customers/:id":                     customersRead,
	"POST /api/v1/admin/customers/:id/wallet/adjust":      walletAdjust,
	"POST /api/v1/admin/customers/:id/suspend":            walletAdjust,
	"POST /api/v1/admin/customers/:id/unsuspend":          walletAdjust,
	"POST /api/v1/admin/customers/:id/pin/reset":          pinReset,
	"POST /api/v1/admin/customers/:id/password/reset":     pinReset,
	"GET /api/v1/admin/finance/summary":                   financeRead,
	"GET /api/v1/admin/finance/reconciliation":            financeRead,
	"GET /api/v1/admin/audit-logs":                        auditRead,
	"GET /api/v1/admin/organizations/:id/members":         orgsWrite,
	"POST /api/v1/admin/organizations/:id/members":        orgsWrite,
	"GET /api/v1/admin/users":                             orgsWrite,
	"POST /api/v1/admin/users":                            orgsWrite,
	"GET /api/v1/admin/users/summary":                     orgsWrite,
	"PATCH /api/v1/admin/users/:id/role":                  orgsWrite,
	"POST /api/v1/admin/users/:id/suspend":                orgsWrite,
	"POST /api/v1/admin/users/:id/unsuspend":              orgsWrite,
	"POST /api/v1/admin/users/:id/password/reset":         orgsWrite,
}

// TestCustomerRole403OnEveryAdminRoute walks every route registered under
// /api/v1/admin: 401 without a token; for each of the 8 roles, 403 when the
// table denies it and anything but 403 (and 401) when it allows it. A route
// missing from the table fails the test, so a new route cannot ship without
// an access decision.
func TestCustomerRole403OnEveryAdminRoute(t *testing.T) {
	e := newEnv(t)
	s := e.site("RBAC Hotel")
	tokens := map[identity.Role]string{}
	for _, role := range identity.AllRoles {
		tokens[role] = e.token(role, &s.org.ID)
	}

	seen := map[string]bool{}
	var keys []string
	for _, rt := range e.app.GetRoutes(true) {
		if rt.Method == http.MethodHead || !strings.HasPrefix(rt.Path, "/api/v1/admin") {
			continue
		}
		k := rt.Method + " " + rt.Path
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	require.NotEmpty(t, keys)
	for k := range adminAccess {
		assert.True(t, seen[k], "table lists %s but no such route is registered", k)
	}

	for _, k := range keys {
		allowed, ok := adminAccess[k]
		if !assert.True(t, ok, "route %s has no entry in the access table", k) {
			continue
		}
		method, path, _ := strings.Cut(k, " ")
		target := strings.NewReplacer(":versionId", uuid.NewString(), ":id", uuid.NewString()).Replace(path)
		var body any
		if method != http.MethodGet {
			body = map[string]any{}
		}
		r := e.do(method, target, "", body)
		assert.Equal(t, http.StatusUnauthorized, r.status, "%s without a token: %s", k, r.raw)
		for _, role := range identity.AllRoles {
			r := e.do(method, target, tokens[role], body)
			name := fmt.Sprintf("%s as %s", k, role)
			if allowed[role] {
				assert.NotEqual(t, http.StatusForbidden, r.status, "%s: %s", name, r.raw)
				assert.NotEqual(t, http.StatusUnauthorized, r.status, "%s: %s", name, r.raw)
			} else {
				assert.Equal(t, http.StatusForbidden, r.status, "%s: %s", name, r.raw)
			}
		}
	}
}
