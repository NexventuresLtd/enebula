package payments_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/server"
)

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
	ids     *identity.Service
	sms     *smsBox
	app     *fiber.App
	srvLogs *syncBuffer
}

func newAPI(t *testing.T, opts ...envOpt) *api {
	t.Helper()
	e := newEnv(t, opts...)
	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123456789"}
	box := &smsBox{last: map[string]string{}}
	quiet := zerolog.Nop()
	ids, err := identity.NewService(identity.Options{
		Cfg: cfg, Pool: e.pool, Redis: e.rdb, Clock: clock.Real, Sender: box, Logger: &quiet, BcryptCost: bcrypt.MinCost,
	})
	require.NoError(t, err)
	srvLogs := &syncBuffer{}
	sl := zerolog.New(srvLogs)
	app := server.New(server.Deps{Cfg: cfg, Pool: e.pool, Redis: e.rdb, Clock: clock.Real, Logger: &sl},
		identity.Mount(ids), payments.Mount(e.svc))
	return &api{env: e, ids: ids, sms: box, app: app, srvLogs: srvLogs}
}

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

func (a *api) staff(role identity.Role) string {
	a.t.Helper()
	email := string(role) + "@enebularw.com"
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	require.NoError(a.t, err)
	_, err = a.pool.Exec(a.ctx, `INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3)`, email, string(role), string(hash))
	require.NoError(a.t, err)
	pair, err := a.ids.StaffLogin(a.ctx, email, "correct horse battery")
	require.NoError(a.t, err)
	return pair.AccessToken
}

type resp struct {
	status int
	header http.Header
	raw    []byte
	body   map[string]any
}

func (r resp) data() map[string]any { d, _ := r.body["data"].(map[string]any); return d }
func (r resp) code() string {
	e, _ := r.body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func (a *api) raw(method, path string, h http.Header, body []byte) resp {
	a.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, vs := range h {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	res, err := a.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	require.NoError(a.t, err)
	b, err := io.ReadAll(res.Body)
	require.NoError(a.t, err)
	_ = res.Body.Close()
	out := resp{status: res.StatusCode, header: res.Header, raw: b}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &out.body)
	}
	return out
}

func (a *api) do(method, path, token, idemKey string, body any) resp {
	a.t.Helper()
	h := http.Header{}
	var b []byte
	if body != nil {
		switch v := body.(type) {
		case string:
			b = []byte(v)
		default:
			var err error
			b, err = json.Marshal(v)
			require.NoError(a.t, err)
		}
		h.Set("Content-Type", "application/json")
	}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	if idemKey != "" {
		h.Set("Idempotency-Key", idemKey)
	}
	return a.raw(method, path, h, b)
}

func topupBody(amount int64, ph string) map[string]any {
	return map[string]any{"amount": amount, "channel": "mtn_momo", "phone": ph}
}

func TestTopupHTTP_CreatedAndReadBack(t *testing.T) {
	a := newAPI(t)
	tok, _ := a.signIn(randomPhone())
	r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "key-1", topupBody(5000, phoneMTN))
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	d := r.data()
	keys := make([]string, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	assert.Equal(t, []string{"amount", "channel", "created_at", "currency", "id", "phone_masked", "reference", "status", "updated_at"}, keys,
		"no idempotency key, provider reference or raw phone")
	assert.Equal(t, "pending", d["status"])
	assert.Equal(t, "RWF", d["currency"])
	assert.Equal(t, "+25078*****56", d["phone_masked"])
	assert.NotContains(t, string(r.raw), "788123456")

	again := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "key-1", topupBody(5000, phoneMTN))
	require.Equal(t, http.StatusCreated, again.status)
	assert.Equal(t, d["id"], again.data()["id"], "a retried tap returns the same payment")

	conflict := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "key-1", topupBody(6000, phoneMTN))
	assert.Equal(t, http.StatusConflict, conflict.status)
	assert.Equal(t, "idempotency_conflict", conflict.code())

	got := a.do(http.MethodGet, "/api/v1/payments/"+d["id"].(string), tok, "", nil)
	require.Equal(t, http.StatusOK, got.status, "%s", got.raw)
	assert.Equal(t, d["reference"], got.data()["reference"])
}

