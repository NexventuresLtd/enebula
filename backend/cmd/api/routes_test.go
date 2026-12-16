package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/admin"
	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/geo"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/partner"
	"github.com/enebula/charge/internal/qr"
	"github.com/enebula/charge/internal/realtime"
	"github.com/enebula/charge/internal/receipts"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
	"github.com/enebula/charge/internal/wallet"
)

// publicRoutes answer without a bearer token.
var publicRoutes = map[string]bool{
	"GET /api/v1/health":                      true,
	"GET /api/v1/openapi.yaml":                true,
	"POST /api/v1/auth/register":              true,
	"POST /api/v1/auth/login":                 true,
	"POST /api/v1/auth/otp/request":           true,
	"POST /api/v1/auth/otp/verify":            true,
	"POST /api/v1/auth/staff/login":           true,
	"POST /api/v1/auth/email/request":         true,
	"POST /api/v1/auth/email/verify":          true,
	"POST /api/v1/auth/password/forgot":       true,
	"POST /api/v1/auth/password/reset":        true,
	"POST /api/v1/auth/passkey/login/options": true,
	"POST /api/v1/auth/passkey/login":         true,
	"POST /api/v1/auth/refresh":               true, // cookie + CSRF header
	"POST /api/v1/auth/logout":                true, // cookie + CSRF header
	"GET /api/v1/config":                      true,
	"GET /api/v1/ws":                          true, // single-use ticket
	"GET /api/v1/stations":                    true,
	"GET /api/v1/stations/:id":                true,
	"GET /api/v1/qr/:token":                   true,
	"POST /api/v1/webhooks/nexpay":            true, // provider signature
	"POST /api/v1/webhooks/intouchpay":        true,
}

// selfAuthenticated check the bearer token (version included) themselves and
// are deliberately open while a password change is required.
var selfAuthenticated = map[string]bool{
	"GET /api/v1/auth/me":        true,
	"POST /api/v1/auth/password": true,
}

var routeParam = regexp.MustCompile(`:[a-zA-Z_]+`)

// testAPI is the whole API as cmd/api assembles it, on a test database.
type testAPI struct {
	app  *fiber.App
	pool *pgxpool.Pool
	ids  *identity.Service
}

