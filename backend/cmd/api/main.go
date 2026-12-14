// Command api runs the Enebula Charge HTTP API.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/server"
)

const shutdownTimeout = 10 * time.Second

// redisLog sends go-redis's internal messages (dial failures and the like)
// through the JSON logger instead of the standard library's plain-text one.
type redisLog struct{ l zerolog.Logger }

func (r redisLog) Printf(_ context.Context, format string, v ...any) {
	r.l.Warn().Str("component", "go-redis").Msgf(format, v...)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "api:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	if problems := cfg.ProductionProblems(); len(problems) > 0 {
		fmt.Fprintln(os.Stderr, "api: refusing to start with an unsafe production configuration:")
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, "  - "+p)
		}
		os.Exit(1)
	}

	zerolog.TimestampFunc = func() time.Time { return time.Now().UTC() }
	logger := server.NewLogger(cfg, os.Stdout)
	log.Logger = logger
	redis.SetLogger(redisLog{logger})

	// The client connects lazily; the database pool is wired in a later task.
	var rdb *redis.Client
	if opts, err := redis.ParseURL(cfg.RedisURL); err != nil {
		// The URL can embed a password, so it is not logged.
		logger.Warn().Msg("REDIS_URL is not a valid Redis URL; running without Redis")
	} else {
		rdb = redis.NewClient(opts)
		defer func() { _ = rdb.Close() }()
	}

	app := server.New(server.Deps{Cfg: cfg, Redis: rdb, Clock: clock.Real, Logger: &logger})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info().Str("addr", cfg.HTTPAddr).Str("env", cfg.Env).Msg("api listening")
	err = app.Listen(cfg.HTTPAddr, fiber.ListenConfig{
		DisableStartupMessage: true,
		GracefulContext:       ctx,
		ShutdownTimeout:       shutdownTimeout,
	})
	if err != nil {
		return err
	}
	logger.Info().Msg("api stopped")
	return nil
}
