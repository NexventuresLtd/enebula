package wallet_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/wallet"
)

// smsBox records the codes the identity service sends.
type smsBox struct {
	mu   sync.Mutex
	last map[string]string
}

var sixDigits = regexp.MustCompile(`\b(\d{6})\b`)

func (b *smsBox) Send(_ context.Context, e164, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last[e164] = sixDigits.FindString(text)
	return nil
}

type api struct {
	*env
	ids *identity.Service
	sms *smsBox
	mr  *miniredis.Miniredis
	app *fiber.App
}

func newAPI(t *testing.T) *api {
	t.Helper()
	e := newEnv(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	quiet := zerolog.Nop()
	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123456789"}
	box := &smsBox{last: map[string]string{}}
	ids, err := identity.NewService(identity.Options{
		Cfg: cfg, Pool: e.pool, Redis: rdb, Clock: clock.Real, Sender: box, Logger: &quiet,
		BcryptCost: bcrypt.MinCost,
	})
	require.NoError(t, err)
	app := server.New(server.Deps{Cfg: cfg, Pool: e.pool, Redis: rdb, Clock: clock.Real, Logger: &quiet},
		identity.Mount(ids), wallet.Mount(e.svc, rdb))
	return &api{env: e, ids: ids, sms: box, mr: mr, app: app}
}

// signIn creates (or signs in) a customer by OTP and returns the access token
// and the user id.
func (a *api) signIn(e164 string) (string, uuid.UUID) {
	a.t.Helper()
	require.NoError(a.t, a.ids.RequestOTP(a.ctx, e164, "192.0.2.10"))
	a.sms.mu.Lock()
	code := a.sms.last[e164]
	a.sms.mu.Unlock()
	pair, err := a.ids.VerifyOTP(a.ctx, e164, code)
	require.NoError(a.t, err)
	var id uuid.UUID
	require.NoError(a.t, a.pool.QueryRow(a.ctx, `SELECT id FROM users WHERE phone = $1`, e164).Scan(&id))
	return pair.AccessToken, id
}

func (a *api) staff(role string) string {
	a.t.Helper()
	email := role + "@enebularw.com"
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	require.NoError(a.t, err)
	_, err = a.pool.Exec(a.ctx, `INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3)`, email, role, string(hash))
	require.NoError(a.t, err)
	pair, err := a.ids.StaffLogin(a.ctx, email, "correct horse battery")
	require.NoError(a.t, err)
	return pair.AccessToken
}

type resp struct {
	status int
	raw    []byte
	body   map[string]any
}

func (r resp) data() map[string]any { d, _ := r.body["data"].(map[string]any); return d }
func (r resp) errField(k string) any {
	e, _ := r.body["error"].(map[string]any)
	return e[k]
}

func (a *api) do(method, path, token string, body any) resp {
	a.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(a.t, err)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := a.app.Test(req, fiber.TestConfig{Timeout: 20 * time.Second})
	require.NoError(a.t, err)
	raw, err := io.ReadAll(res.Body)
	require.NoError(a.t, err)
	out := resp{status: res.StatusCode, raw: raw}
	if len(raw) > 0 && strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		require.NoError(a.t, json.Unmarshal(raw, &out.body), "%s", raw)
	}
	return out
}

