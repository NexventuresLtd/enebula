package wallet

import (
	"context"
	"encoding/json"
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
)

// PIN endpoint limit, per customer, shared by setting and verifying.
const (
	pinRequestsPerWindow = 10
	pinWindow            = 15 * time.Minute
)

var (
	errBadBody         = httpx.NewError(http.StatusBadRequest, "bad_request", "The request body must be a JSON object.")
	errInvalidPIN      = httpx.NewError(http.StatusBadRequest, "invalid_pin", "Your PIN must be exactly 4 digits.")
	errNoPIN           = httpx.NewError(http.StatusBadRequest, "no_pin", "You have not set a wallet PIN yet.")
	errCurrentRequired = httpx.NewError(http.StatusBadRequest, "current_pin_required", "Enter your current PIN to change it.")
	errPINLocked       = httpx.NewError(http.StatusLocked, "pin_locked", "Your wallet is locked after 3 wrong PINs. Top up to unlock it.")
	errWalletNotFound  = httpx.NewError(http.StatusNotFound, "wallet_not_found", "We could not find your wallet.")
	errForbidden       = httpx.NewError(http.StatusForbidden, "forbidden", "You do not have access to this.")
	errNoPrincipal     = errors.New("wallet: route reached without an authenticated principal")
)

// Mount registers the customer wallet routes. Every route acts on the signed-in
// customer's own wallet: no wallet or user id is ever read from the request.
// identity.Mount must come first (Require relies on it).
//
//	GET  /wallet                                -> {balance:{total,held,available}, currency, has_pin, pin_locked}
//	GET  /wallet/ledger?limit&offset            -> [{id,type,amount,balance_after,note,created_at}], meta {total,limit,offset}
//	POST /wallet/pin         {pin, current_pin?} -> as GET /wallet
//	POST /wallet/pin/verify  {pin}              -> {verified, attempts_left}
//
// PIN routes share a limit of 10 requests per 15 minutes per customer.
func Mount(svc *Service, rl *redis.Client) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		// The permission alone is not enough: super_admin and enebula_admin
		// hold every permission, sessions:read_own included, and staff have
		// no wallet. customerOnly narrows it to the customer role.
		own := identity.Require(identity.PermSessionsReadOwn)
		pinLimit := ratelimit.Limit(rl, "wallet_pin", pinRequestsPerWindow, pinWindow, principalKey)
		r.Get("/wallet", own, customerOnly, svc.handleWallet)
		r.Get("/wallet/ledger", own, customerOnly, svc.handleLedger)
		r.Post("/wallet/pin", own, customerOnly, pinLimit, svc.handleSetPIN)
		r.Post("/wallet/pin/verify", own, customerOnly, pinLimit, svc.handleVerifyPIN)
	}
}

// customerOnly lets only the customer role through (403 forbidden otherwise).
func customerOnly(c fiber.Ctx) error {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return errNoPrincipal
	}
	if p.Role != identity.RoleCustomer {
		return errForbidden
	}
	return c.Next()
}

// principalKey keys the PIN limiter on the user id (not personal data).
func principalKey(c fiber.Ctx) string {
	p, _ := identity.PrincipalFrom(c)
	return p.UserID.String()
}

func caller(c fiber.Ctx) (uuid.UUID, error) {
	p, ok := identity.PrincipalFrom(c)
	if !ok {
		return uuid.Nil, errNoPrincipal
	}
	return p.UserID, nil
}

type balanceView struct {
	Total     int64 `json:"total"`
	Held      int64 `json:"held"`
	Available int64 `json:"available"`
}

type walletView struct {
	Balance   balanceView `json:"balance"`
	Currency  string      `json:"currency"`
	HasPIN    bool        `json:"has_pin"`
	PINLocked bool        `json:"pin_locked"`
}

// entryView is what a customer sees of a ledger entry: never the idempotency
// key or the ids of other tables.
type entryView struct {
	ID           int64     `json:"id"`
	Type         string    `json:"type"`
	Amount       int64     `json:"amount"`
	BalanceAfter int64     `json:"balance_after"`
	Note         string    `json:"note"`
	CreatedAt    time.Time `json:"created_at"`
}

