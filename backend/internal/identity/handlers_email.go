package identity

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/ratelimit"
)

// mountEmailAndPasskeys adds the e-mail code and passkey routes under /auth.
//
//	POST /auth/email/request        {email, lang?}                -> {sent, expires_in[, dev_code]}
//	POST /auth/email/verify         {email, code}                 -> session
//	POST /auth/password/forgot      {email, lang?}                -> {sent, expires_in[, dev_code]}
//	POST /auth/password/reset       {email, code, new_password}   -> session
//	POST /auth/email/link           customer; {email, lang?}
//	POST /auth/email/link/confirm   customer; {email, code, lang?}
//	POST /auth/passkey/login/options                              -> {session_id, options}
//	POST /auth/passkey/login        {session_id, credential}      -> session
//	GET  /auth/passkeys             bearer
//	POST /auth/passkeys/options     bearer; {password?}           -> {session_id, options}
//	POST /auth/passkeys             bearer; {session_id, name?, credential}
//	DELETE /auth/passkeys/:id       bearer
func mountEmailAndPasskeys(a fiber.Router, svc *Service) {
	perIP := ratelimit.Limit(svc.rdb, "code_verify_ip", verifyPerIPPerHour, verifyIPLimitWindow, ratelimit.IP)
	passkeyIP := ratelimit.Limit(svc.rdb, "passkey_login_ip", verifyPerIPPerHour, verifyIPLimitWindow, ratelimit.IP)
	signedIn := RequireAuthenticated()
	customer := RequireCustomer()

	a.Post("/email/request", svc.handleEmailCode(codeLogin))
	a.Post("/email/verify", perIP, svc.handleEmailVerify)
	a.Post("/password/forgot", svc.handleEmailCode(codeReset))
	a.Post("/password/reset", perIP, svc.handleReset)
	a.Post("/email/link", signedIn, customer, svc.handleLink)
	a.Post("/email/link/confirm", signedIn, customer, perIP, svc.handleLinkConfirm)

	a.Post("/passkey/login/options", passkeyIP, svc.handlePasskeyLoginOptions)
	a.Post("/passkey/login", passkeyIP, svc.handlePasskeyLogin)
	a.Get("/passkeys", signedIn, svc.handlePasskeys)
	a.Post("/passkeys/options", signedIn, svc.handlePasskeyOptions)
	a.Post("/passkeys", signedIn, svc.handlePasskeyAdd)
	a.Delete("/passkeys/:id", signedIn, svc.handlePasskeyRemove)
}

// failMore is fail for the e-mail and passkey endpoints.
func failMore(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, errEmailOff):
		return httpx.Fail(c, http.StatusServiceUnavailable, "email_unavailable", "E-mail codes are not available right now.")
	case errors.Is(err, errPasskeyOff):
		return httpx.Fail(c, http.StatusServiceUnavailable, "passkey_unavailable", "Passkeys are not available right now.")
	}
	return failPassword(c, err)
}

type emailBody struct {
	Email       string `json:"email"`
	Lang        string `json:"lang"`
	Code        string `json:"code"`
	NewPassword string `json:"new_password"`
}

func (s *Service) codeSent(c fiber.Ctx, code string) error {
	data := fiber.Map{"sent": true, "expires_in": int(OTPTTL / time.Second)}
	if s.cfg.OTPDevEcho && !s.cfg.IsProduction() && code != "" {
		data["dev_code"] = code
	}
	return httpx.OK(c, data)
}

func (s *Service) handleEmailCode(purpose string) fiber.Handler {
	return func(c fiber.Ctx) error {
		var b emailBody
		if err := bindJSON(c, &b); err != nil {
			return err
		}
		code, err := s.RequestEmailCode(c.Context(), b.Email, purpose, b.Lang, c.IP())
		if err != nil {
			return failMore(c, err)
		}
		return s.codeSent(c, code)
	}
}

func (s *Service) handleEmailVerify(c fiber.Ctx) error {
	var b emailBody
	if err := bindJSON(c, &b); err != nil {
		return err
	}
	pair, err := s.VerifyEmailLogin(c.Context(), b.Email, b.Code)
	if err != nil {
		return failMore(c, err)
	}
	return s.respondSession(c, pair)
}

func (s *Service) handleReset(c fiber.Ctx) error {
	var b emailBody
	if err := bindJSON(c, &b); err != nil {
		return err
	}
	pair, err := s.ResetPassword(c.Context(), b.Email, b.Code, b.NewPassword)
	if err != nil {
		return failMore(c, err)
	}
	return s.respondSession(c, pair)
}

func caller(c fiber.Ctx) Principal {
	p, _ := PrincipalFrom(c) // Require ran first
	return p
}

func (s *Service) handleLink(c fiber.Ctx) error {
	var b emailBody
	if err := bindJSON(c, &b); err != nil {
		return err
	}
	code, err := s.RequestEmailLink(c.Context(), caller(c).UserID, b.Email, b.Lang, c.IP())
	if err != nil {
		return failMore(c, err)
	}
	return s.codeSent(c, code)
}

func (s *Service) handleLinkConfirm(c fiber.Ctx) error {
	var b emailBody
	if err := bindJSON(c, &b); err != nil {
		return err
	}
	if err := s.ConfirmEmailLink(c.Context(), caller(c).UserID, b.Email, b.Code, b.Lang); err != nil {
		return failMore(c, err)
	}
	return httpx.OK(c, fiber.Map{"linked": true})
}

type passkeyBody struct {
	SessionID  string          `json:"session_id"`
	Name       string          `json:"name"`
	Password   string          `json:"password"`
	Credential json.RawMessage `json:"credential"`
}

func (s *Service) handlePasskeyLoginOptions(c fiber.Ctx) error {
	id, opts, err := s.BeginPasskeyLogin(c.Context())
	if err != nil {
		return failMore(c, err)
	}
	return httpx.OK(c, fiber.Map{"session_id": id, "options": opts.Response})
}

func (s *Service) handlePasskeyLogin(c fiber.Ctx) error {
	var b passkeyBody
	if err := bindJSON(c, &b); err != nil {
		return err
	}
	pair, err := s.FinishPasskeyLogin(c.Context(), b.SessionID, b.Credential)
	if err != nil {
		return failMore(c, err)
	}
	return s.respondSession(c, pair)
}

func (s *Service) handlePasskeys(c fiber.Ctx) error {
	list, err := s.Passkeys(c.Context(), caller(c).UserID)
	if err != nil {
		return err
	}
	return httpx.OK(c, list)
}

func (s *Service) handlePasskeyOptions(c fiber.Ctx) error {
	var b passkeyBody
	if err := bindJSON(c, &b); err != nil {
		return err
	}
	id, opts, err := s.BeginPasskey(c.Context(), caller(c), b.Password)
	if err != nil {
		return failMore(c, err)
	}
	return httpx.OK(c, fiber.Map{"session_id": id, "options": opts.Response})
}

func (s *Service) handlePasskeyAdd(c fiber.Ctx) error {
	var b passkeyBody
	if err := bindJSON(c, &b); err != nil {
		return err
	}
	k, err := s.FinishPasskey(c.Context(), caller(c), b.SessionID, b.Name, b.Credential)
	if err != nil {
		return failMore(c, err)
	}
	return httpx.Respond(c, http.StatusCreated, k)
}

func (s *Service) handlePasskeyRemove(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return errPasskeyUnknown
	}
	if err := s.RemovePasskey(c.Context(), caller(c).UserID, id); err != nil {
		return failMore(c, err)
	}
	return httpx.OK(c, fiber.Map{"removed": true})
}