func TestTopupHTTP_Errors(t *testing.T) {
	a := newAPI(t)
	tok, _ := a.signIn(randomPhone())
	for name, tc := range map[string]struct {
		key    string
		body   any
		status int
		code   string
	}{
		"missing key":     {"", topupBody(5000, phoneMTN), 400, "idempotency_key_required"},
		"long key":        {strings.Repeat("k", 129), topupBody(5000, phoneMTN), 400, "invalid_idempotency_key"},
		"below minimum":   {"k1", topupBody(4999, phoneMTN), 422, "amount_too_low"},
		"airtel on mtn":   {"k2", topupBody(5000, "0728123456"), 422, "invalid_phone"},
		"foreign on mtn":  {"k3", topupBody(5000, "+254712345678"), 422, "invalid_phone"},
		"airtel channel":  {"k4", map[string]any{"amount": 5000, "channel": "airtel_money", "phone": "0728123456"}, 422, "channel_unavailable"},
		"unknown channel": {"k5", map[string]any{"amount": 5000, "channel": "cash", "phone": phoneMTN}, 422, "invalid_channel"},
		"fraction":        {"k6", `{"amount": 5000.5, "channel": "mtn_momo", "phone": "0788123456"}`, 400, "invalid_body"},
	} {
		r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, tc.key, tc.body)
		assert.Equal(t, tc.status, r.status, "%s: %s", name, r.raw)
		assert.Equal(t, tc.code, r.code(), name)
	}
}

func TestTopupHTTP_FailedAtSubmissionIs201(t *testing.T) {
	a := newAPI(t)
	tok, _ := a.signIn(randomPhone())
	r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k", topupBody(5000, phoneRejected))
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Equal(t, "failed", r.data()["status"])
	assert.Equal(t, "payer_not_found", r.data()["failure_code"])
}

func TestTopupHTTP_RateLimited(t *testing.T) {
	a := newAPI(t)
	tok, _ := a.signIn(randomPhone())
	for i := range 10 {
		r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k"+string(rune('a'+i)), topupBody(5000, phoneMTN))
		require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	}
	r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k-11", topupBody(5000, phoneMTN))
	assert.Equal(t, http.StatusTooManyRequests, r.status)
}

func TestPaymentOwnerOnly(t *testing.T) {
	a := newAPI(t)
	alice, _ := a.signIn(randomPhone())
	bob, _ := a.signIn(randomPhone())
	r := a.do(http.MethodPost, "/api/v1/payments/topups", alice, "k", topupBody(5000, phoneMTN))
	require.Equal(t, http.StatusCreated, r.status)
	id := r.data()["id"].(string)

	got := a.do(http.MethodGet, "/api/v1/payments/"+id, bob, "", nil)
	assert.Equal(t, http.StatusNotFound, got.status, "another customer's payment does not exist for them")
	assert.Equal(t, "not_found", got.code())
	assert.NotContains(t, string(got.raw), "EBC-")
	assert.Equal(t, http.StatusNotFound, a.do(http.MethodGet, "/api/v1/payments/not-a-uuid", alice, "", nil).status)
	assert.Equal(t, http.StatusNotFound, a.do(http.MethodGet, "/api/v1/payments/"+uuid.NewString(), alice, "", nil).status)
	assert.Equal(t, http.StatusOK, a.do(http.MethodGet, "/api/v1/payments/"+id, alice, "", nil).status)
}

