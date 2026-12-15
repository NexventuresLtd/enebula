package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/logging"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/server"
)

// errEnvelope is the documented error body.
type errEnvelope struct {
	Error struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	} `json:"error"`
}

// TestMain keeps go-redis from printing dial failures during the Redis-down health check.
func TestMain(m *testing.M) {
	logging.Disable()
	os.Exit(m.Run())
}

const webOrigin = "http://localhost:5173"

func devConfig() config.Config {
	return config.Config{Env: "development", CORSOrigins: []string{webOrigin}}
}

func prodConfig() config.Config {
	return config.Config{Env: "production", CORSOrigins: []string{"https://charge.example.rw"}}
}

func send(t *testing.T, app *fiber.App, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	resp, err := app.Test(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp, body
}

// newApp builds the server with a silent logger unless the test supplies one.
func newApp(d server.Deps) *fiber.App {
	if d.Logger == nil {
		quiet := zerolog.Nop()
		d.Logger = &quiet
	}
	return server.New(d)
}

func okPing(context.Context) error { return nil }
func badPing(context.Context) error {
	return errors.New("connection refused: host=db password=hunter2")
}

func TestHealth(t *testing.T) {
	cases := []struct {
		name        string
		db, redis   func(context.Context) error
		wantStatus  int
		wantPayload string
	}{
		{"all healthy", okPing, okPing, 200, `{"data":{"status":"ok","db":true,"redis":true}}`},
		{"database down", badPing, okPing, 503, `{"data":{"status":"degraded","db":false,"redis":true}}`},
		{"redis down", okPing, badPing, 503, `{"data":{"status":"degraded","db":true,"redis":false}}`},
		{"both down", badPing, badPing, 503, `{"data":{"status":"degraded","db":false,"redis":false}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := newApp(server.Deps{Cfg: devConfig(), DBPing: tc.db, RedisPing: tc.redis})
			resp, body := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
			assert.Equal(t, tc.wantStatus, resp.StatusCode)
			assert.JSONEq(t, tc.wantPayload, string(body))
			assert.NotContains(t, string(body), "hunter2", "ping errors never reach the client")
		})
	}

	t.Run("no pool and no override reports db:false without panicking", func(t *testing.T) {
		app := newApp(server.Deps{Cfg: devConfig(), RedisPing: okPing})
		resp, body := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		assert.Equal(t, 503, resp.StatusCode)
		assert.JSONEq(t, `{"data":{"status":"degraded","db":false,"redis":true}}`, string(body))
	})

	t.Run("no redis client and no override reports redis:false without panicking", func(t *testing.T) {
		app := newApp(server.Deps{Cfg: devConfig(), DBPing: okPing})
		resp, body := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		assert.Equal(t, 503, resp.StatusCode)
		assert.JSONEq(t, `{"data":{"status":"degraded","db":true,"redis":false}}`, string(body))
	})

	t.Run("the redis check defaults to pinging the client", func(t *testing.T) {
		mr := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1, DialerRetries: 1})
		t.Cleanup(func() { _ = rdb.Close() })
		app := newApp(server.Deps{Cfg: devConfig(), DBPing: okPing, Redis: rdb})

		resp, body := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		assert.Equal(t, 200, resp.StatusCode)
		assert.JSONEq(t, `{"data":{"status":"ok","db":true,"redis":true}}`, string(body))

		mr.Close()
		resp, body = send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		assert.Equal(t, 503, resp.StatusCode)
		assert.JSONEq(t, `{"data":{"status":"degraded","db":true,"redis":false}}`, string(body))
	})
}

func TestCORS_OnlyConfiguredOrigins(t *testing.T) {
	app := newApp(server.Deps{Cfg: devConfig(), DBPing: okPing, RedisPing: okPing})

	t.Run("configured origin is allowed with credentials", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		req.Header.Set("Origin", webOrigin)
		resp, _ := send(t, app, req)
		assert.Equal(t, webOrigin, resp.Header.Get("Access-Control-Allow-Origin"))
		assert.Equal(t, "true", resp.Header.Get("Access-Control-Allow-Credentials"))
	})

	t.Run("other origins get no CORS headers", func(t *testing.T) {
		for _, origin := range []string{"https://evil.example", "http://localhost:5174", "null", webOrigin + ".evil.example"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
			req.Header.Set("Origin", origin)
			resp, _ := send(t, app, req)
			assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"), origin)
			assert.Empty(t, resp.Header.Get("Access-Control-Allow-Credentials"), origin)
		}
	})

	t.Run("preflight from a configured origin lists the CSRF header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/health", nil)
		req.Header.Set("Origin", webOrigin)
		req.Header.Set("Access-Control-Request-Method", "POST")
		req.Header.Set("Access-Control-Request-Headers", "content-type,x-ebc-csrf,authorization")
		resp, _ := send(t, app, req)
		assert.Equal(t, webOrigin, resp.Header.Get("Access-Control-Allow-Origin"))
		allowed := strings.ToLower(resp.Header.Get("Access-Control-Allow-Headers"))
		assert.Contains(t, allowed, "x-ebc-csrf")
		assert.Contains(t, allowed, "authorization")
	})

	t.Run("preflight from another origin is not granted", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/health", nil)
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Access-Control-Request-Method", "POST")
		resp, _ := send(t, app, req)
		assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))
	})

	t.Run("an empty origin list allows no cross-origin access", func(t *testing.T) {
		cfg := devConfig()
		cfg.CORSOrigins = nil
		closed := newApp(server.Deps{Cfg: cfg, DBPing: okPing, RedisPing: okPing})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		req.Header.Set("Origin", "https://evil.example")
		resp, _ := send(t, closed, req)
		assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"), "never fall back to a wildcard")
	})
}

func TestSecurityHeaders(t *testing.T) {
	check := func(t *testing.T, h http.Header) {
		t.Helper()
		assert.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
		assert.Equal(t, "DENY", h.Get("X-Frame-Options"))
		assert.Equal(t, "no-referrer", h.Get("Referrer-Policy"))
		assert.Equal(t, "no-store", h.Get("Cache-Control"))
		assert.Contains(t, h.Get("Permissions-Policy"), "geolocation=(self)", "the map needs geolocation")
	}

	t.Run("development has no HSTS", func(t *testing.T) {
		app := newApp(server.Deps{Cfg: devConfig(), DBPing: okPing, RedisPing: okPing})
		resp, _ := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		check(t, resp.Header)
		assert.Empty(t, resp.Header.Get("Strict-Transport-Security"))
	})

	t.Run("production sends HSTS", func(t *testing.T) {
		app := newApp(server.Deps{Cfg: prodConfig(), DBPing: okPing, RedisPing: okPing})
		resp, _ := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		check(t, resp.Header)
		hsts := resp.Header.Get("Strict-Transport-Security")
		assert.Contains(t, hsts, "max-age=")
		assert.Contains(t, hsts, "includeSubDomains")
	})

	t.Run("error responses carry them too", func(t *testing.T) {
		app := newApp(server.Deps{Cfg: prodConfig(), DBPing: okPing, RedisPing: okPing})
		resp, _ := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/does-not-exist", nil))
		assert.Equal(t, http.StatusNotFound, resp.StatusCode)
		check(t, resp.Header)
		assert.NotEmpty(t, resp.Header.Get("Strict-Transport-Security"))
	})

	t.Run("a handler may set its own Cache-Control", func(t *testing.T) {
		app := newApp(server.Deps{Cfg: devConfig(), DBPing: okPing, RedisPing: okPing})
		app.Get("/api/v1/cacheable", func(c fiber.Ctx) error {
			c.Set("Cache-Control", "public, max-age=60")
			return c.SendString("x")
		})
		resp, _ := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/cacheable", nil))
		assert.Equal(t, "public, max-age=60", resp.Header.Get("Cache-Control"))
	})
}

func TestUnknownRoute_ReturnsEnvelope(t *testing.T) {
	app := newApp(server.Deps{Cfg: devConfig(), DBPing: okPing, RedisPing: okPing})
	resp, body := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/nope", nil))
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	var env errEnvelope
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, "not_found", env.Error.Code)
	assert.Equal(t, resp.Header.Get("X-Request-ID"), env.Error.RequestID)
}

func TestRecover_ReturnsInternalErrorEnvelope(t *testing.T) {
	var logs bytes.Buffer
	l := zerolog.New(&logs)
	app := newApp(server.Deps{Cfg: devConfig(), Logger: &l, DBPing: okPing, RedisPing: okPing})
	app.Get("/api/v1/panic", func(c fiber.Ctx) error { panic("kaboom: token=abc123") })

	resp, body := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/panic", nil))
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)

	var env errEnvelope
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, "internal_error", env.Error.Code)
	assert.Equal(t, resp.Header.Get("X-Request-ID"), env.Error.RequestID)
	assert.NotContains(t, string(body), "kaboom", "panic text is not shown to the client")
	assert.NotContains(t, string(body), "abc123")
	assert.Contains(t, logs.String(), "panic recovered")
	assert.Contains(t, logs.String(), env.Error.RequestID)

	// The app keeps serving after a panic.
	resp, _ = send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestRequestLog_HasRequestIDAndNeverLogsHeadersBodiesOrQueries(t *testing.T) {
	var logs bytes.Buffer
	l := zerolog.New(&logs)
	app := newApp(server.Deps{Cfg: devConfig(), Logger: &l, DBPing: okPing, RedisPing: okPing})
	app.Post("/api/v1/echo/:token", func(c fiber.Ctx) error { return c.SendStatus(http.StatusAccepted) })

	req := httptest.NewRequest(http.MethodPost, "/api/v1/echo/qr-secret-token?ticket=ws-secret-ticket",
		strings.NewReader(`{"pin":"4321","otp":"918273"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer jwt-secret-value")
	req.Header.Set("Cookie", "ebc_refresh=refresh-secret-value")
	resp, _ := send(t, app, req)
	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	out := logs.String()
	var entry map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.SplitN(strings.TrimSpace(out), "\n", 2)[0]), &entry))
	assert.Equal(t, resp.Header.Get("X-Request-ID"), entry["request_id"])
	assert.Equal(t, "POST", entry["method"])
	assert.EqualValues(t, http.StatusAccepted, entry["status"])
	assert.Contains(t, entry, "latency_ms")
	assert.Equal(t, "/api/v1/echo/:token", entry["route"], "the route pattern is logged, not the raw path")

	for _, secret := range []string{
		"4321", "918273", "jwt-secret-value", "refresh-secret-value",
		"qr-secret-token", "ws-secret-ticket", "Bearer", "ebc_refresh",
	} {
		assert.NotContains(t, out, secret)
	}
}

func TestRequestLog_UnmatchedRequestsDoNotLogTheRawPath(t *testing.T) {
	var logs bytes.Buffer
	l := zerolog.New(&logs)
	app := newApp(server.Deps{Cfg: devConfig(), Logger: &l, DBPing: okPing, RedisPing: okPing})

	resp, _ := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/qr/guessed-token-123?x=1", nil))
	require.Equal(t, http.StatusNotFound, resp.StatusCode)

	var entry map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
	assert.Equal(t, "warn", entry["level"])
	assert.EqualValues(t, http.StatusNotFound, entry["status"])
	assert.Equal(t, "unmatched", entry["route"])
	assert.NotContains(t, logs.String(), "guessed-token-123")
}

func TestNewLogger_JSONWithServiceAndLevelByEnvironment(t *testing.T) {
	var dev bytes.Buffer
	dl := server.NewLogger(devConfig(), &dev)
	dl.Debug().Msg("hello")
	var entry map[string]any
	require.NoError(t, json.Unmarshal(dev.Bytes(), &entry))
	assert.Equal(t, "debug", entry["level"])
	assert.Equal(t, "enebula-charge", entry["service"])
	assert.Contains(t, entry, "time")

	var prod bytes.Buffer
	pl := server.NewLogger(prodConfig(), &prod)
	pl.Debug().Msg("hidden")
	pl.Info().Msg("shown")
	assert.NotContains(t, prod.String(), "hidden")
	assert.Contains(t, prod.String(), "shown")
}

func TestMounts_ReceiveTheAPIV1GroupAndDeps(t *testing.T) {
	quiet := zerolog.Nop()
	var gotDeps server.Deps
	var calls []string
	first := func(r fiber.Router, d server.Deps) {
		calls = append(calls, "first")
		gotDeps = d
		r.Get("/ping", func(c fiber.Ctx) error { return c.SendString("pong") })
	}
	second := func(r fiber.Router, _ server.Deps) {
		calls = append(calls, "second")
		r.Get("/other", func(c fiber.Ctx) error { return c.SendString("other") })
	}
	app := server.New(server.Deps{Cfg: devConfig(), Logger: &quiet}, first, second)

	assert.Equal(t, []string{"first", "second"}, calls, "mounts run once, in order")
	assert.Equal(t, "development", gotDeps.Cfg.Env)

	resp, body := send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "pong", string(body))
	resp, _ = send(t, app, httptest.NewRequest(http.MethodGet, "/api/v1/other", nil))
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	resp, _ = send(t, app, httptest.NewRequest(http.MethodGet, "/ping", nil))
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "mounted routes live under /api/v1 only")
}