func TestWalletEndpoints_OwnerOnly(t *testing.T) {
	a := newAPI(t)
	tokA, _ := a.signIn("+250788000101")
	tokB, userB := a.signIn("+250788000102")
	walletB, err := wallet.WalletFor(a.ctx, a.pool, userB)
	require.NoError(t, err)
	a.mustDeposit(walletB, 5000)

	r := a.do(http.MethodGet, "/api/v1/wallet", tokA, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, map[string]any{"total": 0.0, "held": 0.0, "available": 0.0}, r.data()["balance"])
	assert.Equal(t, "RWF", r.data()["currency"])
	assert.Equal(t, false, r.data()["has_pin"])
	assert.Equal(t, false, r.data()["pin_locked"])
	assert.NotContains(t, string(r.raw), walletB.String())

	r = a.do(http.MethodGet, "/api/v1/wallet", tokB, nil)
	require.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, 5000.0, r.data()["balance"].(map[string]any)["total"])

	// There is no way to name another wallet: ids in the path or query are
	// not routes or are ignored.
	r = a.do(http.MethodGet, "/api/v1/wallet/"+walletB.String(), tokA, nil)
	assert.Equal(t, http.StatusNotFound, r.status)
	r = a.do(http.MethodGet, "/api/v1/wallet?wallet_id="+walletB.String()+"&user_id="+userB.String(), tokA, nil)
	require.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, 0.0, r.data()["balance"].(map[string]any)["total"])
	r = a.do(http.MethodGet, "/api/v1/wallet/ledger?wallet_id="+walletB.String(), tokA, nil)
	require.Equal(t, http.StatusOK, r.status)
	assert.Empty(t, r.body["data"])
	assert.Equal(t, 0.0, r.body["meta"].(map[string]any)["total"])

	// A's PIN does not touch B's.
	r = a.do(http.MethodPost, "/api/v1/wallet/pin", tokA, map[string]any{"pin": "1234"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	r = a.do(http.MethodGet, "/api/v1/wallet", tokB, nil)
	assert.Equal(t, false, r.data()["has_pin"])
	r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tokB, map[string]any{"pin": "1234"})
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "no_pin", r.errField("code"))

	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/wallet"},
		{http.MethodGet, "/api/v1/wallet/ledger"},
		{http.MethodPost, "/api/v1/wallet/pin"},
		{http.MethodPost, "/api/v1/wallet/pin/verify"},
	}
	for _, rt := range routes {
		r = a.do(rt.method, rt.path, "", map[string]any{"pin": "1234"})
		assert.Equal(t, http.StatusUnauthorized, r.status, "%s %s without a token", rt.method, rt.path)
		r = a.do(rt.method, rt.path, "not-a-token", map[string]any{"pin": "1234"})
		assert.Equal(t, http.StatusUnauthorized, r.status, "%s %s with a bad token", rt.method, rt.path)
	}
	for _, role := range []string{"super_admin", "enebula_admin", "operations_manager", "station_manager",
		"partner_admin", "partner_staff", "support_agent"} {
		tok := a.staff(role)
		for _, rt := range routes {
			r = a.do(rt.method, rt.path, tok, map[string]any{"pin": "1234"})
			assert.Equal(t, http.StatusForbidden, r.status, "%s on %s %s", role, rt.method, rt.path)
		}
	}
}