func TestPaymentsRoutesRequireCustomer(t *testing.T) {
	a := newAPI(t)
	cust, _ := a.signIn(randomPhone())
	r := a.do(http.MethodPost, "/api/v1/payments/topups", cust, "k", topupBody(5000, phoneMTN))
	require.Equal(t, http.StatusCreated, r.status)
	id := r.data()["id"].(string)

	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/payments/topups"},
		{http.MethodGet, "/api/v1/payments/" + id},
	}
	for _, rt := range routes {
		var body any
		if rt.method == http.MethodPost {
			body = topupBody(5000, phoneMTN)
		}
		assert.Equal(t, http.StatusUnauthorized, a.do(rt.method, rt.path, "", "k2", body).status, "no token: %s", rt.path)
	}
	for _, role := range []identity.Role{identity.RoleSuperAdmin, identity.RoleEnebulaAdmin, identity.RoleOperationsManager, identity.RoleSupportAgent} {
		tok := a.staff(role)
		for _, rt := range routes {
			var body any
			if rt.method == http.MethodPost {
				body = topupBody(5000, phoneMTN)
			}
			res := a.do(rt.method, rt.path, tok, "k-"+string(role), body)
			assert.Equal(t, http.StatusForbidden, res.status, "%s on %s %s", role, rt.method, rt.path)
		}
	}
}

func TestFrontendCannotMarkPaid(t *testing.T) {
	// The only request body has no status or paid amount.
	typ := reflect.TypeOf(payments.TopupRequest{})
	var fields []string
	for i := range typ.NumField() {
		fields = append(fields, strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
	}
	sort.Strings(fields)
	assert.Equal(t, []string{"amount", "channel", "phone"}, fields)

	a := newAPI(t)
	tok, _ := a.signIn(randomPhone())
	for _, extra := range []string{"status", "amount_paid", "paid", "provider_ref", "reference"} {
		b := topupBody(5000, phoneMTN)
		b[extra] = "successful"
		r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k-"+extra, b)
		assert.Equal(t, http.StatusBadRequest, r.status, extra)
		assert.Equal(t, "invalid_body", r.code())
	}
	r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k", topupBody(5000, phoneMTN))
	require.Equal(t, http.StatusCreated, r.status)
	id := r.data()["id"].(string)
	for _, m := range []string{http.MethodPatch, http.MethodPut, http.MethodPost, http.MethodDelete} {
		res := a.do(m, "/api/v1/payments/"+id, tok, "", map[string]any{"status": "successful"})
		assert.Contains(t, []int{http.StatusNotFound, http.StatusMethodNotAllowed}, res.status, m)
	}
	// and a signed-in customer cannot fake a webhook either
	res := a.do(http.MethodPost, "/api/v1/webhooks/nexpay", tok, "", map[string]any{"id": "x", "type": "payment.succeeded"})
	assert.Equal(t, http.StatusUnauthorized, res.status)
	var status string
	require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT status FROM payments WHERE id = $1`, id).Scan(&status))
	assert.Equal(t, "pending", status)
}

func TestGetPayment_PollsProviderAtMostEvery20s(t *testing.T) {
	a := newAPI(t)
	tok, userID := a.signIn(randomPhone())
	r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k", topupBody(5000, phoneOK))
	require.Equal(t, http.StatusCreated, r.status)
	id := r.data()["id"].(string)
	gets := func() int {
		n := 0
		for _, q := range a.fake.Requests() {
			if q.Method == http.MethodGet {
				n++
			}
		}
		return n
	}
	got := a.do(http.MethodGet, "/api/v1/payments/"+id, tok, "", nil)
	assert.Equal(t, "pending", got.data()["status"])
	assert.Equal(t, 1, gets(), "the first read re-reads the provider")

	a.settle(r.data()["reference"].(string), "")
	got = a.do(http.MethodGet, "/api/v1/payments/"+id, tok, "", nil)
	assert.Equal(t, "pending", got.data()["status"], "throttled: no provider read within 20 s")
	assert.Equal(t, 1, gets())

	a.mr.FastForward(21 * time.Second)
	got = a.do(http.MethodGet, "/api/v1/payments/"+id, tok, "", nil)
	assert.Equal(t, "successful", got.data()["status"])
	assert.Equal(t, 2, gets())
	walletID := uuid.Nil
	require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT id FROM wallets WHERE user_id = $1`, userID).Scan(&walletID))
	assert.EqualValues(t, 5000, a.balance(walletID))

	a.mr.FastForward(21 * time.Second)
	a.do(http.MethodGet, "/api/v1/payments/"+id, tok, "", nil)
	assert.Equal(t, 2, gets(), "a settled payment is never re-read")
}

