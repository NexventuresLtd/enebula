package identity_test

import (
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/server"
)

func TestRequireAuthenticated_AnyRoleButNotSuspended(t *testing.T) {
	h := newHarness(t, devCfg())
	h.app = server.New(server.Deps{Cfg: h.cfg, Pool: h.pool, Redis: h.rdb, Clock: h.clk},
		identity.Mount(h.svc), func(r fiber.Router, _ server.Deps) {
			r.Post("/test/any", identity.RequireAuthenticated(), func(c fiber.Ctx) error {
				p, ok := identity.PrincipalFrom(c)
				return httpx.OK(c, fiber.Map{"ok": ok, "role": p.Role})
			})
		})

	r := h.do(http.MethodPost, "/api/v1/test/any", nil)
	assert.Equal(t, http.StatusUnauthorized, r.status, "no token")
	r = h.do(http.MethodPost, "/api/v1/test/any", nil, withBearer("not-a-token"))
	assert.Equal(t, http.StatusUnauthorized, r.status, "bad token")

	cust := h.verifyViaService("0788111333")
	r = h.do(http.MethodPost, "/api/v1/test/any", nil, withBearer(cust.AccessToken))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	// A staff role that holds none of the customer permissions still passes.
	h.addStaff("support@enebularw.com", "correct horse battery", string(identity.RoleSupportAgent), bcrypt.MinCost)
	pair, err := h.svc.StaffLogin(t.Context(), "support@enebularw.com", "correct horse battery")
	require.NoError(t, err)
	r = h.do(http.MethodPost, "/api/v1/test/any", nil, withBearer(pair.AccessToken))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	h.suspend(h.userIDByPhone("+250788111333"))
	r = h.do(http.MethodPost, "/api/v1/test/any", nil, withBearer(cust.AccessToken))
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "account_suspended", r.errCode())
}

func TestPrincipalOf(t *testing.T) {
	h := newHarness(t, devCfg())
	h.verifyViaService("0788111444")
	id := h.userIDByPhone("+250788111444")

	p, err := h.svc.PrincipalOf(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, id, p.UserID)
	assert.Equal(t, identity.RoleCustomer, p.Role)
	assert.Nil(t, p.OrgID)

	_, err = h.svc.PrincipalOf(t.Context(), uuid.New())
	var he *httpx.APIError
	require.ErrorAs(t, err, &he)
	assert.Equal(t, http.StatusUnauthorized, he.Status, "an unknown user")

	h.suspend(id)
	_, err = h.svc.PrincipalOf(t.Context(), id)
	require.ErrorAs(t, err, &he)
	assert.Equal(t, "account_suspended", he.Code)
}
