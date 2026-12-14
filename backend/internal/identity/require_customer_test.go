package identity_test

import (
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/server"
)

func TestRequireCustomer(t *testing.T) {
	h := newHarness(t, devCfg())
	// A second app on the same service with a customer-only route.
	app := server.New(server.Deps{Cfg: h.cfg, Pool: h.pool, Redis: h.rdb, Clock: h.clk},
		identity.Mount(h.svc), func(r fiber.Router, _ server.Deps) {
			r.Get("/test/mine", identity.Require(identity.PermSessionsReadOwn), identity.RequireCustomer(),
				func(c fiber.Ctx) error { return httpx.OK(c, fiber.Map{"ok": true}) })
		})
	h.app = app

	r := h.do(http.MethodGet, "/api/v1/test/mine", nil)
	assert.Equal(t, http.StatusUnauthorized, r.status, "no token")

	cust := h.verifyViaService("0788111222")
	r = h.do(http.MethodGet, "/api/v1/test/mine", nil, withBearer(cust.AccessToken))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	for _, role := range []identity.Role{identity.RoleSuperAdmin, identity.RoleEnebulaAdmin} {
		email := string(role) + "@enebularw.com"
		h.addStaff(email, "correct horse battery", string(role), bcrypt.MinCost)
		pair, err := h.svc.StaffLogin(t.Context(), email, "correct horse battery")
		require.NoError(t, err)
		r = h.do(http.MethodGet, "/api/v1/test/mine", nil, withBearer(pair.AccessToken))
		assert.Equal(t, http.StatusForbidden, r.status, "%s holds sessions:read_own but is not a customer", role)
		assert.Equal(t, "forbidden", r.errCode())
	}
}

func TestRequireCustomer_WithoutRequireFailsClosed(t *testing.T) {
	h := newHarness(t, devCfg())
	h.app = server.New(server.Deps{Cfg: h.cfg, Pool: h.pool, Redis: h.rdb, Clock: h.clk},
		identity.Mount(h.svc), func(r fiber.Router, _ server.Deps) {
			r.Get("/test/misused", identity.RequireCustomer(),
				func(c fiber.Ctx) error { return httpx.OK(c, fiber.Map{"ok": true}) })
		})
	r := h.do(http.MethodGet, "/api/v1/test/misused", nil)
	assert.NotEqual(t, http.StatusOK, r.status, "no principal never passes")
}
