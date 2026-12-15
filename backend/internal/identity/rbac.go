package identity

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/enebula/charge/internal/httpx"
)

// Role is a user's role (users.role). Global roles see the whole network;
// partner and station roles are scoped to their organization by the handlers
// that serve them, using Principal.OrgID.
type Role string

// The roles, as the users_role_valid constraint lists them.
const (
	RoleSuperAdmin        Role = "super_admin"
	RoleEnebulaAdmin      Role = "enebula_admin"
	RoleOperationsManager Role = "operations_manager"
	RoleStationManager    Role = "station_manager"
	RolePartnerAdmin      Role = "partner_admin"
	RolePartnerStaff      Role = "partner_staff"
	RoleCustomer          Role = "customer"
	RoleSupportAgent      Role = "support_agent"
)

// AllRoles lists every role.
var AllRoles = []Role{
	RoleSuperAdmin, RoleEnebulaAdmin, RoleOperationsManager, RoleStationManager,
	RolePartnerAdmin, RolePartnerStaff, RoleCustomer, RoleSupportAgent,
}

// Permission is one thing an endpoint can require.
type Permission string

// The permissions.
const (
	PermStationsWrite   Permission = "stations:write"
	PermChargersRead    Permission = "chargers:read"
	PermChargersControl Permission = "chargers:control"
	PermTariffsWrite    Permission = "tariffs:write"
	PermCustomersRead   Permission = "customers:read"
	PermWalletAdjust    Permission = "wallet:adjust"
	PermFinanceRead     Permission = "finance:read"
	PermOrgsWrite       Permission = "orgs:write"
	PermAuditRead       Permission = "audit:read"
	PermPartnerRead     Permission = "partner:read"
	PermSessionsStart   Permission = "sessions:start"
	PermSessionsReadOwn Permission = "sessions:read_own"
)

// AllPermissions lists every permission.
var AllPermissions = []Permission{
	PermStationsWrite, PermChargersRead, PermChargersControl, PermTariffsWrite, PermCustomersRead, PermWalletAdjust,
	PermFinanceRead, PermOrgsWrite, PermAuditRead, PermPartnerRead, PermSessionsStart, PermSessionsReadOwn,
}

// grants is the RBAC matrix. Anything not listed is denied.
var grants = func() map[Role]map[Permission]bool {
	m := map[Role][]Permission{
		RoleSuperAdmin:   AllPermissions,
		RoleEnebulaAdmin: AllPermissions,
		RoleOperationsManager: {
			PermStationsWrite, PermChargersRead, PermChargersControl, PermTariffsWrite,
			PermCustomersRead, PermFinanceRead, PermAuditRead,
		},
		RoleStationManager: {PermChargersRead, PermChargersControl},
		RolePartnerAdmin:   {PermPartnerRead, PermChargersRead},
		RolePartnerStaff:   {PermPartnerRead, PermChargersRead},
		RoleCustomer:       {PermSessionsStart, PermSessionsReadOwn},
		RoleSupportAgent:   {PermCustomersRead, PermChargersRead},
	}
	out := make(map[Role]map[Permission]bool, len(m))
	for r, ps := range m {
		out[r] = make(map[Permission]bool, len(ps))
		for _, p := range ps {
			out[r][p] = true
		}
	}
	return out
}()

// Can reports whether role r holds permission p.
func Can(r Role, p Permission) bool { return grants[r][p] }

func validRole(r Role) bool {
	_, ok := grants[r]
	return ok
}

// permissionsOf lists r's permissions in the canonical order.
func permissionsOf(r Role) []Permission {
	out := []Permission{}
	for _, p := range AllPermissions {
		if Can(r, p) {
			out = append(out, p)
		}
	}
	return out
}

// Principal is the authenticated caller.
type Principal struct {
	UserID uuid.UUID
	Role   Role
	OrgID  *uuid.UUID // the user's organization (organization_members); nil when none
	// TokenVersion is users.token_version when the access token was issued
	// ("tv" claim); a token whose version is behind the user's is refused.
	TokenVersion int
}