func TestGetPayment_ThrottleWithoutRedisUsesLastCheck(t *testing.T) {
	e := newEnv(t, withoutRedis())
	userID, _ := e.customer()
	p := e.start(userID, 5000, phoneOK)
	_, err := e.svc.Get(e.ctx, userID, p.ID, true)
	require.NoError(t, err)
	_, err = e.svc.Get(e.ctx, userID, p.ID, true)
	require.NoError(t, err)
	gets := 0
	for _, q := range e.fake.Requests() {
		if q.Method == http.MethodGet {
			gets++
		}
	}
	assert.Equal(t, 1, gets)
	e.clk.Advance(21 * time.Second)
	_, err = e.svc.Get(e.ctx, userID, p.ID, true)
	require.NoError(t, err)
	gets = 0
	for _, q := range e.fake.Requests() {
		if q.Method == http.MethodGet {
			gets++
		}
	}
	assert.Equal(t, 2, gets)
}

func TestWebhookHTTP(t *testing.T) {
	a := newAPI(t)
	userID, walletID := a.customer()
	p := a.start(userID, 5000, phoneOK)
	h, body := a.fake.SignedWebhook("", a.settle(p.Reference, ""))

	r := a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", h, body)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.JSONEq(t, `{"received":true}`, string(r.raw))
	assert.EqualValues(t, 5000, a.balance(walletID))

	r = a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", h, body)
	require.Equal(t, http.StatusOK, r.status)
	assert.JSONEq(t, `{"received":true,"duplicate":true}`, string(r.raw))

	ping, pbody := a.fake.SignedWebhook("ping", nexpay.Transaction{})
	r = a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", ping, pbody)
	assert.Equal(t, http.StatusOK, r.status)
	assert.JSONEq(t, `{"received":true}`, string(r.raw))

	bad := h.Clone()
	bad.Set("X-NexPay-Signature", a.fake.SignWebhookBody("1", body))
	r = a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", bad, body)
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "unauthorized", r.code())
	stale := h.Clone()
	stale.Set("X-NexPay-Timestamp", "1")
	r2 := a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", stale, body)
	assert.Equal(t, http.StatusUnauthorized, r2.status)
	assert.Equal(t, r.body["error"].(map[string]any)["message"], r2.body["error"].(map[string]any)["message"],
		"a 401 never says why")

	mism := h.Clone()
	mism.Set("X-NexPay-Event-Id", "other")
	r = a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", mism, body)
	assert.Equal(t, http.StatusBadRequest, r.status)

	big := bytes.Repeat([]byte(" "), 64<<10+1)
	r = a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", h, big)
	assert.Equal(t, http.StatusRequestEntityTooLarge, r.status)

	r = a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay", h, body)
	assert.Equal(t, http.StatusNotFound, r.status, "no IntouchPay provider yet")
}

