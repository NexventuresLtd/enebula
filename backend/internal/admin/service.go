// Package admin is the Enebula command center API under /api/v1/admin: the
// dashboard, fleet health and charger control, sessions, customers and their
// wallets, partner accounts, finance and reconciliation, alerts and the audit
// trail.
//
// Rules every endpoint follows:
//
//   - RBAC is enforced server-side by identity.Require (the R32 matrix).
//   - Every read and write is scoped by stations.Scope (R54): Enebula staff
//     see the whole network; an organization's staff see only their
//     organization's stations, chargers, sessions, customers (those who
//     charged there), alerts and audit rows, and another organization's row
//     answers 404 exactly like an unknown one. Routes about the whole network
//     (dashboard, finance, money and account changes) need the whole-network
//     scope (requireNetwork).
//   - Every state-changing route needs a reason (422 reason_required
//     otherwise) and is audited (audit.Write) in the same transaction as the
//     change it describes; audit details never carry secrets, tokens,
//     id_tags, PINs, passwords or phone numbers. Money changes also need an
//     Idempotency-Key.
//   - Money is int64 RWF and energy int64 Wh; reporting days are Africa/Kigali
//     days on the injected clock.
package admin

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/receipts"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/wallet"
)

// Options are NewService's collaborators.
type Options struct {
	Pool         *pgxpool.Pool
	Clock        clock.Clock   // defaults to clock.Real
	OfflineAfter time.Duration // a charger silent for longer is offline (cfg.OfflineAfter)
	Identity     *identity.Service
	Wallet       *wallet.Service
	Stations     *stations.Service
	// Sessions starts, stops and resolves charging sessions: remote start and
	// remote stop go through it, so the session state machine, settlement and
	// R90/R97 apply.
	Sessions *sessions.Service
	// Receipts reads receipts within the caller's scope.
	Receipts *receipts.Service
	// Commander sends Reset and ChangeAvailability to chargers (the OCPP
	// gateway). Nil when no gateway is wired: those routes answer 503
	// controller_unavailable.
	Commander ChargerCommander
	Logger    *zerolog.Logger // defaults to the global logger
}

// Service implements the admin API.
type Service struct {
	pool         *pgxpool.Pool
	clock        clock.Clock
	offlineAfter time.Duration
	ids          *identity.Service
	wallet       *wallet.Service
	stations     *stations.Service
	sessions     *sessions.Service
	receipts     *receipts.Service
	cmd          ChargerCommander
	log          zerolog.Logger

	csvMaxRows, reconcileCap int // defaultCSVMaxRows, defaultReconcileCap; tests lower them

	// afterAudit, when set (tests only), runs after every audit row is written
	// and can fail the transaction.
	afterAudit func(action string) error
}

// NewService checks its options and builds the service.
func NewService(o Options) (*Service, error) {
	switch {
	case o.Pool == nil:
		return nil, errors.New("admin: a database pool is required")
	case o.Identity == nil || o.Wallet == nil || o.Stations == nil || o.Sessions == nil || o.Receipts == nil:
		return nil, errors.New("admin: the identity, wallet, stations, sessions and receipts services are required")
	case o.OfflineAfter <= 0:
		return nil, errors.New("admin: OfflineAfter must be positive")
	}
	clk := o.Clock
	if clk == nil {
		clk = clock.Real
	}
	l := log.Logger
	if o.Logger != nil {
		l = *o.Logger
	}
	return &Service{pool: o.Pool, clock: clk, offlineAfter: o.OfflineAfter, ids: o.Identity, wallet: o.Wallet,
		stations: o.Stations, sessions: o.Sessions, receipts: o.Receipts, cmd: o.Commander, log: l,
		csvMaxRows: defaultCSVMaxRows, reconcileCap: defaultReconcileCap}, nil
}

