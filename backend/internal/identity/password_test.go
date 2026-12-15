package identity_test

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/identity"
)

// Obvious fakes: not real numbers, not real passwords.
const (
	pwPhone   = "0780000001"
	pwE164    = "+250780000001"
	pwGood    = "correct horse battery"
	pwOther   = "staple battery horse"
	pwChanged = "purple elephant ladder"
)

func (h *harness) register(phone, password string, opts ...reqOpt) reply {
	h.t.Helper()
	return h.do(http.MethodPost, "/api/v1/auth/register", map[string]string{"phone": phone, "password": password}, opts...)
}

func (h *harness) login(phone, password string) reply {
	h.t.Helper()
	return h.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"phone": phone, "password": password})
}

func (h *harness) changePassword(tok string, body map[string]any) reply {
	h.t.Helper()
	return h.do(http.MethodPost, "/api/v1/auth/password", body, withBearer(tok))
}

// advance moves the injected clock and the Redis limiter windows together.
func (h *harness) advance(d time.Duration) {
	h.clk.Advance(d)
	h.mr.FastForward(d)
}

func accessToken(t *testing.T, r reply) string {
	t.Helper()
	tok, _ := r.data()["access_token"].(string)
	require.NotEmpty(t, tok, "%s", r.raw)
	return tok
}

func userOf(r reply) map[string]any {
	u, _ := r.data()["user"].(map[string]any)
	return u
}

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRegisterThenLogin(t *testing.T) {
	h := newHarness(t, devCfg())

	r := h.do(http.MethodPost, "/api/v1/auth/register",
		map[string]string{"phone": pwPhone, "password": pwGood, "full_name": "  Test Customer  "})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	u := userOf(r)
	assert.Equal(t, pwE164, u["phone"])
	assert.Equal(t, "customer", u["role"])
	assert.Equal(t, "Test Customer", u["full_name"])
	assert.Equal(t, false, u["phone_verified"], "a password account starts unverified")
	assert.Equal(t, false, u["must_change_password"])
	assert.Equal(t, true, u["has_password"])
	assert.NotContains(t, string(r.raw), pwGood)

	// The same session shape and cookie as /auth/otp/verify.
	c := r.cookie("ebc_rt")
	require.NotNil(t, c)
	assert.True(t, c.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, c.SameSite)
	assert.Equal(t, "/api/v1/auth", c.Path)
	assert.Equal(t, 30*24*60*60, c.MaxAge)
	assert.NotContains(t, string(r.raw), c.Value)
	assert.EqualValues(t, 900, r.data()["expires_in"])
	assert.Equal(t, "Bearer", r.data()["token_type"])

	// A wallet and a profile exist, like after a first OTP sign-in.
	id := h.userIDByPhone(pwE164)
	var wallets, profiles int
	require.NoError(t, h.pool.QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM wallets WHERE user_id = $1), (SELECT count(*) FROM customer_profiles WHERE user_id = $1)`, id).
		Scan(&wallets, &profiles))
	assert.Equal(t, 1, wallets)
	assert.Equal(t, 1, profiles)

	// Sign in, in another written form of the same number.
	r = h.login("+250 780 000 001", pwGood)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	tok := accessToken(t, r)
	assert.Equal(t, false, userOf(r)["phone_verified"])
	rt := r.cookie("ebc_rt")
	require.NotNil(t, rt)
	assert.True(t, rt.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, rt.SameSite)

	me := h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(tok))
	require.Equal(t, http.StatusOK, me.status)
	assert.Equal(t, false, me.data()["phone_verified"])
	assert.Equal(t, false, me.data()["must_change_password"])

	// Refresh demands the CSRF header, exactly as after OTP sign-in.
	r = h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(rt))
	assert.Equal(t, "csrf_required", r.errCode())
	r = h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(rt), withCSRF())
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	// Audit: one register row and one login row, never the password.
	var n int
	require.NoError(t, h.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE action = 'auth.register' AND actor_id = $1`, id).Scan(&n))
	assert.Equal(t, 1, n)
	require.NoError(t, h.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE action = 'auth.login' AND actor_id = $1`, id).Scan(&n))
	assert.Equal(t, 1, n)
}

func TestRegister_BadInput(t *testing.T) {
	cfg := devCfg()
	cfg.AuthRegisterPerIP, cfg.AuthRegisterPerPhone = 100, 100 // the limits have their own test
	h := newHarness(t, cfg)
	r := h.register("12345", pwGood)
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "invalid_phone", r.errCode())

	r = h.register(pwPhone, "short")
	assert.Equal(t, http.StatusUnprocessableEntity, r.status)
	assert.Equal(t, "password_too_short", r.errCode())

	long := strings.Repeat("é", 40) // 40 characters, 80 bytes
	r = h.register(pwPhone, long)
	assert.Equal(t, http.StatusUnprocessableEntity, r.status)
	assert.Equal(t, "password_too_long", r.errCode())
	assert.NotContains(t, string(r.raw), long)

	r = h.register(pwPhone, pwPhone)
	assert.Equal(t, "password_is_phone", r.errCode())
	r = h.register(pwPhone, "Password123")
	assert.Equal(t, "password_too_common", r.errCode())

	r = h.do(http.MethodPost, "/api/v1/auth/register", map[string]string{
		"phone": pwPhone, "password": pwGood, "full_name": strings.Repeat("x", 121)})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status)
	assert.Equal(t, "invalid_full_name", r.errCode())

	r = h.do(http.MethodPost, "/api/v1/auth/register", nil)
	assert.Equal(t, http.StatusBadRequest, r.status)

	var n int
	require.NoError(t, h.pool.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE phone = $1`, pwE164).Scan(&n))
	assert.Zero(t, n, "nothing refused created an account")
}

