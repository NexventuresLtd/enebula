// Package server assembles the Fiber application: middleware, error handling
// and the routes owned by the platform itself (health). Domain modules mount
// their routes on the returned app.
package server

import (
	"context"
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

// New builds the application. Middleware order: request id, request log,
// recover, security headers, CORS.
func New(d Deps) *fiber.App {
	l := log.Logger
	if d.Logger != nil {
		l = *d.Logger
	}

	app := fiber.New(fiber.Config{
		ErrorHandler: httpx.ErrorHandler(l),
		BodyLimit:    1 << 20,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	})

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
			AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "Authorization", "X-EBC-CSRF", "X-Request-ID"},
			ExposeHeaders:    []string{"X-Request-ID", "Retry-After"},
			AllowCredentials: true,
			MaxAge:           600,
		}))
	}

	app.Get(healthPath, health(l, dbPing(d), redisPing(d)))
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
