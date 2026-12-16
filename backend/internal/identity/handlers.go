package identity

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/ratelimit"
	"github.com/enebula/charge/internal/server"
)

// Cookie and header names.
const (
	RefreshCookie = "ebc_rt"
	CookiePath    = server.APIPrefix + "/auth"
	CSRFHeader    = "X-EBC-CSRF"
)

// Limits on the endpoints that have no per-account limit of their own.
const (
	verifyPerIPPerHour  = 60
	staffLoginPerIP     = 20
	staffLoginIPWindow  = 15 * time.Minute
	verifyIPLimitWindow = time.Hour
)

var (
	errBadBody      = httpx.NewError(http.StatusBadRequest, "bad_request", "The request body must be a JSON object.")
	errCSRFRequired = httpx.NewError(http.StatusForbidden, "csrf_required", "This request is missing its security header.")
)

// Mount registers the /auth routes and the middleware that Require needs. It
// must be the first mount passed to server.New, before any module whose
// routes use Require.
//
//	POST /auth/register      {phone, password, full_name?}  -> session (409 phone_taken)
//	POST /auth/login         {phone, password}              -> session (401 invalid_credentials)
//	POST /auth/password      bearer; {current_password?, new_password} -> session (all other sessions revoked)
//	POST /auth/otp/request   {phone}           -> {sent, expires_in[, dev_code]} (503 otp_unavailable without SMS)
//	POST /auth/otp/verify    {phone, code}     -> session
//	POST /auth/staff/login   {email, password} -> session
//	POST /auth/refresh       cookie + X-EBC-CSRF: 1 -> session (rotated cookie)
//	POST /auth/logout        cookie + X-EBC-CSRF: 1
//	GET  /auth/me            bearer            -> profile
//
// A session reply carries the access token, its lifetime and the user; the
// refresh token travels only in the ebc_rt cookie.
func Mount(svc *Service) server.Mount {
	return func(r fiber.Router, _ server.Deps) {
		r.Use(func(c fiber.Ctx) error {
			c.Locals(localsService, svc)
			return c.Next()
		})
		a := r.Group("/auth")
		a.Post("/register",
			ratelimit.Limit(svc.rdb, "register_ip", svc.registerPerIP, registerWindow, ratelimit.IP),
			svc.handleRegister)
		a.Post("/login",
			ratelimit.Limit(svc.rdb, "login_ip", svc.loginPerIP, loginWindow, ratelimit.IP),
			svc.handleLogin)
		a.Post("/password", svc.handlePassword)
		a.Post("/otp/request", svc.handleOTPRequest)
		a.Post("/otp/verify",
			ratelimit.Limit(svc.rdb, "otp_verify_ip", verifyPerIPPerHour, verifyIPLimitWindow, ratelimit.IP),
			svc.handleOTPVerify)
		a.Post("/staff/login",
			ratelimit.Limit(svc.rdb, "staff_login_ip", staffLoginPerIP, staffLoginIPWindow, ratelimit.IP),
			svc.handleStaffLogin)
		a.Post("/refresh", requireCSRF, svc.handleRefresh)
		a.Post("/logout", requireCSRF, svc.handleLogout)
		a.Get("/me", svc.handleMe)
		mountEmailAndPasskeys(a, svc)
	}
}

// requireCSRF demands X-EBC-CSRF: 1 on cookie-authenticated POSTs. A
// cross-site form cannot set the header, and a cross-site fetch that sets it
// needs a CORS preflight the API only grants to configured origins.
func requireCSRF(c fiber.Ctx) error {
	if c.Get(CSRFHeader) != "1" {
		return errCSRFRequired
	}
	return c.Next()
}

func bindJSON(c fiber.Ctx, v any) error {
	if err := json.Unmarshal(c.Body(), v); err != nil {
		return errBadBody
	}
	return nil
}

// failPassword is fail for the password endpoints (other wording for a limit).
func failPassword(c fiber.Ctx, err error) error {
	var rl *RateLimitedError
	if errors.As(err, &rl) {
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(ratelimit.RetryAfterSeconds(rl.RetryAfter)))
		return httpx.Fail(c, http.StatusTooManyRequests, "rate_limited", "Too many attempts. Please wait a moment and try again.")
	}
	return fail(c, err)
}

// fail renders the service errors that are not plain APIErrors.
func fail(c fiber.Ctx, err error) error {
	if errors.Is(err, errOTPOff) {
		// Rendered here: the error handler turns every 5xx error into internal_error.
		return httpx.Fail(c, http.StatusServiceUnavailable, "otp_unavailable",
			"Sign-in with an SMS code is not available. Sign in with your phone number and password.")
	}
	var rl *RateLimitedError
	if errors.As(err, &rl) {
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(ratelimit.RetryAfterSeconds(rl.RetryAfter)))
		return httpx.Fail(c, http.StatusTooManyRequests, "rate_limited", "Too many code requests. Please wait and try again.")
	}
	if errors.Is(err, errUnavailable) {
		return httpx.Fail(c, http.StatusServiceUnavailable, "temporarily_unavailable", "We cannot send a code right now. Please try again shortly.")
	}
	return err
}