func TestRegister_DuplicatePhoneNeverTakesOver(t *testing.T) {
	h := newHarness(t, devCfg())
	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)
	id := h.userIDByPhone(pwE164)

	r := h.register("0780 000 001", pwOther)
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "phone_taken", r.errCode())
	assert.Nil(t, r.cookie("ebc_rt"))
	assert.Equal(t, id, h.userIDByPhone(pwE164), "same owner")

	assert.Equal(t, http.StatusOK, h.login(pwPhone, pwGood).status, "the original password still works")
	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwOther).errCode())

	// An OTP-created account (verified, no password) cannot be claimed by
	// registering either.
	h.loginCustomer("0780000002")
	r = h.register("0780000002", pwOther)
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "phone_taken", r.errCode())
	var hash *string
	require.NoError(t, h.pool.QueryRow(context.Background(),
		`SELECT password_hash FROM users WHERE phone = '+250780000002'`).Scan(&hash))
	assert.Nil(t, hash)

	// A staff number is taken too, and keeps its role.
	staff := h.addStaff("ops@example.test", "staff password here", "operations_manager", bcrypt.MinCost)
	_, err := h.pool.Exec(context.Background(), `UPDATE users SET phone = '+250780000003' WHERE id = $1`, staff)
	require.NoError(t, err)
	r = h.register("0780000003", pwOther)
	assert.Equal(t, "phone_taken", r.errCode())
	var role string
	require.NoError(t, h.pool.QueryRow(context.Background(), `SELECT role FROM users WHERE id = $1`, staff).Scan(&role))
	assert.Equal(t, "operations_manager", role)
}

