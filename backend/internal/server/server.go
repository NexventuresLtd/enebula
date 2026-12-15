// Package server assembles the Fiber application: middleware, error handling
// and the routes owned by the platform itself (health, the OpenAPI contract).
// Domain modules add their routes through Mount functions passed to New.
package server

import (
	"context"
	"net/netip"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/httpx"
)

// Deps are the collaborators New wires together.
type Deps struct {
	Cfg   config.Config
	Pool  *pgxpool.Pool
	Redis *redis.Client
	Clock clock.Clock // for the domain modules mounted later; unused by the skeleton

	// Logger defaults to zerolog's global logger.
	Logger *zerolog.Logger

	// DBPing and RedisPing override the health checks. When nil they default to
	// Pool.Ping and Redis.Ping; with no Pool (or no Redis client) the check
	// reports failure rather than panicking. Tests use these to simulate outages.
	DBPing, RedisPing func(context.Context) error
}

// Mount registers a domain module's routes. r is the /api/v1 group; d are the
// same Deps New received.
type Mount func(r fiber.Router, d Deps)

// APIPrefix is the path prefix of every versioned endpoint.
const APIPrefix = "/api/v1"

// New builds the application. Middleware order: request id, request log,
// recover, security headers, CORS. Each mount is then called, in order, with
// the /api/v1 group; a module that installs group middleware (identity does)
// must come before the modules that rely on it.
func New(d Deps, mounts ...Mount) *fiber.App {
	l := log.Logger
	if d.Logger != nil {
		l = *d.Logger
	}

	app := fiber.New(trustConfig(d.Cfg.TrustedProxies, fiber.Config{
		ErrorHandler: httpx.ErrorHandler(l),
		BodyLimit:    1 << 20,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}))

	app.Use(httpx.RequestID())
	app.Use(requestLogger(l))
	app.Use(recoverer(l))
	app.Use(securityHeaders(d.Cfg.IsProduction()))
	// An empty origin list must mean "no cross-origin access": fiber's cors
	// middleware treats an empty AllowOrigins as a wildcard, so skip it instead.
	if len(d.Cfg.CORSOrigins) > 0 {
		app.Use(cors.New(cors.Config{
			AllowOrigins:     d.Cfg.CORSOrigins,
			AllowMethods:     []string{fiber.MethodGet, fiber.MethodPost, fiber.MethodPut, fiber.MethodPatch, fiber.MethodDelete, fiber.MethodOptions},
			AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "Authorization", "X-EBC-CSRF", "X-Request-ID", "Idempotency-Key"},
			ExposeHeaders:    []string{"X-Request-ID", "Retry-After"},
			AllowCredentials: true,
			MaxAge:           600,
		}))
	}

	app.Get(healthPath, health(l, dbPing(d), redisPing(d)))
	app.Get(openAPIPath, openAPI)

	if len(mounts) > 0 {
		api := app.Group(APIPrefix)
		for _, m := range mounts {
			m(api, d)
		}
	}
	return app
}

func dbPing(d Deps) func(context.Context) error {
	switch {
	case d.DBPing != nil:
		return d.DBPing
	case d.Pool != nil:
		return d.Pool.Ping
	}
	return func(context.Context) error { return errNotConfigured }
}

func redisPing(d Deps) func(context.Context) error {
	switch {
	case d.RedisPing != nil:
		return d.RedisPing
	case d.Redis != nil:
		return func(ctx context.Context) error { return d.Redis.Ping(ctx).Err() }
	}
	return func(context.Context) error { return errNotConfigured }
}

// trustConfig makes c.IP() believe X-Forwarded-For only from the listed
// proxies; with none listed the header is ignored, so a client cannot choose
// its own rate-limit bucket. With a chain, validation walks it right to left
// past the trusted proxies and returns the first address that is not one.
func trustConfig(proxies []netip.Prefix, c fiber.Config) fiber.Config {
	if len(proxies) == 0 {
		return c
	}
	list := make([]string, 0, len(proxies))
	for _, p := range proxies {
		list = append(list, p.String())
	}
	c.TrustProxy = true
	c.ProxyHeader = fiber.HeaderXForwardedFor
	c.TrustProxyConfig = fiber.TrustProxyConfig{Proxies: list}
	c.EnableIPValidation = true
	return c
}