func newTestAPI(t *testing.T) testAPI {
	t.Helper()
	ctx := context.Background()
	pool := dbtest.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	quiet := zerolog.Nop()
	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123",
		PaymentDefault: "simulator", MinTopupRWF: 5000, OfflineAfter: 90 * time.Second, AuthLifetime: 5 * time.Minute,
		StartTimeout: 120 * time.Second, OCPPCommandTimeout: 30 * time.Second, InterruptedGrace: 10 * time.Minute,
		ReconcileInterval: 5 * time.Minute, AuthLoginPerIP: 1000, AuthRegisterPerIP: 1000}

	ids, err := identity.NewService(identity.Options{Cfg: cfg, Pool: pool, Redis: rdb, Logger: &quiet, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	ws, err := wallet.NewService(wallet.Options{Pool: pool, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	pay, err := buildPayments(cfg, pool, rdb, ws, quiet, nil)
	require.NoError(t, err)
	require.NotNil(t, pay)
	st, err := stations.NewService(stations.Options{Pool: pool, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	tf, err := tariff.NewService(tariff.Options{Pool: pool})
	require.NoError(t, err)
	qrs, err := qr.NewService(qr.Options{Pool: pool})
	require.NoError(t, err)
	rc, err := receipts.NewService(receipts.Options{Pool: pool})
	require.NoError(t, err)
	ss, err := sessions.NewService(sessions.Options{Pool: pool, Wallet: ws, QR: qrs, Receipts: rc,
		Clock: clock.Real, Cfg: cfg, Logger: &quiet})
	require.NoError(t, err)
	t.Cleanup(ss.Close)
	adm, err := admin.NewService(admin.Options{Pool: pool, Clock: clock.Real, OfflineAfter: cfg.OfflineAfter,
		Identity: ids, Wallet: ws, Stations: st, Sessions: ss, Receipts: rc, Commander: &gatewayRef{}, Logger: &quiet})
	require.NoError(t, err)
	prt, err := partner.NewService(partner.Options{Pool: pool, Clock: clock.Real, Stations: st, OfflineAfter: cfg.OfflineAfter})
	require.NoError(t, err)
	hub, err := realtime.NewHub(realtime.Options{Clock: clock.Real, Log: quiet,
		Access: realtime.DBAccess{Identity: ids, Sessions: ss, Stations: st, OfflineAfter: cfg.OfflineAfter}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = hub.Close(context.Background()) })
	app := server.New(server.Deps{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clock.Real, Logger: &quiet},
		apiMounts(modules{identity: ids, wallet: ws, payments: pay, stations: st, tariff: tf,
			geo: geo.Detect(ctx, pool), qr: qrs, sessions: ss, receipts: rc, admin: adm, partner: prt,
			realtime: realtimeMount(cfg, hub, rdb, quiet)}, rdb)...)
	return testAPI{app: app, pool: pool, ids: ids}
}

// routesOf lists the app's routes as "GET /api/v1/stations/:id", each once,
// without the HEAD and OPTIONS ones the framework adds.
func routesOf(app *fiber.App) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range app.GetRoutes(true) {
		key := r.Method + " " + r.Path
		if r.Method == fiber.MethodHead || r.Method == fiber.MethodOptions || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

// M4 / R116: every route of the API either is public, is one of the two that
// authenticate themselves, or goes through identity.Require, which enforces
// the token version (401 for a token issued before a bump) and the
// must_change_password gate (403 password_change_required). A new route
// that authenticates some other way fails this test.
func TestEveryAuthenticatedRouteGoesThroughRequire(t *testing.T) {
	ctx := context.Background()
	a := newTestAPI(t)
	app, pool, ids := a.app, a.pool, a.ids

	// A customer who must change their password, and one whose token is
	// from before a revocation.
	gated, err := ids.Register(ctx, "0780000041", "correct horse battery", "")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE users SET must_change_password = true WHERE phone = '+250780000041'`)
	require.NoError(t, err)
	stale, err := ids.Register(ctx, "0780000042", "correct horse battery", "")
	require.NoError(t, err)
	var staleID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM users WHERE phone = '+250780000042'`).Scan(&staleID))
	require.NoError(t, identity.RevokeAllSessions(ctx, pool, staleID, time.Now()))

	call := func(method, path, token string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Idempotency-Key", uuid.NewString())
		res, err := app.Test(req, fiber.TestConfig{Timeout: 20 * time.Second})
		require.NoError(t, err)
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		return res.StatusCode, string(b)
	}

	seen := map[string]bool{}
	probed := 0
	for _, key := range routesOf(app) {
		seen[key] = true
		if publicRoutes[key] {
			continue
		}
		method, path, _ := strings.Cut(routeParam.ReplaceAllString(key, uuid.NewString()), " ")
		status, body := call(method, path, stale.AccessToken)
		assert.Equal(t, http.StatusUnauthorized, status, "%s with a revoked token: %s", key, body)
		if selfAuthenticated[key] {
			continue
		}
		status, body = call(method, path, gated.AccessToken)
		assert.Equal(t, http.StatusForbidden, status, "%s must go through identity.Require: %s", key, body)
		assert.Contains(t, body, `"password_change_required"`, key)
		probed++
	}
	for key := range publicRoutes {
		assert.True(t, seen[key], "public route %s still exists (keep the list exact)", key)
	}
	for key := range selfAuthenticated {
		assert.True(t, seen[key], "%s still exists", key)
	}
	assert.Greater(t, probed, 20, "the customer, wallet, payment, session, receipt and admin routes were probed")

	// The gate leaves /auth/me open.
	status, body := call(http.MethodGet, "/api/v1/auth/me", gated.AccessToken)
	assert.Equal(t, http.StatusOK, status, body)
}
