package identity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/server"
)

const testJWTSecret = "test-jwt-secret-0123456789abcdef0123456789"

var start = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

// fakeSender records every SMS instead of sending it.
type fakeSender struct {
	mu   sync.Mutex
	msgs []sms
}

type sms struct{ to, text string }

var codeRe = regexp.MustCompile(`\b(\d{6})\b`)

func (f *fakeSender) Send(_ context.Context, e164, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, sms{e164, text})
	return nil
}

// lastCode returns the code in the last SMS sent to e164.
func (f *fakeSender) lastCode(t *testing.T, e164 string) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.msgs) - 1; i >= 0; i-- {
		if f.msgs[i].to == e164 {
			m := codeRe.FindStringSubmatch(f.msgs[i].text)
			require.NotNil(t, m, "no code in %q", f.msgs[i].text)
			return m[1]
		}
	}
	t.Fatalf("no SMS sent to %s", e164)
	return ""
}

func (f *fakeSender) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.msgs)
}

type harness struct {
	t      *testing.T
	cfg    config.Config
	pool   *pgxpool.Pool
	mr     *miniredis.Miniredis
	rdb    *redis.Client
	clk    *clock.Fake
	sender *fakeSender
	svc    *identity.Service
	app    *fiber.App
}

func devCfg() config.Config {
	return config.Config{Env: "development", JWTSecret: testJWTSecret, CORSOrigins: []string{"http://localhost:5173"}}
}

func prodCfg() config.Config {
	return config.Config{Env: "production", JWTSecret: testJWTSecret, CORSOrigins: []string{"https://charge.example.rw"}}
}

// testRoutes are stand-ins for later modules' protected endpoints.
func testRoutes(r fiber.Router, _ server.Deps) {
	r.Post("/test/chargers/control", identity.Require(identity.PermChargersControl), func(c fiber.Ctx) error {
		return httpx.OK(c, fiber.Map{"ok": true})
	})
	r.Get("/test/mine", identity.Require(identity.PermSessionsReadOwn), identity.RequireCustomer(),
		func(c fiber.Ctx) error { return httpx.OK(c, fiber.Map{"ok": true}) })
	r.Get("/test/authmodes", func(c fiber.Ctx) error { return httpx.OK(c, identity.AuthModesFrom(c)) })
	r.Get("/test/whoami", identity.Require(identity.PermChargersRead), func(c fiber.Ctx) error {
		p, ok := identity.PrincipalFrom(c)
		if !ok {
			return errors.New("no principal")
		}
		return httpx.OK(c, fiber.Map{"user_id": p.UserID, "role": p.Role, "org_id": p.OrgID})
	})
}

// newHarness builds the service and app. opts adjust the service options
// (a nil Sender, a captured logger, the default bcrypt cost).
func newHarness(t *testing.T, cfg config.Config, opts ...func(*identity.Options)) *harness {
	t.Helper()
	pool := dbtest.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	clk := clock.NewFake(start)
	sender := &fakeSender{}
	quiet := zerolog.Nop()

	o := identity.Options{
		Cfg: cfg, Pool: pool, Redis: rdb, Clock: clk, Sender: sender, Logger: &quiet,
		BcryptCost: bcrypt.MinCost, // fast tests; TestStaffLogin_BcryptCost12 checks the default
	}
	for _, f := range opts {
		f(&o)
	}
	svc, err := identity.NewService(o)
	require.NoError(t, err)

	app := server.New(server.Deps{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clk, Logger: o.Logger},
		identity.Mount(svc), testRoutes)
	return &harness{t: t, cfg: cfg, pool: pool, mr: mr, rdb: rdb, clk: clk, sender: sender, svc: svc, app: app}
}

type reply struct {
	status int
	header http.Header
	body   map[string]any
	raw    []byte
	resp   *http.Response
}

func (r reply) data() map[string]any {
	d, _ := r.body["data"].(map[string]any)
	return d
}

func (r reply) errCode() string {
	e, _ := r.body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func (r reply) cookie(name string) *http.Cookie {
	for _, c := range r.resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

type reqOpt func(*http.Request)

func withHeader(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }
func withBearer(tok string) reqOpt  { return withHeader("Authorization", "Bearer "+tok) }
func withCookie(c *http.Cookie) reqOpt {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value}) }
}
func withCSRF() reqOpt { return withHeader("X-EBC-CSRF", "1") }

func (h *harness) do(method, path string, body any, opts ...reqOpt) reply {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(h.t, err)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := h.app.Test(req, fiber.TestConfig{Timeout: 20 * time.Second})
	require.NoError(h.t, err)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(h.t, err)
	require.NoError(h.t, resp.Body.Close())
	out := reply{status: resp.StatusCode, header: resp.Header, raw: raw, resp: resp}
	if len(raw) > 0 {
		require.NoError(h.t, json.Unmarshal(raw, &out.body), "body: %s", raw)
	}
	return out
}

// loginCustomer runs the OTP flow over HTTP and returns the verify reply.
func (h *harness) loginCustomer(phone string) reply {
	h.t.Helper()
	r := h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": phone})
	require.Equal(h.t, http.StatusOK, r.status, "%s", r.raw)
	code := h.sender.lastCode(h.t, normalized(h.t, phone))
	r = h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": phone, "code": code})
	require.Equal(h.t, http.StatusOK, r.status, "%s", r.raw)
	return r
}

// verifyViaService requests and verifies a code with the service API.
func (h *harness) verifyViaService(phone string) identity.TokenPair {
	h.t.Helper()
	ctx := context.Background()
	require.NoError(h.t, h.svc.RequestOTP(ctx, phone, "192.0.2.1"))
	pair, err := h.svc.VerifyOTP(ctx, phone, h.sender.lastCode(h.t, normalized(h.t, phone)))
	require.NoError(h.t, err)
	return pair
}

// addStaff inserts a staff user with a bcrypt hash at the given cost.
func (h *harness) addStaff(email, password, role string, cost int) uuid.UUID {
	h.t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	require.NoError(h.t, err)
	var id uuid.UUID
	require.NoError(h.t, h.pool.QueryRow(context.Background(),
		`INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3) RETURNING id`,
		email, role, string(hash)).Scan(&id))
	return id
}

func (h *harness) suspend(id uuid.UUID) {
	h.t.Helper()
	_, err := h.pool.Exec(context.Background(),
		`UPDATE users SET suspended = true, suspended_at = now() WHERE id = $1`, id)
	require.NoError(h.t, err)
}

func (h *harness) userIDByPhone(e164 string) uuid.UUID {
	h.t.Helper()
	var id uuid.UUID
	require.NoError(h.t, h.pool.QueryRow(context.Background(), `SELECT id FROM users WHERE phone = $1`, e164).Scan(&id))
	return id
}

// apiCode extracts the machine-readable code of a service error.
func apiCode(err error) string {
	var ae *httpx.APIError
	if errors.As(err, &ae) {
		return ae.Code
	}
	var rl *identity.RateLimitedError
	if errors.As(err, &rl) {
		return "rate_limited"
	}
	return ""
}