// TestLogin_SameAnswerForEveryFailure: wrong password, unknown phone, a
// locked account, a suspended account, a staff number and an OTP account
// without a password all get the same status and body.
func TestLogin_SameAnswerForEveryFailure(t *testing.T) {
	h := newHarness(t, devCfg())
	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)

	wrong := h.login(pwPhone, pwOther)
	assert.Equal(t, http.StatusUnauthorized, wrong.status)
	assert.Equal(t, "invalid_credentials", wrong.errCode())
	assert.Nil(t, wrong.cookie("ebc_rt"))
	want := stripRequestID(wrong)

	unknown := h.login("0780000009", pwGood)
	assert.Equal(t, wrong.status, unknown.status)
	assert.Equal(t, want, stripRequestID(unknown))

	require.Equal(t, http.StatusOK, h.register("0780000004", pwGood).status)
	h.suspend(h.userIDByPhone("+250780000004"))
	suspended := h.login("0780000004", pwGood)
	assert.Equal(t, wrong.status, suspended.status)
	assert.Equal(t, want, stripRequestID(suspended), "even with the right password")

	staff := h.addStaff("agent@example.test", pwGood, "support_agent", bcrypt.MinCost)
	_, err := h.pool.Exec(context.Background(), `UPDATE users SET phone = '+250780000005' WHERE id = $1`, staff)
	require.NoError(t, err)
	staffLogin := h.login("0780000005", pwGood)
	assert.Equal(t, wrong.status, staffLogin.status)
	assert.Equal(t, want, stripRequestID(staffLogin), "staff never sign in here")

	h.loginCustomer("0780000006") // OTP account, no password
	noPassword := h.login("0780000006", pwGood)
	assert.Equal(t, want, stripRequestID(noPassword))

	require.Equal(t, http.StatusOK, h.register("0780000007", pwGood).status)
	for range identity.PasswordLockAfter {
		h.login("0780000007", pwOther)
	}
	locked := h.login("0780000007", pwGood)
	assert.Equal(t, wrong.status, locked.status)
	assert.Equal(t, want, stripRequestID(locked), "locked, even with the right password")
}

func TestLogin_LockoutIsProgressiveAndExpires(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)
	id := h.userIDByPhone(pwE164)
	lockouts := func() int {
		var n int
		require.NoError(t, h.pool.QueryRow(ctx,
			`SELECT count(*) FROM audit_logs WHERE action = 'auth.login_locked' AND target = 'user:' || $1::text`, id).Scan(&n))
		return n
	}

	for range identity.PasswordLockAfter - 1 {
		assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwOther).errCode())
	}
	assert.Zero(t, lockouts(), "single failures are not audited one by one")
	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwOther).errCode())
	assert.Equal(t, 1, lockouts(), "the lockout is")

	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwGood).errCode(), "locked")
	h.advance(identity.PasswordLockFor - time.Second)
	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwGood).errCode(), "still locked")
	h.advance(time.Second)

	// After the lock, the next 5 failures lock for twice as long.
	for range identity.PasswordLockAfter {
		h.login(pwPhone, pwOther)
	}
	assert.Equal(t, 2, lockouts())
	h.advance(identity.PasswordLockFor)
	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwGood).errCode(), "the second lock is longer")
	h.advance(identity.PasswordLockFor)
	r := h.login(pwPhone, pwGood)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	// Success resets the counter: one more failure does not lock.
	var failed int
	var until *time.Time
	require.NoError(t, h.pool.QueryRow(ctx,
		`SELECT password_failed_attempts, password_locked_until FROM users WHERE id = $1`, id).Scan(&failed, &until))
	assert.Zero(t, failed)
	assert.Nil(t, until)

	var detail string
	require.NoError(t, h.pool.QueryRow(ctx,
		`SELECT detail::text FROM audit_logs WHERE action = 'auth.login_locked' AND target = 'user:' || $1::text ORDER BY id LIMIT 1`, id).Scan(&detail))
	assert.Contains(t, detail, `"failed_attempts": 5`)
	assert.NotContains(t, detail, pwOther)
}

func TestLogin_RateLimitedPerPhoneAndPerIP(t *testing.T) {
	cfg := devCfg()
	cfg.AuthLoginPerPhone = 3
	cfg.AuthLoginPerIP = 5
	h := newHarness(t, cfg)

	for range 3 {
		assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwOther).errCode())
	}
	r := h.login(pwPhone, pwOther)
	assert.Equal(t, http.StatusTooManyRequests, r.status)
	assert.Equal(t, "rate_limited", r.errCode())
	assert.NotEmpty(t, r.header.Get("Retry-After"))

	// Another phone from the same address: the IP limit (5) is next.
	assert.Equal(t, "invalid_credentials", h.login("0780000008", pwOther).errCode())
	r = h.login("0780000009", pwOther)
	assert.Equal(t, http.StatusTooManyRequests, r.status, "per IP")

	// The windows pass.
	h.advance(15 * time.Minute)
	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwOther).errCode())
}