// clientIPApp answers with the address c.IP() reports.
func clientIPApp(proxies ...string) *fiber.App {
	cfg := devConfig()
	for _, p := range proxies {
		cfg.TrustedProxies = append(cfg.TrustedProxies, netip.MustParsePrefix(p))
	}
	quiet := zerolog.Nop()
	return server.New(server.Deps{Cfg: cfg, Logger: &quiet}, func(r fiber.Router, _ server.Deps) {
		r.Get("/ip", func(c fiber.Ctx) error { return c.SendString(c.IP()) })
	})
}

// ipFrom serves app on a real loopback socket (app.Test fakes the peer), so the
// TCP peer is always 127.0.0.1, and returns what c.IP() reports for xff.
func ipFrom(t *testing.T, app *fiber.App, xff string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/api/v1/ip", nil)
	require.NoError(t, err)
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return string(body)
}

func TestClientIP_TrustedProxyHeaderIsUsed(t *testing.T) {
	// The test client is the proxy (127.0.0.1).
	assert.Equal(t, "203.0.113.9", ipFrom(t, clientIPApp("127.0.0.1/32"), "203.0.113.9"))
	assert.Equal(t, "203.0.113.9", ipFrom(t, clientIPApp("127.0.0.1/32"), "198.51.100.7, 203.0.113.9"),
		"the entry the proxy appended wins over what the client sent")
}

func TestClientIP_SpoofedHeaderFromUntrustedPeerIsIgnored(t *testing.T) {
	// Peer 127.0.0.1 is not in the trusted list: its header is not believed.
	assert.Equal(t, "127.0.0.1", ipFrom(t, clientIPApp("10.0.0.0/8"), "1.2.3.4"))
	// No proxies configured: the header is never believed.
	assert.Equal(t, "127.0.0.1", ipFrom(t, clientIPApp(), "1.2.3.4"))
}
