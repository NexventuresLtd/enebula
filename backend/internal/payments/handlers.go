package payments

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/phone"
	"github.com/enebula/charge/internal/ratelimit"
	"github.com/enebula/charge/internal/server"
)

// Top-up limit per customer.
const (
	topupsPerWindow = 10
	topupWindow     = 10 * time.Minute
)

var (
	errKeyRequired = httpx.NewError(http.StatusBadRequest, "idempotency_key_required",
		"Send an Idempotency-Key header with every top-up.")
	errBadKey = httpx.NewError(http.StatusBadRequest, "invalid_idempotency_key",
		"The Idempotency-Key header must be 1 to 128 visible characters.")
	errInvalidPhone = httpx.NewError(http.StatusUnprocessableEntity, "invalid_phone",
		"Use an MTN Rwanda number (078 or 079) for MTN Mobile Money.")
	errInvalidAirtelPhone = httpx.NewError(http.StatusUnprocessableEntity, "invalid_phone",
		"Use an Airtel Rwanda number (072 or 073) for Airtel Money.")
	errInvalidChannel = httpx.NewError(http.StatusUnprocessableEntity, "invalid_channel",
		"Choose MTN Mobile Money or Airtel Money.")
	errChannelUnavailable = httpx.NewError(http.StatusUnprocessableEntity, "channel_unavailable",
		"This payment channel is currently unavailable.")
	errConflict = httpx.NewError(http.StatusConflict, "idempotency_conflict",
		"This request key was already used for a different top-up.")
	errNotFound    = httpx.NewError(http.StatusNotFound, "not_found", "We could not find that payment.")
	errNoPrincipal = errors.New("payments: route reached without an authenticated principal")
)

// TopupRequest is the only body a customer sends. It has no status and no
// paid amount: only a provider (webhook or status read) settles a payment.
type TopupRequest struct {
	Amount  int64  `json:"amount"`
	Channel string `json:"channel"`
	Phone   string `json:"phone"`
}