func TestRegister_RateLimitedPerPhoneAndPerIP(t *testing.T) {
	cfg := devCfg()
	cfg.AuthRegisterPerPhone = 2
	cfg.AuthRegisterPerIP = 3
	h := newHarness(t, cfg)

	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)
	assert.Equal(t, "phone_taken", h.register(pwPhone, pwGood).errCode())
	r := h.register(pwPhone, pwGood)
	assert.Equal(t, http.StatusTooManyRequests, r.status, "per phone")
	assert.Equal(t, "rate_limited", r.errCode())

	r = h.register("0780000010", pwGood)
	assert.Equal(t, http.StatusTooManyRequests, r.status, "per IP: the fourth request from this address")

	h.advance(time.Hour)
	assert.Equal(t, http.StatusOK, h.register("0780000010", pwGood).status)
}

func TestPassword_HashIsBcrypt12AndPlaintextNeverStoredOrLogged(t *testing.T) {
	logs := &syncBuffer{}
	logger := zerolog.New(logs).Level(zerolog.DebugLevel)
	h := newHarness(t, devCfg(), func(o *identity.Options) {
		o.BcryptCost = 0 // the production default
		o.Logger = &logger
	})
	ctx := context.Background()

	r := h.register(pwPhone, pwGood)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	h.login(pwPhone, pwOther)
	r = h.login(pwPhone, pwGood)
	require.Equal(t, http.StatusOK, r.status)
	tok := accessToken(t, r)
	r = h.changePassword(tok, map[string]any{"current_password": pwOther, "new_password": pwChanged})
	assert.Equal(t, "invalid_current_password", r.errCode())
	r = h.changePassword(tok, map[string]any{"current_password": pwGood, "new_password": pwChanged})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	h.register(pwPhone, strings.Repeat("é", 40))

	var hash, row string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT password_hash, row_to_json(u)::text FROM users u WHERE phone = $1`, pwE164).
		Scan(&hash, &row))
	cost, err := bcrypt.Cost([]byte(hash))
	require.NoError(t, err, "a bcrypt hash")
	assert.GreaterOrEqual(t, cost, 12)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte(pwChanged)))

	var audits string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT coalesce(string_agg(detail::text, ' '), '') FROM audit_logs`).Scan(&audits))
	for _, pw := range []string{pwGood, pwOther, pwChanged} {
		assert.NotContains(t, row, pw)
		assert.NotContains(t, audits, pw)
		assert.NotContains(t, logs.String(), pw)
	}
	assert.NotEmpty(t, logs.String(), "the logger did capture the requests")

	// Every failure pays for a bcrypt comparison at cost 12, so none answers
	// measurably faster than a wrong password.
	timed := func(phone, pw string) time.Duration {
		began := time.Now()
		r := h.login(phone, pw)
		require.Equal(t, "invalid_credentials", r.errCode())
		return time.Since(began)
	}
	assert.Greater(t, timed("0780000020", pwGood), 20*time.Millisecond, "unknown phone")
	require.Equal(t, http.StatusOK, h.register("0780000021", pwGood).status)
	h.suspend(h.userIDByPhone("+250780000021"))
	assert.Greater(t, timed("0780000021", pwGood), 20*time.Millisecond, "suspended")
	_, err = h.pool.Exec(ctx, `UPDATE users SET password_locked_until = $2 WHERE phone = $1`, pwE164, h.clk.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Greater(t, timed(pwPhone, pwChanged), 20*time.Millisecond, "locked")
}

func TestOTPVerify_MarksPhoneVerified(t *testing.T) {
	h := newHarness(t, devCfg())
	r := h.loginCustomer(pwPhone)
	assert.Equal(t, true, userOf(r)["phone_verified"])
	assert.Equal(t, false, userOf(r)["has_password"])
	var at *time.Time
	require.NoError(t, h.pool.QueryRow(context.Background(),
		`SELECT phone_verified_at FROM users WHERE phone = $1`, pwE164).Scan(&at))
	require.NotNil(t, at)
	assert.True(t, at.Equal(start), "at the injected clock's time")
}