func (s *Service) view(ctx context.Context, userID uuid.UUID) (walletView, error) {
	walletID, err := WalletFor(ctx, s.pool, userID)
	if err != nil {
		return walletView{}, err
	}
	b, err := s.Balance(ctx, walletID)
	if err != nil {
		return walletView{}, err
	}
	st, err := s.PINStatus(ctx, userID)
	if err != nil && !errors.Is(err, ErrNoProfile) {
		return walletView{}, err
	}
	return walletView{
		Balance:  balanceView{Total: b.Total, Held: b.Held, Available: b.Available},
		Currency: Currency, HasPIN: st.HasPIN, PINLocked: st.Locked,
	}, nil
}

func (s *Service) handleWallet(c fiber.Ctx) error {
	userID, err := caller(c)
	if err != nil {
		return err
	}
	v, err := s.view(c.Context(), userID)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, v)
}

func (s *Service) handleLedger(c fiber.Ctx) error {
	userID, err := caller(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	walletID, err := WalletFor(c.Context(), s.pool, userID)
	if err != nil {
		return fail(err)
	}
	entries, total, err := s.Ledger(c.Context(), walletID, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	out := make([]entryView, 0, len(entries))
	for _, e := range entries {
		out = append(out, entryView{ID: e.ID, Type: e.Type, Amount: e.Amount, BalanceAfter: e.BalanceAfter,
			Note: e.Note, CreatedAt: e.CreatedAt.UTC()})
	}
	return httpx.OK(c, out, fiber.Map{"total": total, "limit": page.Limit, "offset": page.Offset})
}

type pinBody struct {
	PIN        *string `json:"pin"`
	CurrentPIN *string `json:"current_pin"`
}

func bindPIN(c fiber.Ctx) (pinBody, error) {
	var b pinBody
	if err := json.Unmarshal(c.Body(), &b); err != nil {
		return pinBody{}, errBadBody
	}
	return b, nil
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// handleSetPIN sets the first PIN (the OTP sign-in is the proof) or changes
// an existing one, which needs the correct current_pin.
func (s *Service) handleSetPIN(c fiber.Ctx) error {
	userID, err := caller(c)
	if err != nil {
		return err
	}
	body, err := bindPIN(c)
	if err != nil {
		return err
	}
	if body.CurrentPIN == nil {
		if err := s.SetPIN(c.Context(), userID, str(body.PIN)); err != nil {
			return fail(err)
		}
	} else {
		// A malformed new or current PIN is 400 invalid_pin and not counted.
		left, err := s.ChangePIN(c.Context(), userID, *body.CurrentPIN, str(body.PIN))
		if err != nil {
			return failPIN(c, err, left)
		}
	}
	v, err := s.view(c.Context(), userID)
	if err != nil {
		return fail(err)
	}
	return httpx.OK(c, v)
}

func (s *Service) handleVerifyPIN(c fiber.Ctx) error {
	userID, err := caller(c)
	if err != nil {
		return err
	}
	body, err := bindPIN(c)
	if err != nil {
		return err
	}
	left, err := s.VerifyPIN(c.Context(), userID, str(body.PIN))
	if err != nil {
		return failPIN(c, err, left)
	}
	return httpx.OK(c, fiber.Map{"verified": true, "attempts_left": left})
}

// failPIN renders a PIN outcome; wrong PINs carry attempts_left.
func failPIN(c fiber.Ctx, err error, left int) error {
	if errors.Is(err, ErrWrongPIN) {
		return wrongPIN(c, left)
	}
	return fail(err)
}

// wrongPIN answers 401 wrong_pin with the attempts left beside the usual
// error fields.
func wrongPIN(c fiber.Ctx, left int) error {
	return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": fiber.Map{
		"code":          "wrong_pin",
		"message":       "That PIN is not correct.",
		"request_id":    httpx.RequestIDOf(c),
		"attempts_left": left,
	}})
}

// fail maps the service errors a customer can cause to API errors; anything
// else is returned as is (500 through the error handler).
func fail(err error) error {
	switch {
	case errors.Is(err, ErrPINFormat):
		return errInvalidPIN
	case errors.Is(err, ErrNoPIN):
		return errNoPIN
	case errors.Is(err, ErrPINExists):
		return errCurrentRequired
	case errors.Is(err, ErrPinLocked):
		return errPINLocked
	case errors.Is(err, ErrWalletNotFound), errors.Is(err, ErrNoProfile):
		return errWalletNotFound
	}
	return err
}
