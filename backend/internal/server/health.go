package server

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/httpx"
)

const (
	healthPath    = "/api/v1/health"
	healthTimeout = 2 * time.Second
)

var errNotConfigured = errors.New("dependency not configured")

type healthData struct {
	Status string `json:"status"`
	DB     bool   `json:"db"`
	Redis  bool   `json:"redis"`
}

// health reports whether the database and Redis answer. 200 when both do,
// otherwise 503 with status "degraded". Failure causes go to the log only.
func health(l zerolog.Logger, pingDB, pingRedis func(context.Context) error) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(context.Background(), healthTimeout)
		defer cancel()

		dbErr, redisErr := pingDB(ctx), pingRedis(ctx)
		if dbErr != nil {
			l.Warn().Err(dbErr).Str("check", "db").Msg("health check failed")
		}
		if redisErr != nil {
			l.Warn().Err(redisErr).Str("check", "redis").Msg("health check failed")
		}

		d := healthData{Status: "ok", DB: dbErr == nil, Redis: redisErr == nil}
		status := fiber.StatusOK
		if !d.DB || !d.Redis {
			d.Status = "degraded"
			status = fiber.StatusServiceUnavailable
		}
		return httpx.Respond(c, status, d)
	}
}