// TestOTPVerify_ClaimsAnUnverifiedPasswordAccount: a one-time code proves
// control of the number, a password set on an unverified account does not.
// The code's holder gets the account; the password, the PIN and every
// session started with them are dropped.
func TestOTPVerify_ClaimsAnUnverifiedPasswordAccount(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	reg := h.register(pwPhone, pwGood)
	require.Equal(t, http.StatusOK, reg.status)
	id := h.userIDByPhone(pwE164)
	_, err := h.pool.Exec(ctx, `UPDATE customer_profiles SET pin_hash = 'x' WHERE user_id = $1`, id)
	require.NoError(t, err)

	r := h.loginCustomer(pwPhone)
	assert.Equal(t, true, userOf(r)["phone_verified"])
	assert.Equal(t, false, userOf(r)["has_password"])
	assert.Equal(t, id.String(), userOf(r)["id"])

	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwGood).errCode(), "the unproven password is gone")
	rr := h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(reg.cookie("ebc_rt")), withCSRF())
	assert.Equal(t, http.StatusUnauthorized, rr.status, "the registrant's session is revoked")
	var pin *string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT pin_hash FROM customer_profiles WHERE user_id = $1`, id).Scan(&pin))
	assert.Nil(t, pin, "the PIN set by the registrant is cleared")

	// A verified account keeps its password on a later OTP sign-in.
	tok := accessToken(t, r)
	require.Equal(t, http.StatusOK, h.changePassword(tok, map[string]any{"new_password": pwChanged}).status)
	h.clk.Advance(time.Minute)
	h.loginCustomer(pwPhone)
	assert.Equal(t, http.StatusOK, h.login(pwPhone, pwChanged).status)
}

func TestOTPUnavailableWithoutSender(t *testing.T) {
	h := newHarness(t, devCfg(), func(o *identity.Options) { o.Sender = nil })
	assert.False(t, h.svc.OTPAvailable())
	r := h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": pwPhone})
	assert.Equal(t, http.StatusServiceUnavailable, r.status)
	assert.Equal(t, "otp_unavailable", r.errCode())
	r = h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": pwPhone, "code": "123456"})
	assert.Equal(t, http.StatusServiceUnavailable, r.status)
	assert.Equal(t, "otp_unavailable", r.errCode())
	r = h.do(http.MethodGet, "/api/v1/test/authmodes", nil)
	assert.Equal(t, map[string]any{"password": true, "otp": false}, r.data())

	// Passwords still work.
	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)

	// The development LogSender counts only with the dev echo on.
	quiet := zerolog.Nop()
	h = newHarness(t, devCfg(), func(o *identity.Options) { o.Sender = identity.LogSender{Logger: quiet} })
	assert.False(t, h.svc.OTPAvailable())
	cfg := devCfg()
	cfg.OTPDevEcho = true
	h = newHarness(t, cfg, func(o *identity.Options) { o.Sender = identity.LogSender{Logger: quiet} })
	assert.True(t, h.svc.OTPAvailable())
	r = h.do(http.MethodGet, "/api/v1/test/authmodes", nil)
	assert.Equal(t, map[string]any{"password": true, "otp": true}, r.data())

	// A real sender.
	h = newHarness(t, devCfg())
	assert.True(t, h.svc.OTPAvailable())
}

func TestMustChangePassword_GatesEverythingButThePasswordChange(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)
	_, err := h.pool.Exec(ctx, `UPDATE users SET must_change_password = true WHERE phone = $1`, pwE164)
	require.NoError(t, err)

	r := h.login(pwPhone, pwGood)
	require.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, true, userOf(r)["must_change_password"])
	tok, rt := accessToken(t, r), r.cookie("ebc_rt")

	r = h.do(http.MethodGet, "/api/v1/test/mine", nil, withBearer(tok))
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "password_change_required", r.errCode())

	r = h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(tok))
	require.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, true, r.data()["must_change_password"])
	r = h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(rt), withCSRF())
	require.Equal(t, http.StatusOK, r.status, "refresh is allowed")
	tok = accessToken(t, r)

	// The same password again does not satisfy a forced change.
	r = h.changePassword(tok, map[string]any{"current_password": pwGood, "new_password": pwGood})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status)
	assert.Equal(t, "password_unchanged", r.errCode())

	r = h.changePassword(tok, map[string]any{"current_password": pwGood, "new_password": pwChanged})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, false, userOf(r)["must_change_password"])
	r = h.do(http.MethodGet, "/api/v1/test/mine", nil, withBearer(accessToken(t, r)))
	assert.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	r = h.do(http.MethodGet, "/api/v1/test/mine", nil, withBearer(tok))
	assert.Equal(t, http.StatusOK, r.status, "the flag is read per request, not from the token")

	r = h.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(rt), withCSRF())
	assert.Equal(t, http.StatusOK, r.status)
}

func TestChangePassword(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()

	// An OTP account sets its first password without a current one.
	first := h.loginCustomer(pwPhone)
	tok := accessToken(t, first)
	second := h.loginCustomer(pwPhone) // another device: another refresh family
	r := h.changePassword(tok, map[string]any{"new_password": "short"})
	assert.Equal(t, "password_too_short", r.errCode())
	r = h.changePassword(tok, map[string]any{"new_password": pwGood})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, true, userOf(r)["has_password"])
	newRT := r.cookie("ebc_rt")
	require.NotNil(t, newRT)
	tok = accessToken(t, r)

	for _, old := range []reply{first, second} {
		rr := h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(old.cookie("ebc_rt")), withCSRF())
		assert.Equal(t, http.StatusUnauthorized, rr.status, "other refresh families are revoked")
	}
	rr := h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(newRT), withCSRF())
	require.Equal(t, http.StatusOK, rr.status, "the new session lives")
	assert.Equal(t, http.StatusOK, h.login(pwPhone, pwGood).status)

	// Now the current password is required, and must be right.
	r = h.changePassword(tok, map[string]any{"new_password": pwChanged})
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "current_password_required", r.errCode())
	r = h.changePassword(tok, map[string]any{"current_password": pwOther, "new_password": pwChanged})
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "invalid_current_password", r.errCode())
	r = h.changePassword(tok, map[string]any{"current_password": pwGood, "new_password": pwChanged})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwGood).errCode())
	assert.Equal(t, http.StatusOK, h.login(pwPhone, pwChanged).status)

	var n int
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'auth.password_change'`).Scan(&n))
	assert.Equal(t, 2, n)

	r = h.changePassword("garbage", map[string]any{"new_password": pwChanged})
	assert.Equal(t, http.StatusUnauthorized, r.status)
}