func (s *Service) handleOTPRequest(c fiber.Ctx) error {
	var body struct {
		Phone string `json:"phone"`
	}
	if err := bindJSON(c, &body); err != nil {
		return err
	}
	code, err := s.requestOTP(c.Context(), body.Phone, c.IP())
	if err != nil {
		return fail(c, err)
	}
	data := fiber.Map{"sent": true, "expires_in": int(OTPTTL / time.Second)}
	// ProductionProblems already refuses OTP_DEV_ECHO in production; this is
	// a second lock on the same door.
	if s.cfg.OTPDevEcho && !s.cfg.IsProduction() {
		data["dev_code"] = code
	}
	return httpx.OK(c, data)
}

func (s *Service) handleOTPVerify(c fiber.Ctx) error {
	var body struct {
		Phone string `json:"phone"`
		Code  string `json:"code"`
	}
	if err := bindJSON(c, &body); err != nil {
		return err
	}
	pair, err := s.VerifyOTP(c.Context(), body.Phone, body.Code)
	if err != nil {
		return fail(c, err)
	}
	return s.respondSession(c, pair)
}

// The password bodies are read into these structs only; they are never
// logged, echoed or put in an error.
func (s *Service) handleRegister(c fiber.Ctx) error {
	var body struct {
		Phone    string `json:"phone"`
		Password string `json:"password"`
		FullName string `json:"full_name"`
	}
	if err := bindJSON(c, &body); err != nil {
		return err
	}
	pair, err := s.Register(c.Context(), body.Phone, body.Password, body.FullName)
	if err != nil {
		return failPassword(c, err)
	}
	return s.respondSession(c, pair)
}

func (s *Service) handleLogin(c fiber.Ctx) error {
	var body struct {
		Phone    string `json:"phone"`
		Password string `json:"password"`
	}
	if err := bindJSON(c, &body); err != nil {
		return err
	}
	pair, err := s.PasswordLogin(c.Context(), body.Phone, body.Password)
	if err != nil {
		return failPassword(c, err)
	}
	return s.respondSession(c, pair)
}

// handlePassword authenticates without Require, so a customer who must change
// their password can.
func (s *Service) handlePassword(c fiber.Ctx) error {
	p, err := authenticate(c)
	if err != nil {
		return err
	}
	var body struct {
		CurrentPassword *string `json:"current_password"`
		NewPassword     string  `json:"new_password"`
	}
	if err := bindJSON(c, &body); err != nil {
		return err
	}
	pair, err := s.ChangePassword(c.Context(), p, body.CurrentPassword, body.NewPassword)
	if err != nil {
		return failPassword(c, err)
	}
	s.notifySecurity(c.Context(), p.UserID, "changed")
	return s.respondSession(c, pair)
}

func (s *Service) handleStaffLogin(c fiber.Ctx) error {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := bindJSON(c, &body); err != nil {
		return err
	}
	pair, err := s.StaffLogin(c.Context(), body.Email, body.Password)
	if err != nil {
		return fail(c, err)
	}
	return s.respondSession(c, pair)
}

func (s *Service) handleRefresh(c fiber.Ctx) error {
	pair, err := s.Refresh(c.Context(), c.Cookies(RefreshCookie))
	if err != nil {
		var ae *httpx.APIError
		if errors.As(err, &ae) {
			s.clearRefreshCookie(c)
		}
		return fail(c, err)
	}
	return s.respondSession(c, pair)
}

func (s *Service) handleLogout(c fiber.Ctx) error {
	if err := s.Logout(c.Context(), c.Cookies(RefreshCookie)); err != nil {
		return err
	}
	s.clearRefreshCookie(c)
	return httpx.OK(c, fiber.Map{"signed_out": true})
}

func (s *Service) handleMe(c fiber.Ctx) error {
	p, err := authenticate(c)
	if err != nil {
		return err
	}
	prof, err := s.Me(c.Context(), p)
	if err != nil {
		return err
	}
	return httpx.OK(c, prof)
}

// respondSession sets the refresh cookie and answers with the access token
// and the user.
func (s *Service) respondSession(c fiber.Ctx, pair TokenPair) error {
	p, err := s.tokens.parse(pair.AccessToken)
	if err != nil {
		return err
	}
	prof, err := s.Me(c.Context(), p)
	if err != nil {
		return err
	}
	s.setRefreshCookie(c, pair.RefreshToken)
	return httpx.OK(c, fiber.Map{
		"access_token": pair.AccessToken,
		"token_type":   "Bearer",
		"expires_in":   pair.ExpiresIn,
		"user":         prof,
	})
}

func (s *Service) setRefreshCookie(c fiber.Ctx, value string) {
	c.Cookie(&fiber.Cookie{
		Name:     RefreshCookie,
		Value:    value,
		Path:     CookiePath,
		MaxAge:   int(RefreshTTL / time.Second),
		Secure:   s.cfg.IsProduction(),
		HTTPOnly: true,
		SameSite: fiber.CookieSameSiteStrictMode,
	})
}

func (s *Service) clearRefreshCookie(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{
		Name:     RefreshCookie,
		Value:    "",
		Path:     CookiePath,
		Expires:  time.Unix(0, 0).UTC(),
		Secure:   s.cfg.IsProduction(),
		HTTPOnly: true,
		SameSite: fiber.CookieSameSiteStrictMode,
	})
}