// paymentView is what a customer sees of a payment: never the idempotency
// key, the provider's reference or the full phone number.
type paymentView struct {
	ID          uuid.UUID `json:"id"`
	Reference   string    `json:"reference"`
	Amount      int64     `json:"amount"`
	Currency    string    `json:"currency"`
	Channel     Channel   `json:"channel"`
	Status      Status    `json:"status"`
	FailureCode string    `json:"failure_code,omitempty"`
	PhoneMasked string    `json:"phone_masked"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Resource renders p exactly as GET /payments/:id returns it to its owner
// (the realtime payment.updated event's data).
func Resource(p Payment) any { return view(p) }

func view(p Payment) paymentView {
	return paymentView{
		ID: p.ID, Reference: p.Reference, Amount: p.AmountRWF, Currency: "RWF", Channel: p.Channel, Status: p.Status,
		FailureCode: p.FailureCode, PhoneMasked: phone.Mask(p.Phone), CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC(),
	}
}

// Mount registers the payment routes. Customer routes need identity.Mount
// first; webhooks are unauthenticated (the provider's signature is the proof).
//
//	POST /payments/topups  {amount, channel, phone} + Idempotency-Key -> 201 payment
//	GET  /config                                                      -> {min_topup_rwf, currency, auth:{password, otp}} (public, cached 5 min)
//	GET  /payments/:id                                                -> payment (owner only)
//	POST /webhooks/nexpay, /webhooks/intouchpay                       -> {received[, duplicate]}
func Mount(svc *Service) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		own := identity.Require(identity.PermSessionsReadOwn)
		customer := identity.RequireCustomer()
		limit := ratelimit.Limit(svc.rdb, "topup", topupsPerWindow, topupWindow, func(c fiber.Ctx) string {
			p, _ := identity.PrincipalFrom(c)
			return p.UserID.String()
		})
		r.Get("/config", publicConfig(svc.minTopup))
		r.Post("/payments/topups", own, customer, limit, svc.handleTopup)
		r.Get("/payments/:id", own, customer, svc.handleGet)
		r.Post("/webhooks/nexpay", svc.webhookHandler(NexPayName))
		r.Post("/webhooks/intouchpay", svc.webhookHandler(IntouchPayName))
	}
}

// MountUnavailable answers every payment route 503 payments_unavailable, for
// a development process without a configured provider.
func MountUnavailable() server.Mount {
	return func(r fiber.Router, d server.Deps) {
		r.Get("/config", publicConfig(d.Cfg.MinTopupRWF))
		// Rendered here: the error handler turns every 5xx error into internal_error.
		h := func(c fiber.Ctx) error {
			return httpx.Fail(c, http.StatusServiceUnavailable, "payments_unavailable",
				"Payments are unavailable right now. Please try again later.")
		}
		r.Post("/payments/topups", h)
		r.Get("/payments/:id", h)
		r.Post("/webhooks/nexpay", h)
		r.Post("/webhooks/intouchpay", h)
	}
}

// publicConfig answers GET /config, public and unauthenticated: the client
// settings a signed-out or freshly signed-in app needs: the smallest top-up
// and the sign-in methods on offer (auth.password, auth.otp: one-time codes
// only when an SMS sender is configured, R107(3)). Nothing secret. Cached for
// 5 minutes.
func publicConfig(minTopup int64) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "public, max-age=300")
		return httpx.OK(c, fiber.Map{"min_topup_rwf": minTopup, "currency": "RWF", "auth": identity.AuthModesFrom(c)})
	}
}

func caller(c fiber.Ctx) (uuid.UUID, error) {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return uuid.Nil, errNoPrincipal
	}
	return p.UserID, nil
}

func (s *Service) handleTopup(c fiber.Ctx) error {
	userID, err := caller(c)
	if err != nil {
		return err
	}
	key := c.Get("Idempotency-Key")
	if err := checkClientKey(key); err != nil {
		return fail(s, err)
	}
	var req TopupRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		return err
	}
	p, err := s.StartTopup(c.Context(), StartTopupInput{
		UserID: userID, AmountRWF: req.Amount, Channel: Channel(req.Channel), Phone: req.Phone, IdempotencyKey: key,
	})
	if errors.Is(err, ErrInvalidPhone) && Channel(req.Channel) == ChannelAirtelMoney {
		return errInvalidAirtelPhone
	}
	if errors.Is(err, ErrAmountTooLow) {
		// Like wrong_pin's attempts_left, the minimum rides beside the usual
		// fields so a client can show it without parsing the message.
		return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{"error": fiber.Map{
			"code": "amount_too_low", "message": fmt.Sprintf("The minimum top-up is %d RWF.", s.minTopup),
			"request_id": httpx.RequestIDOf(c), "min_topup_rwf": s.minTopup,
		}})
	}
	if err != nil {
		return fail(s, err)
	}
	return httpx.Respond(c, http.StatusCreated, view(p))
}

func (s *Service) handleGet(c fiber.Ctx) error {
	userID, err := caller(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return errNotFound
	}
	p, err := s.Get(c.Context(), userID, id, true)
	if err != nil {
		return fail(s, err)
	}
	return httpx.OK(c, view(p))
}

// fail maps the errors a customer can cause; anything else is a 500.
func fail(s *Service, err error) error {
	switch {
	case errors.Is(err, ErrIdempotencyKeyRequired):
		return errKeyRequired
	case errors.Is(err, ErrInvalidIdempotencyKey):
		return errBadKey
	case errors.Is(err, ErrAmountTooLow):
		return httpx.NewError(http.StatusUnprocessableEntity, "amount_too_low",
			fmt.Sprintf("The minimum top-up is %d RWF.", s.minTopup))
	case errors.Is(err, ErrInvalidPhone):
		return errInvalidPhone
	case errors.Is(err, ErrInvalidChannel):
		return errInvalidChannel
	case errors.Is(err, ErrChannelUnavailable):
		return errChannelUnavailable
	case errors.Is(err, ErrIdempotencyConflict):
		return errConflict
	case errors.Is(err, ErrNotFound):
		return errNotFound
	}
	return err
}