const (
	localsService    = "identity.service"
	localsPrincipal  = "identity.principal"
	localsMustChange = "identity.must_change_password"
)

// PrincipalFrom returns the caller authenticated by Require (or the
// authentication step of /auth/me) earlier in the chain.
func PrincipalFrom(c fiber.Ctx) (Principal, bool) {
	p, ok := c.Locals(localsPrincipal).(Principal)
	return p, ok
}

var (
	errUnauthorized = httpx.NewError(http.StatusUnauthorized, "unauthorized", "Please sign in again.")
	errForbidden    = httpx.NewError(http.StatusForbidden, "forbidden", "You do not have access to this.")
	errNotMounted   = errors.New("identity: Require used on a route without the identity middleware (mount identity first)")
	errNoPrincipal  = errors.New("identity: RequireCustomer used on a route without Require before it")
)

// Require authenticates the bearer access token and checks that its role
// holds p: 401 unauthorized for a missing, invalid or expired token (or one
// whose user no longer exists or changed role), 403 account_suspended for a
// suspended user, 403 password_change_required for a user who must
// change their password (must_change_password, read per request; only
// /auth/password, /auth/me, /auth/refresh and /auth/logout stay open, and
// they do not use Require), 403 forbidden for a missing permission. It relies
// on the middleware installed by Mount, which must be the first mount.
func Require(p Permission) fiber.Handler {
	return func(c fiber.Ctx) error {
		pr, err := authenticate(c)
		if err != nil {
			return err
		}
		if passwordChangeDue(c) {
			return errPasswordChangeRequired
		}
		if !Can(pr.Role, p) {
			return errForbidden
		}
		return c.Next()
	}
}

// RequireAuthenticated authenticates the bearer access token like Require
// but asks for no permission: any role, suspended users excepted (403
// account_suspended) and users who must change their password (403
// password_change_required), passes. For endpoints every signed-in user may call,
// such as the realtime socket ticket.
func RequireAuthenticated() fiber.Handler {
	return func(c fiber.Ctx) error {
		if _, err := authenticate(c); err != nil {
			return err
		}
		if passwordChangeDue(c) {
			return errPasswordChangeRequired
		}
		return c.Next()
	}
}

// passwordChangeDue reports whether the authenticated user, customer or
// staff, must replace a temporary password first. authenticate ran before.
func passwordChangeDue(c fiber.Ctx) bool {
	due, _ := c.Locals(localsMustChange).(bool)
	return due
}

// RequireCustomer lets only the customer role through (403 forbidden
// otherwise). It runs after Require, which authenticates: a permission alone
// is not enough for customer routes, because super_admin and enebula_admin
// hold every permission (sessions:read_own included) but have no wallet or
// payments of their own. Without an authenticated principal it fails closed.
func RequireCustomer() fiber.Handler {
	return func(c fiber.Ctx) error {
		p, ok := PrincipalFrom(c)
		if !ok {
			return errNoPrincipal
		}
		if p.Role != RoleCustomer {
			return errForbidden
		}
		return c.Next()
	}
}

// authenticate verifies the request's bearer token and stores the principal.
func authenticate(c fiber.Ctx) (Principal, error) {
	s, ok := c.Locals(localsService).(*Service)
	if !ok || s == nil {
		// Misconfiguration (identity not mounted first): fail closed with a
		// 500 that the error handler logs.
		return Principal{}, errNotMounted
	}
	h := c.Get(fiber.HeaderAuthorization)
	const prefix = "bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return Principal{}, errUnauthorized
	}
	pr, mustChange, err := s.verifyAccess(c.Context(), strings.TrimSpace(h[len(prefix):]))
	if err != nil {
		return Principal{}, err
	}
	c.Locals(localsPrincipal, pr)
	c.Locals(localsMustChange, mustChange)
	return pr, nil
}