func TestWalletLedger_ShapeAndPaging(t *testing.T) {
	a := newAPI(t)
	tok, user := a.signIn("+250788000201")
	w, err := wallet.WalletFor(a.ctx, a.pool, user)
	require.NoError(t, err)
	_, err = a.deposit(w, 5000, "payment:secret-key-1:credit")
	require.NoError(t, err)
	_, err = a.deduct(w, 1200, "session:secret-key-2:cost:1")
	require.NoError(t, err)
	_, err = a.adjust(w, 100, "admin:secret-key-3")
	require.NoError(t, err)

	r := a.do(http.MethodGet, "/api/v1/wallet/ledger", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.NotContains(t, string(r.raw), "secret-key")
	assert.NotContains(t, string(r.raw), "idempotency")
	assert.NotContains(t, string(r.raw), w.String())
	assert.Equal(t, 3.0, r.body["meta"].(map[string]any)["total"])

	items := r.body["data"].([]any)
	require.Len(t, items, 3)
	first := items[0].(map[string]any)
	keys := make([]string, 0, len(first))
	for k := range first {
		keys = append(keys, k)
	}
	assert.ElementsMatch(t, []string{"id", "type", "amount", "balance_after", "note", "created_at"}, keys)
	assert.Equal(t, "adjustment", first["type"], "newest first")
	assert.Equal(t, 100.0, first["amount"])
	assert.Equal(t, 3900.0, first["balance_after"])
	assert.Equal(t, "charge", items[1].(map[string]any)["type"])
	assert.Equal(t, -1200.0, items[1].(map[string]any)["amount"])
	assert.Equal(t, "deposit", items[2].(map[string]any)["type"])

	r = a.do(http.MethodGet, "/api/v1/wallet/ledger?limit=1&offset=1", tok, nil)
	require.Equal(t, http.StatusOK, r.status)
	items = r.body["data"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, "charge", items[0].(map[string]any)["type"])
	assert.Equal(t, 3.0, r.body["meta"].(map[string]any)["total"])
	assert.Equal(t, 1.0, r.body["meta"].(map[string]any)["limit"])
	assert.Equal(t, 1.0, r.body["meta"].(map[string]any)["offset"])

	r = a.do(http.MethodGet, "/api/v1/wallet/ledger?limit=0", tok, nil)
	assert.Equal(t, http.StatusBadRequest, r.status)
}

func TestWalletPIN_HTTP(t *testing.T) {
	a := newAPI(t)
	tok, user := a.signIn("+250788000301")

	r := a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tok, map[string]any{"pin": "1234"})
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "no_pin", r.errField("code"))

	for _, bad := range []any{"123", "12345", "abcd", nil} {
		r = a.do(http.MethodPost, "/api/v1/wallet/pin", tok, map[string]any{"pin": bad})
		assert.Equal(t, http.StatusBadRequest, r.status, "%v", bad)
		assert.Equal(t, "invalid_pin", r.errField("code"), "%v: %s", bad, r.raw)
	}
	r = a.do(http.MethodPost, "/api/v1/wallet/pin", tok, map[string]any{"pin": 1234})
	assert.Equal(t, http.StatusBadRequest, r.status, "a number is not a PIN string")
	assert.Equal(t, "bad_request", r.errField("code"))
	r = a.do(http.MethodPost, "/api/v1/wallet/pin", tok, nil)
	assert.Equal(t, http.StatusBadRequest, r.status)

	resetLimits := func() { a.mr.FlushAll() } // this test is not about the limit (TestWalletPIN_RateLimited is)
	resetLimits()

	// The first PIN needs no further proof: the OTP sign-in is the proof.
	r = a.do(http.MethodPost, "/api/v1/wallet/pin", tok, map[string]any{"pin": "1234"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, true, r.data()["has_pin"])
	assert.NotContains(t, string(r.raw), "$2")

	r = a.do(http.MethodPost, "/api/v1/wallet/pin", tok, map[string]any{"pin": "9999"})
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "current_pin_required", r.errField("code"))

	r = a.do(http.MethodPost, "/api/v1/wallet/pin", tok, map[string]any{"pin": "9999", "current_pin": "0000"})
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "wrong_pin", r.errField("code"))
	assert.Equal(t, 2.0, r.errField("attempts_left"))

	r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tok, map[string]any{"pin": "0000"})
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "wrong_pin", r.errField("code"))
	assert.Equal(t, 1.0, r.errField("attempts_left"))
	assert.NotEmpty(t, r.errField("request_id"))

	r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tok, map[string]any{"pin": "0000"})
	assert.Equal(t, http.StatusLocked, r.status)
	assert.Equal(t, "pin_locked", r.errField("code"))

	r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tok, map[string]any{"pin": "1234"})
	assert.Equal(t, http.StatusLocked, r.status, "the correct PIN is refused while locked")
	r = a.do(http.MethodPost, "/api/v1/wallet/pin", tok, map[string]any{"pin": "9999", "current_pin": "1234"})
	assert.Equal(t, http.StatusLocked, r.status, "no change while locked")
	assert.Equal(t, "pin_locked", r.errField("code"))

	r = a.do(http.MethodGet, "/api/v1/wallet", tok, nil)
	assert.Equal(t, true, r.data()["pin_locked"])

	// A top-up (Task 10) unlocks; here the service call stands in for it.
	a.unlock(user)
	resetLimits()
	r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tok, map[string]any{"pin": "1234"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, true, r.data()["verified"])
	assert.Equal(t, 3.0, r.data()["attempts_left"])

	r = a.do(http.MethodPost, "/api/v1/wallet/pin", tok, map[string]any{"pin": "4321", "current_pin": "1234"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tok, map[string]any{"pin": "4321"})
	require.Equal(t, http.StatusOK, r.status)
}

func TestWalletPIN_RateLimited(t *testing.T) {
	a := newAPI(t)
	tok, _ := a.signIn("+250788000401")
	other, _ := a.signIn("+250788000402")

	r := a.do(http.MethodPost, "/api/v1/wallet/pin", tok, map[string]any{"pin": "1234"})
	require.Equal(t, http.StatusOK, r.status)
	for i := range 9 {
		r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tok, map[string]any{"pin": "1234"})
		require.Equal(t, http.StatusOK, r.status, "request %d", i+2)
	}
	r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tok, map[string]any{"pin": "1234"})
	assert.Equal(t, http.StatusTooManyRequests, r.status, "the 11th PIN request in 15 minutes")
	assert.Equal(t, "rate_limited", r.errField("code"))
	r = a.do(http.MethodPost, "/api/v1/wallet/pin", tok, map[string]any{"pin": "1111", "current_pin": "1234"})
	assert.Equal(t, http.StatusTooManyRequests, r.status, "set and verify share the budget")

	r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", other, map[string]any{"pin": "1234"})
	assert.Equal(t, http.StatusBadRequest, r.status, "another customer has their own budget")

	r = a.do(http.MethodGet, "/api/v1/wallet", tok, nil)
	assert.Equal(t, http.StatusOK, r.status, "reading the wallet is not PIN-limited")

	a.mr.FastForward(15*time.Minute + time.Second)
	r = a.do(http.MethodPost, "/api/v1/wallet/pin/verify", tok, map[string]any{"pin": "1234"})
	assert.Equal(t, http.StatusOK, r.status, "the window resets")
}
