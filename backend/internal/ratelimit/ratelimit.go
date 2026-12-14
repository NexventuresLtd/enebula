// Package ratelimit is a fixed-window request limiter backed by Redis. OTP
// requests, QR resolution and other abuse-prone endpoints reuse it.
package ratelimit

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog/log"

	"github.com/enebula/charge/internal/httpx"
)

// keyPrefix namespaces every counter; Redis is shared with other programs.
const keyPrefix = "ebc:rl:"

// opTimeout bounds the Redis round trip so a slow Redis cannot stall requests.
const opTimeout = time.Second

// IP keys a limiter on the client address.
func IP(c fiber.Ctx) string { return c.IP() }

// Limit allows at most limit requests per key in each window and answers the
// rest with 429 rate_limited and a Retry-After header (whole seconds).
//
// The counter lives in Redis under ebc:rl:<name>:<key> (INCR, then PEXPIRE on
// the first hit), so the limit holds across processes. key must not contain raw
// personal data (hash phone numbers before using them); an empty key shares one
// bucket rather than skipping the limit.
//
// If rdb is nil, or Redis fails at request time, the request is allowed and a
// warning is logged: a Redis outage must not take the whole API down. Endpoints
// whose safety depends on Redis (OTP storage) fail on their own in that case.
func Limit(rdb *redis.Client, name string, limit int, window time.Duration, key func(fiber.Ctx) string) fiber.Handler {
	if rdb == nil {
		log.Warn().Str("limiter", name).Msg("rate limiter has no Redis client; requests are not limited")
		return func(c fiber.Ctx) error { return c.Next() }
	}

	return func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
		defer cancel()

		ok, retryAfter, err := Allow(ctx, rdb, name, key(c), limit, window)
		if err != nil {
			log.Warn().Err(err).Str("limiter", name).Msg("rate limiter could not reach Redis; allowing request")
			return c.Next()
		}
		if ok {
			return c.Next()
		}
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(RetryAfterSeconds(retryAfter)))
		return httpx.Fail(c, http.StatusTooManyRequests, "rate_limited", "Too many requests. Please wait a moment and try again.")
	}
}

// Allow counts one hit against ebc:rl:<name>:<key> and reports whether it is
// within limit for the window, and if not, how long until the window resets.
// It is the building block of Limit, for callers that must key the limit on
// something only known after parsing the request (a normalised phone number).
// Unlike Limit it does not decide what a Redis failure means: the error is
// returned and the caller chooses to fail open or closed. The same rule on
// keys applies: never raw personal data.
func Allow(ctx context.Context, rdb *redis.Client, name, key string, limit int, window time.Duration) (bool, time.Duration, error) {
	if key == "" {
		key = "-"
	}
	count, remaining, err := hit(ctx, rdb, keyPrefix+name+":"+key, window)
	if err != nil {
		return false, 0, err
	}
	return count <= int64(limit), remaining, nil
}

// RetryAfterSeconds rounds a wait up to whole seconds, at least one, for the
// Retry-After header.
func RetryAfterSeconds(d time.Duration) int {
	s := int((d + time.Second - 1) / time.Second)
	if s < 1 {
		s = 1
	}
	return s
}

// hit counts one request and returns the new count and the time left in the
// window. The expiry is set on the first hit, and again if a key is ever found
// without one, so a counter can never become permanent.
func hit(ctx context.Context, rdb *redis.Client, key string, window time.Duration) (int64, time.Duration, error) {
	pipe := rdb.TxPipeline()
	incr := pipe.Incr(ctx, key)
	ttl := pipe.PTTL(ctx, key)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, 0, err
	}

	count, remaining := incr.Val(), ttl.Val()
	if count == 1 || remaining <= 0 {
		if err := rdb.PExpire(ctx, key, window).Err(); err != nil {
			return 0, 0, err
		}
		remaining = window
	}
	return count, remaining, nil
}