// Mount registers the admin routes. identity.Mount must come first. Network
// CRUD (organizations, stations, chargers, connectors) and tariffs are served
// by the stations and tariff packages under the same /admin prefix; the
// charger list with health lives at /admin/fleet because GET /admin/chargers
// already belongs to stations. "network" marks routes that need the
// whole-network scope; the others are scoped to the caller's organization.
// Every POST/PATCH below needs a reason.
//
//	GET   /admin/dashboard                       chargers:read, network
//	GET   /admin/fleet?station_id, /fleet/:id    chargers:read
//	GET   /admin/sessions?state&format=csv       chargers:read
//	GET   /admin/sessions/:id                    chargers:read (with its receipt)
//	GET   /admin/receipts/:id                    chargers:read
//	POST  /admin/sessions/:id/resolve            wallet:adjust {reason, action: settle|release, final_energy_wh?}
//	POST  /admin/chargers/:id/remote-start       chargers:control {reason, session_id}
//	POST  /admin/chargers/:id/remote-stop        chargers:control {reason, session_id? | connector_no?}
//	POST  /admin/chargers/:id/reset              chargers:control {reason, hard?}
//	POST  /admin/chargers/:id/change-availability chargers:control {reason, connector_no, available}
//	GET   /admin/alerts?resolved                 chargers:read
//	POST  /admin/alerts/:id/acknowledge          chargers:control {reason}
//	GET   /admin/customers?q, /customers/:id     customers:read
//	POST  /admin/customers/:id/wallet/adjust     wallet:adjust, network (Idempotency-Key) {amount, reason}
//	POST  /admin/customers/:id/suspend|unsuspend wallet:adjust, network {reason}
//	POST  /admin/customers/:id/pin/reset         customers:read and wallet:adjust, network {reason}
//	GET   /admin/finance/summary?from&to&format  finance:read, network
//	GET   /admin/finance/reconciliation?format   finance:read, network
//	GET   /admin/audit-logs?actor_id&action&target&from&to  audit:read
//	GET   /admin/organizations/:id/members       orgs:write, network
//	POST  /admin/organizations/:id/members {email, full_name, role, reason} orgs:write, network
//	GET   /admin/users?q&role&status             orgs:write, network (staff accounts)
//	GET   /admin/users/summary                   orgs:write, network
//	POST  /admin/users {email, full_name, role, organization_id, reason} orgs:write, network
//	PATCH /admin/users/:id/role {role, reason}   orgs:write, network
//	POST  /admin/users/:id/suspend|unsuspend {reason} orgs:write, network (staff accounts)
func Mount(s *Service) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		read := identity.Require(identity.PermChargersRead)
		control := identity.Require(identity.PermChargersControl)
		custRead := identity.Require(identity.PermCustomersRead)
		adjust := identity.Require(identity.PermWalletAdjust)
		finance := identity.Require(identity.PermFinanceRead)
		auditRead := identity.Require(identity.PermAuditRead)
		orgsWrite := identity.Require(identity.PermOrgsWrite)
		a := r.Group("/admin")

		a.Get("/dashboard", read, requireNetwork, s.handleDashboard)
		a.Get("/fleet", read, s.handleFleet)
		a.Get("/fleet/:id", read, s.handleFleetCharger)
		a.Get("/sessions", read, s.handleSessions)
		a.Get("/sessions/:id", read, s.handleSession)
		a.Post("/sessions/:id/resolve", adjust, s.handleResolve)
		a.Get("/receipts/:id", read, s.handleReceipt)

		a.Post("/chargers/:id/remote-start", control, s.handleRemoteStart)
		a.Post("/chargers/:id/remote-stop", control, s.handleRemoteStop)
		a.Post("/chargers/:id/reset", control, s.handleReset)
		a.Post("/chargers/:id/change-availability", control, s.handleChangeAvailability)

		a.Get("/alerts", read, s.handleAlerts)
		a.Post("/alerts/:id/acknowledge", control, s.handleAcknowledgeAlert)

		a.Get("/customers", custRead, s.handleSearchCustomers)
		a.Get("/customers/:id", custRead, s.handleCustomer)
		a.Post("/customers/:id/wallet/adjust", adjust, requireNetwork, s.handleAdjust)
		a.Post("/customers/:id/suspend", adjust, requireNetwork, s.handleSuspend(true))
		a.Post("/customers/:id/unsuspend", adjust, requireNetwork, s.handleSuspend(false))
		a.Post("/customers/:id/pin/reset", custRead, requirePerm(identity.PermWalletAdjust), requireNetwork,
			s.handlePINReset)
		a.Post("/customers/:id/password/reset", custRead, requirePerm(identity.PermWalletAdjust), requireNetwork,
			s.handleResetCustomerPassword)

		a.Get("/finance/summary", finance, requireNetwork, s.handleFinanceSummary)
		a.Get("/finance/reconciliation", finance, requireNetwork, s.handleReconciliation)
		a.Get("/audit-logs", auditRead, s.handleAuditLogs)

		a.Get("/organizations/:id/members", orgsWrite, requireNetwork, s.handleListMembers)
		a.Post("/organizations/:id/members", orgsWrite, requireNetwork, s.handleCreateMember)
		a.Get("/users", orgsWrite, requireNetwork, s.handleListUsers)
		a.Get("/users/summary", orgsWrite, requireNetwork, s.handleUsersSummary)
		a.Post("/users", orgsWrite, requireNetwork, s.handleCreateUser)
		a.Patch("/users/:id/role", orgsWrite, requireNetwork, s.handleChangeRole)
		a.Post("/users/:id/suspend", orgsWrite, requireNetwork, s.handleSuspendStaff(true))
		a.Post("/users/:id/unsuspend", orgsWrite, requireNetwork, s.handleSuspendStaff(false))
		a.Post("/users/:id/password/reset", orgsWrite, requireNetwork, s.handleResetStaffPassword)
	}
}

