package identity_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/enebula/charge/internal/identity"
)

// TestRBACMatrix asserts every role against every permission. The expected
// table is written out in full on purpose: a change to rbac.go must be matched
// by a deliberate change here.
func TestRBACMatrix(t *testing.T) {
	perms := []identity.Permission{
		"stations:write", "chargers:read", "chargers:control", "tariffs:write", "customers:read", "wallet:adjust",
		"finance:read", "orgs:write", "audit:read", "partner:read", "sessions:start", "sessions:read_own",
	}
	const Y, N = true, false
	//                                    st:w ch:r ch:c tf:w cu:r wa:a fi:r or:w au:r pa:r se:s se:o
	expected := map[identity.Role][12]bool{
		"super_admin":        {Y, Y, Y, Y, Y, Y, Y, Y, Y, Y, Y, Y},
		"enebula_admin":      {Y, Y, Y, Y, Y, Y, Y, Y, Y, Y, Y, Y},
		"operations_manager": {Y, Y, Y, Y, Y, N, Y, N, Y, N, N, N},
		"station_manager":    {N, Y, Y, N, N, N, N, N, N, N, N, N},
		"partner_admin":      {N, Y, N, N, N, N, N, N, N, Y, N, N},
		"partner_staff":      {N, Y, N, N, N, N, N, N, N, Y, N, N},
		"customer":           {N, N, N, N, N, N, N, N, N, N, Y, Y},
		"support_agent":      {N, Y, N, N, Y, N, N, N, N, N, N, N},
	}

	assert.Len(t, identity.AllRoles, 8)
	assert.ElementsMatch(t, perms, identity.AllPermissions)
	for _, role := range identity.AllRoles {
		row, ok := expected[role]
		if !assert.True(t, ok, "role %s missing from the expected table", role) {
			continue
		}
		for i, p := range perms {
			assert.Equal(t, row[i], identity.Can(role, p), "%s / %s", role, p)
		}
	}

	assert.False(t, identity.Can("root", "chargers:read"), "unknown roles get nothing")
	assert.False(t, identity.Can("super_admin", "chargers:delete"), "unknown permissions are denied, even to super_admin")
	assert.False(t, identity.Can("", ""))
}