func TestWebhookHTTP_NeverLogsBodiesSignaturesOrPhones(t *testing.T) {
	a := newAPI(t)
	userID, _ := a.customer()
	p := a.start(userID, 5000, phoneOK)
	tx := a.settle(p.Reference, "")
	h, body := a.signed("evt-log-1", map[string]any{"id": "evt-log-1", "type": "payment.succeeded",
		"data": map[string]any{"id": tx.ID, "type": "collection", "reference": tx.Reference, "status": "SUCCESSFUL",
			"amount": 5000, "phone": "250780000001", "secret_marker": "BODY-MARKER-XYZ"}})
	r := a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", h, body)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	bad := h.Clone()
	bad.Set("X-NexPay-Signature", a.fake.SignWebhookBody("1", body))
	a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", bad, body)

	all := a.logs.String() + a.srvLogs.String()
	assert.NotContains(t, all, "BODY-MARKER-XYZ")
	assert.NotContains(t, all, "780000001")
	assert.NotContains(t, all, h.Get("X-NexPay-Signature"))
	assert.Contains(t, a.logs.String(), "evt-log-1", "the opaque event id is logged")
	var payload string
	require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT payload::text FROM payment_webhooks`).Scan(&payload))
	assert.NotContains(t, payload, "780000001", "the stored payload is reduced to what we use")
	assert.NotContains(t, payload, "BODY-MARKER-XYZ")
}

func TestPaymentsUnavailable503(t *testing.T) {
	quiet := zerolog.Nop()
	app := server.New(server.Deps{Cfg: config.Config{Env: "development"}, Logger: &quiet}, payments.MountUnavailable())
	for _, rt := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/payments/topups"},
		{http.MethodGet, "/api/v1/payments/" + uuid.NewString()},
		{http.MethodPost, "/api/v1/webhooks/nexpay"},
	} {
		res, err := app.Test(httptest.NewRequest(rt.method, rt.path, nil))
		require.NoError(t, err)
		b, _ := io.ReadAll(res.Body)
		assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode, rt.path)
		assert.Contains(t, string(b), "payments_unavailable")
	}
}

func TestConfigHTTP_PublicMinTopup(t *testing.T) {
	a := newAPI(t, withMinTopup(7000))
	r := a.do(http.MethodGet, "/api/v1/config", "", "", nil) // no token: public
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.EqualValues(t, 7000, r.data()["min_topup_rwf"], "the payments service's own minimum")
	assert.Equal(t, "RWF", r.data()["currency"])
	assert.Equal(t, "public, max-age=300", r.header.Get("Cache-Control"))
	assert.Equal(t, map[string]any{"password": true, "otp": true, "email": false, "passkey": false}, r.data()["auth"], "an SMS sender is configured")
	assert.Len(t, r.data(), 3, "nothing else is exposed")
}

// R107(3): without an SMS sender /config says one-time codes are off, so the
// web offers password sign-in only.
func TestConfigHTTP_AuthModesWithoutSMS(t *testing.T) {
	a := newAPI(t)
	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123456789"}
	quiet := zerolog.Nop()
	ids, err := identity.NewService(identity.Options{Cfg: cfg, Pool: a.pool, Redis: a.rdb, Logger: &quiet, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	a.app = server.New(server.Deps{Cfg: cfg, Pool: a.pool, Redis: a.rdb, Logger: &quiet},
		identity.Mount(ids), payments.Mount(a.svc))
	r := a.do(http.MethodGet, "/api/v1/config", "", "", nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, map[string]any{"password": true, "otp": false, "email": false, "passkey": false}, r.data()["auth"])
	r = a.do(http.MethodPost, "/api/v1/auth/otp/request", "", "", map[string]string{"phone": phoneMTN})
	assert.Equal(t, http.StatusServiceUnavailable, r.status)
	assert.Equal(t, "otp_unavailable", r.code())
}

func TestConfigHTTP_UnavailablePaymentsStillAnswer(t *testing.T) {
	quiet := zerolog.Nop()
	app := server.New(server.Deps{Cfg: config.Config{Env: "development", MinTopupRWF: 5000}, Logger: &quiet},
		payments.MountUnavailable())
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/config", nil))
	require.NoError(t, err)
	b, _ := io.ReadAll(res.Body)
	assert.Equal(t, http.StatusOK, res.StatusCode, "%s", b)
	assert.JSONEq(t, `{"data":{"min_topup_rwf":5000,"currency":"RWF","auth":{"password":false,"otp":false,"email":false,"passkey":false}}}`, string(b),
		"no identity service mounted: no sign-in method")
}

func TestTopupHTTP_AmountTooLowCarriesMinimum(t *testing.T) {
	a := newAPI(t, withMinTopup(7000))
	tok, _ := a.signIn(randomPhone())
	r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k1", topupBody(100, phoneMTN))
	require.Equal(t, 422, r.status, "%s", r.raw)
	e := r.body["error"].(map[string]any)
	assert.Equal(t, "amount_too_low", e["code"])
	assert.Equal(t, "The minimum top-up is 7000 RWF.", e["message"], "message unchanged")
	assert.EqualValues(t, 7000, e["min_topup_rwf"])
	assert.NotEmpty(t, e["request_id"])
}