// Common API errors.
var (
	errNotFound  = httpx.NewError(http.StatusNotFound, "not_found", "We could not find that.")
	errForbidden = httpx.NewError(http.StatusForbidden, "forbidden", "You do not have access to this.")
	errBadReason = httpx.NewError(http.StatusUnprocessableEntity, "reason_required",
		"Give a reason of 3 to 200 characters; it is kept in the audit trail.")
	errNoPrincipal = errors.New("admin: route reached without an authenticated principal")
)

func invalid(message string) *httpx.APIError {
	return httpx.NewError(http.StatusBadRequest, "validation_error", message)
}

func conflict(code, message string) *httpx.APIError {
	return httpx.NewError(http.StatusConflict, code, message)
}

// scopeOf is the caller's organization scope (identity.Require ran first).
func scopeOf(c fiber.Ctx) (stations.Scope, error) {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return stations.Scope{}, errNoPrincipal
	}
	return stations.ScopeFor(p), nil
}

// requireNetwork runs after identity.Require: only callers whose scope is the
// whole network (Enebula staff) pass; an organization's staff get 403.
func requireNetwork(c fiber.Ctx) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
	if !sc.All() {
		return errForbidden
	}
	return c.Next()
}

// requirePerm adds a second permission to a route (after identity.Require).
func requirePerm(perm identity.Permission) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, ok := identity.PrincipalFrom(c)
		if !ok {
			return errNoPrincipal
		}
		if !identity.Can(p.Role, perm) {
			return errForbidden
		}
		return c.Next()
	}
}

func principal(c fiber.Ctx) (identity.Principal, error) {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return identity.Principal{}, errNoPrincipal
	}
	return p, nil
}

// pathID parses the :id path parameter; a malformed id is simply not found.
func pathID(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return uuid.Nil, errNotFound
	}
	return id, nil
}

func pageMeta(total int, p httpx.Page) fiber.Map {
	return fiber.Map{"total": total, "limit": p.Limit, "offset": p.Offset}
}

// phoneLike matches Rwandan mobile numbers in their usual spellings; staff
// free text is cleaned of them before it reaches an audit row. The digits may
// be grouped by spaces, dots, dashes, slashes or brackets. After a prefix
// (250, 0) the number is taken wherever it stands; without one ("788123456")
// only as a whole word, so longer references and ids are left alone.
var phoneLike = regexp.MustCompile(`(?:\(?\+?250[\s\x{a0}.\-/()]{0,3}(?:\(?0\)?[\s\x{a0}.\-/]{0,2})?7|\b0[\s\x{a0}.\-/]{0,2}7|07)` +
	`(?:[\s\x{a0}.\-/]{0,2}\d){8}|\b7(?:[\s\x{a0}.\-/]{0,2}\d){8}\b`)

// cleanReason trims a staff reason and checks its length (3 to 200 runes).
func cleanReason(s string) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n < 3 || n > 200 {
		return "", errBadReason
	}
	return s, nil
}

// redact blanks phone numbers in staff free text.
func redact(s string) string { return phoneLike.ReplaceAllString(s, "[phone]") }

// audit writes one audit row in tx (the transaction of the change).
func (s *Service) audit(ctx context.Context, tx pgx.Tx, actor uuid.UUID, action, target string, detail any) error {
	if err := audit.Write(ctx, tx, actor, action, target, detail); err != nil {
		return err
	}
	if s.afterAudit != nil {
		return s.afterAudit(action)
	}
	return nil
}

// noStore keeps a response out of every cache.
func noStore(c fiber.Ctx) {
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderPragma, "no-cache")
}
