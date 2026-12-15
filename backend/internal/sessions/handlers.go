package sessions

import (
	"errors"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ratelimit"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/wallet"
)

// Start requests per customer: 10 per 10 minutes.
const (
	startsPerWindow = 10
	startWindow     = 10 * time.Minute
)

var (
	errKeyRequired  = httpx.NewError(http.StatusBadRequest, "idempotency_key_required", "This request needs an Idempotency-Key header.")
	errKeyInvalid   = httpx.NewError(http.StatusBadRequest, "invalid_idempotency_key", "The Idempotency-Key header must be 1 to 128 characters.")
	errBadSessionID = httpx.NewError(http.StatusBadRequest, "invalid_session_id", "That is not a valid session id.")
	errBadBody      = httpx.NewError(http.StatusBadRequest, "invalid_body",
		"The request body must be one JSON object with only the documented fields.")
	errNoPrincipal = errors.New("sessions: route reached without an authenticated principal")
)

// Mount registers the customer charging routes (identity.Mount must come
// first). Every route acts for the signed-in customer only; staff roles,
// super_admin included, are refused (RequireCustomer).
//
//	POST /charging/sessions           Idempotency-Key; {connector_id, pin[, qr_token]} -> 201 session; qr_token optional (R111)
//	GET  /charging/sessions?limit&offset                                         -> [session], meta {total,limit,offset}
//	GET  /charging/sessions/:id                                                  -> session
//	POST /charging/sessions/:id/stop                                             -> 202 session
//
// POST /charging/sessions is limited to 10 requests per 10 minutes per
// customer, and answers 503 charging_unavailable while no charger gateway is
// wired.
func Mount(svc *Service, rl *redis.Client) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		start := identity.Require(identity.PermSessionsStart)
		read := identity.Require(identity.PermSessionsReadOwn)
		customer := identity.RequireCustomer()
		limit := ratelimit.Limit(rl, "session_start", startsPerWindow, startWindow, principalKey)
		r.Post("/charging/sessions", start, customer, limit, svc.handleStart)
		r.Get("/charging/sessions", read, customer, svc.handleList)
		r.Get("/charging/sessions/:id", read, customer, svc.handleGet)
		r.Post("/charging/sessions/:id/stop", start, customer, svc.handleStop)
	}
}

// principalKey keys the limiter on the user id (not personal data).
func principalKey(c fiber.Ctx) string {
	p, _ := identity.PrincipalFrom(c)
	return p.UserID.String()
}

func principal(c fiber.Ctx) (identity.Principal, error) {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return identity.Principal{}, errNoPrincipal
	}
	return p, nil
}

type startRequest struct {
	ConnectorID uuid.UUID `json:"connector_id"`
	QRToken     string    `json:"qr_token"`
	PIN         string    `json:"pin"`
}

func (s *Service) handleStart(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	if !s.CanCharge() {
		return fail(c, ErrChargingUnavailable)
	}
	key := c.Get("Idempotency-Key")
	switch {
	case key == "":
		return errKeyRequired
	case len(key) > MaxIdempotencyKeyLen:
		return errKeyInvalid
	}
	var req startRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		return err
	}
	if req.ConnectorID == uuid.Nil {
		return errBadBody
	}
	sess, err := s.Authorize(c.Context(), AuthorizeInput{UserID: p.UserID, ConnectorID: req.ConnectorID,
		QRToken: req.QRToken, PIN: req.PIN, IdempotencyKey: key})
	if err != nil {
		return fail(c, err)
	}
	if err := s.Start(c.Context(), sess.ID); err != nil {
		return fail(c, err)
	}
	return s.respond(c, http.StatusCreated, p.UserID, sess.ID)
}

func (s *Service) handleGet(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return errBadSessionID
	}
	return s.respond(c, http.StatusOK, p.UserID, id)
}

func (s *Service) handleStop(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return errBadSessionID
	}
	if _, err := s.Stop(c.Context(), ActorOf(p), id, StopGuestRequest); err != nil {
		return fail(c, err)
	}
	return s.respond(c, http.StatusAccepted, p.UserID, id)
}

func (s *Service) handleList(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	pg, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	list, total, err := s.List(c.Context(), p.UserID, pg.Limit, pg.Offset)
	if err != nil {
		return err
	}
	available, err := s.available(c, p.UserID)
	if err != nil {
		return err
	}
	now := s.clock.Now()
	out := make([]sessionView, len(list))
	for i, sess := range list {
		out[i] = view(sess, now, available)
	}
	return httpx.OK(c, out, fiber.Map{"total": total, "limit": pg.Limit, "offset": pg.Offset})
}

// respond renders userID's session id, read after any change.
func (s *Service) respond(c fiber.Ctx, status int, userID, id uuid.UUID) error {
	sess, err := s.Get(c.Context(), userID, id)
	if err != nil {
		return fail(c, err)
	}
	available, err := s.available(c, userID)
	if err != nil {
		return err
	}
	return httpx.Respond(c, status, view(sess, s.clock.Now(), available))
}

func (s *Service) available(c fiber.Ctx, userID uuid.UUID) (int64, error) {
	walletID, err := wallet.WalletFor(c.Context(), s.pool, userID)
	if err != nil {
		return 0, err
	}
	b, err := s.wallet.Balance(c.Context(), walletID)
	if err != nil {
		return 0, err
	}
	return b.Available, nil
}

// fail renders a refusal; anything else goes to the error handler (500).
// wrong_pin carries attempts_left beside the usual fields; it is a normal
// domain 401, not an expired session.
func fail(c fiber.Ctx, err error) error {
	var e *Error
	if !errors.As(err, &e) {
		if errors.Is(err, ErrIdempotencyKey) {
			return errKeyInvalid
		}
		return err
	}
	if e.Code == ErrWrongPIN.Code {
		return c.Status(e.Status).JSON(fiber.Map{"error": fiber.Map{
			"code": e.Code, "message": e.Message, "request_id": httpx.RequestIDOf(c), "attempts_left": e.AttemptsLeft,
		}})
	}
	return httpx.Fail(c, e.Status, e.Code, e.Message)
}
