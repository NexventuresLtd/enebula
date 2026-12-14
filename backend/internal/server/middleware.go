package server

import (
	"fmt"
	"runtime/debug"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/httpx"
)

// requestLogger writes one JSON line per request: request id, method, route
// pattern, status and latency. It never logs headers, bodies, query strings or
// raw paths, which can carry tokens (Authorization, cookies, OTPs, QR tokens,
// WebSocket tickets) and personal data. The route pattern ("/api/v1/qr/:token")
// is logged instead of the concrete path.
//
// Like fiber's own logger it runs the error handler itself so the status it
// records is the one the client receives.
func requestLogger(l zerolog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		chainErr := c.Next()
		if chainErr != nil {
			if err := c.App().ErrorHandler(c, chainErr); err != nil {
				_ = c.SendStatus(fiber.StatusInternalServerError)
			}
		}

		status := c.Response().StatusCode()
		ev := l.Info()
		switch {
		case status >= 500:
			ev = l.Error()
		case status >= 400:
			ev = l.Warn()
		case status == fiber.StatusOK && c.Route().Path == healthPath:
			ev = l.Debug() // load balancers poll health constantly
		}
		ev.Str("request_id", httpx.RequestIDOf(c)).
			Str("method", c.Method()).
			Str("route", routePattern(c)).
			Int("status", status).
			Float64("latency_ms", float64(time.Since(start).Microseconds())/1000).
			Msg("request")
		return nil
	}
}

// routePattern is the matched route's pattern, or "unmatched" when only
// middleware matched (a 404 or 405), so a guessed URL never reaches the log.
func routePattern(c fiber.Ctx) string {
	r := c.Route()
	if r == nil || !c.Matched() || c.IsMiddleware() {
		return "unmatched"
	}
	return r.Path
}

// recoverer turns a panic in any later handler into a 500 internal_error
// envelope. The panic value and stack go to the log, never to the client.
func recoverer(l zerolog.Logger) fiber.Handler {
	return func(c fiber.Ctx) (err error) {
		defer func() {
			if r := recover(); r != nil {
				l.Error().
					Str("request_id", httpx.RequestIDOf(c)).
					Str("panic", fmt.Sprint(r)).
					Str("stack", string(debug.Stack())).
					Msg("panic recovered")
				err = httpx.FailInternal(c)
			}
		}()
		return c.Next()
	}
}

// securityHeaders sets the baseline response headers. HSTS is sent only in
// production (it would pin http://localhost in a developer's browser). API
// responses are not cacheable unless a handler sets its own Cache-Control.
// geolocation stays allowed for the page itself because the map uses it.
func securityHeaders(production bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set("X-Content-Type-Options", "nosniff")
		c.Set("X-Frame-Options", "DENY")
		c.Set("Referrer-Policy", "no-referrer")
		c.Set("Permissions-Policy", "geolocation=(self), camera=(), microphone=(), payment=()")
		c.Set("Cache-Control", "no-store")
		if production {
			c.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		return c.Next()
	}
}
