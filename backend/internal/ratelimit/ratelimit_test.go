package ratelimit_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/logging"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/ratelimit"
)

// errEnvelope is the documented error body.
type errEnvelope struct {
	Error struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	} `json:"error"`
}

// TestMain silences the package's global logger so test output stays clean;
// tests that assert on log output swap in their own buffer.
func TestMain(m *testing.M) {
	log.Logger = zerolog.Nop()
	logging.Disable() // go-redis prints dial failures with the standard logger
	os.Exit(m.Run())
}

func newRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1, DialerRetries: 1})
	t.Cleanup(func() { _ = rdb.Close() })
	return mr, rdb
}

func newApp(h fiber.Handler) *fiber.App {
	app := fiber.New(fiber.Config{ErrorHandler: httpx.ErrorHandler(zerolog.Nop())})
	app.Use(httpx.RequestID())
	app.Get("/otp", h, func(c fiber.Ctx) error { return httpx.OK(c, "sent") })
	return app
}

func get(t *testing.T, app *fiber.App, who string) (*http.Response, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/otp", nil)
	req.Header.Set("X-Who", who)
	resp, err := app.Test(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp, body
}

func byHeader(c fiber.Ctx) string { return c.Get("X-Who") }

func TestRateLimit_429(t *testing.T) {
	mr, rdb := newRedis(t)
	app := newApp(ratelimit.Limit(rdb, "otp", 3, time.Minute, byHeader))

	for i := 1; i <= 3; i++ {
		resp, _ := get(t, app, "alice")
		assert.Equal(t, http.StatusOK, resp.StatusCode, "request %d is within the limit", i)
	}

	resp, body := get(t, app, "alice")
	assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode, "the 4th request is refused")

	retry, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	require.NoError(t, err, "Retry-After is whole seconds")
	assert.InDelta(t, 60, retry, 1)

	var env errEnvelope
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, "rate_limited", env.Error.Code)
	assert.NotEmpty(t, env.Error.Message)
	assert.Equal(t, resp.Header.Get("X-Request-ID"), env.Error.RequestID)

	// A different key is unaffected.
	resp, _ = get(t, app, "bob")
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// The counter lives under the project prefix and expires.
	assert.True(t, mr.Exists("ebc:rl:otp:alice"))
	assert.True(t, mr.Exists("ebc:rl:otp:bob"))
	assert.Equal(t, time.Minute, mr.TTL("ebc:rl:otp:alice"))

	// After the window the key is allowed again.
	mr.FastForward(time.Minute + time.Second)
	resp, _ = get(t, app, "alice")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestRateLimit_DifferentLimitersDoNotShareCounters(t *testing.T) {
	_, rdb := newRedis(t)
	a := newApp(ratelimit.Limit(rdb, "a", 1, time.Minute, byHeader))
	b := newApp(ratelimit.Limit(rdb, "b", 1, time.Minute, byHeader))

	resp, _ := get(t, a, "alice")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp, _ = get(t, a, "alice")
	assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	resp, _ = get(t, b, "alice")
	assert.Equal(t, http.StatusOK, resp.StatusCode, "limiter b has its own counter")
}

func TestRateLimit_KeyedOnIP(t *testing.T) {
	mr, rdb := newRedis(t)
	app := newApp(ratelimit.Limit(rdb, "ip", 1, time.Minute, ratelimit.IP))

	resp, _ := get(t, app, "x")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp, _ = get(t, app, "y") // same client address, different header: still the same bucket
	assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	assert.Len(t, mr.Keys(), 1)
}

func TestRateLimit_WithoutRedisFailsOpen(t *testing.T) {
	var logs bytes.Buffer
	log.Logger = zerolog.New(&logs)
	t.Cleanup(func() { log.Logger = zerolog.Nop() })

	app := newApp(ratelimit.Limit(nil, "otp", 1, time.Minute, byHeader))
	assert.Contains(t, logs.String(), `"level":"warn"`, "a missing Redis client is warned about")
	assert.Contains(t, logs.String(), `"limiter":"otp"`)
	for i := 0; i < 5; i++ {
		resp, _ := get(t, app, "alice")
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	}
}

func TestRateLimit_RedisDownFailsOpenWithoutPanic(t *testing.T) {
	mr, rdb := newRedis(t)
	app := newApp(ratelimit.Limit(rdb, "otp", 1, time.Minute, byHeader))
	mr.Close()
	for i := 0; i < 3; i++ {
		resp, _ := get(t, app, "alice")
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	}
}

func TestRateLimit_EmptyKeyIsNotAFreePass(t *testing.T) {
	_, rdb := newRedis(t)
	app := newApp(ratelimit.Limit(rdb, "otp", 1, time.Minute, func(fiber.Ctx) string { return "" }))
	resp, _ := get(t, app, "")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp, _ = get(t, app, "")
	assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
}