func TestChangePassword_WrongCurrentCountsTowardsTheLock(t *testing.T) {
	h := newHarness(t, devCfg())
	r := h.register(pwPhone, pwGood)
	tok := accessToken(t, r)
	for range identity.PasswordLockAfter {
		assert.Equal(t, "invalid_current_password",
			h.changePassword(tok, map[string]any{"current_password": pwOther, "new_password": pwChanged}).errCode())
	}
	r = h.changePassword(tok, map[string]any{"current_password": pwGood, "new_password": pwChanged})
	assert.Equal(t, "invalid_current_password", r.errCode(), "locked: a stolen access token cannot guess on")
	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwGood).errCode())
}

func TestStaffCannotUseCustomerPasswordRoutes(t *testing.T) {
	h := newHarness(t, devCfg())
	require.NoError(t, h.svc.EnsureOpsAdmin(context.Background(), "ops@example.test", pwGood))
	pair, err := h.svc.StaffLogin(context.Background(), "ops@example.test", pwGood)
	require.NoError(t, err)

	r := h.changePassword(pair.AccessToken, map[string]any{"current_password": pwGood, "new_password": pwChanged})
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "forbidden", r.errCode())
	_, err = h.svc.StaffLogin(context.Background(), "ops@example.test", pwGood)
	assert.NoError(t, err, "unchanged")

	// Registering never yields a staff role, and a customer password never
	// opens the staff login.
	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)
	var role string
	require.NoError(t, h.pool.QueryRow(context.Background(), `SELECT role FROM users WHERE phone = $1`, pwE164).Scan(&role))
	assert.Equal(t, "customer", role)
	_, err = h.svc.StaffLogin(context.Background(), pwE164, pwGood)
	assert.Equal(t, "invalid_credentials", apiCode(err))
}
