package admin_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// docs/admin-api.md, which the web console is written against, has one
// heading per admin route: none missing, none that does not exist. The access
// table itself is checked against the router (TestCustomerRole403OnEveryAdminRoute).
func TestAdminAPIDoc_ListsEveryRoute(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/admin-api.md")
	require.NoError(t, err)
	documented := map[string]bool{}
	for _, m := range regexp.MustCompile("(?m)^### `([A-Z]+) (/admin[^`]*)`$").FindAllStringSubmatch(string(raw), -1) {
		k := m[1] + " /api/v1" + m[2]
		assert.False(t, documented[k], "%s is documented twice", k)
		documented[k] = true
	}
	for k := range adminAccess {
		assert.True(t, documented[k], "%s is not in docs/admin-api.md", strings.Replace(k, "/api/v1", "", 1))
	}
	for k := range documented {
		_, ok := adminAccess[k]
		assert.True(t, ok, "docs/admin-api.md lists %s, which is not a route", k)
	}
}
