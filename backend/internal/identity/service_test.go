package identity_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/phone"
)

func normalized(t *testing.T, raw string) string {
	t.Helper()
	e, err := phone.Normalize(raw)
	require.NoError(t, err)
	return e
}

func TestRequestOTP_RateLimited(t *testing.T) {
	h := newHarness(t, devCfg())
	body := map[string]string{"phone": "0788123456"}

	for i := 0; i < 5; i++ {
		r := h.do(http.MethodPost, "/api/v1/auth/otp/request", body)
		require.Equal(t, http.StatusOK, r.status, "request %d: %s", i+1, r.raw)
	}
	r := h.do(http.MethodPost, "/api/v1/auth/otp/request", body)
	assert.Equal(t, http.StatusTooManyRequests, r.status)
	assert.Equal(t, "rate_limited", r.errCode())
	assert.NotEmpty(t, r.header.Get("Retry-After"))
	assert.Equal(t, 5, h.sender.count(), "the refused request sends no SMS")

	// Variants of the same number share the limit.
	r = h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": "+250 788 123 456"})
	assert.Equal(t, http.StatusTooManyRequests, r.status)

	// Another phone is not affected.
	r = h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": "0788000111"})
	assert.Equal(t, http.StatusOK, r.status)

	// Keys are namespaced and never contain the phone number.
	for _, k := range h.mr.Keys() {
		assert.True(t, strings.HasPrefix(k, "ebc:"), k)
		assert.NotContains(t, k, "788123456", k)
	}

	// The window is one hour.
	h.mr.FastForward(time.Hour + time.Second)
	r = h.do(http.MethodPost, "/api/v1/auth/otp/request", body)
	assert.Equal(t, http.StatusOK, r.status)
}

func TestRequestOTP_RateLimitedPerIP(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		p := "07880000" + string(rune('0'+i/10)) + string(rune('0'+i%10))
		require.NoError(t, h.svc.RequestOTP(ctx, p, "198.51.100.7"), "request %d", i+1)
	}
	err := h.svc.RequestOTP(ctx, "0788999999", "198.51.100.7")
	assert.Equal(t, "rate_limited", apiCode(err))
	assert.NoError(t, h.svc.RequestOTP(ctx, "0788999999", "198.51.100.8"), "another IP is not affected")
}

func TestRequestOTP_InvalidPhone(t *testing.T) {
	h := newHarness(t, devCfg())
	err := h.svc.RequestOTP(context.Background(), "12345", "192.0.2.1")
	assert.Equal(t, "invalid_phone", apiCode(err))
	assert.Equal(t, 0, h.sender.count())
}

func TestRequestOTP_StoresOnlyAHashAndNewRequestInvalidatesPrevious(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	const p = "+250788123456"

	require.NoError(t, h.svc.RequestOTP(ctx, p, "192.0.2.1"))
	first := h.sender.lastCode(t, p)
	var hash string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT code_hash FROM otp_codes WHERE phone = $1`, p).Scan(&hash))
	assert.NotContains(t, hash, first, "the code is never stored in clear")

	h.clk.Advance(time.Second)
	require.NoError(t, h.svc.RequestOTP(ctx, p, "192.0.2.1"))
	second := h.sender.lastCode(t, p)
	if first != second {
		_, err := h.svc.VerifyOTP(ctx, p, first)
		assert.Error(t, err, "the previous code no longer works")
	}
	_, err := h.svc.VerifyOTP(ctx, p, second)
	assert.NoError(t, err)
}

func TestVerifyOTP_LocksAfter5WrongCodes(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	const p = "+250788123456"
	require.NoError(t, h.svc.RequestOTP(ctx, p, "192.0.2.1"))
	code := h.sender.lastCode(t, p)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}

	for i := 1; i <= 4; i++ {
		_, err := h.svc.VerifyOTP(ctx, p, wrong)
		assert.Equal(t, "otp_invalid", apiCode(err), "attempt %d", i)
	}
	_, err := h.svc.VerifyOTP(ctx, p, wrong)
	assert.Equal(t, "otp_locked", apiCode(err), "the fifth wrong code burns it")

	_, err = h.svc.VerifyOTP(ctx, p, code)
	assert.Equal(t, "otp_locked", apiCode(err), "the right code no longer works once burned")

	// Over HTTP the locked code answers 423.
	r := h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": p, "code": code})
	assert.Equal(t, http.StatusLocked, r.status)
	assert.Equal(t, "otp_locked", r.errCode())

	// A fresh request starts over.
	require.NoError(t, h.svc.RequestOTP(ctx, p, "192.0.2.1"))
	_, err = h.svc.VerifyOTP(ctx, p, h.sender.lastCode(t, p))
	assert.NoError(t, err)
}

func TestVerifyOTP_ExpiresAfter5Minutes(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	const p = "+250788123456"
	require.NoError(t, h.svc.RequestOTP(ctx, p, "192.0.2.1"))
	h.clk.Advance(5*time.Minute + time.Second)
	_, err := h.svc.VerifyOTP(ctx, p, h.sender.lastCode(t, p))
	assert.Equal(t, "otp_expired", apiCode(err))
}

func TestVerifyOTP_CodeIsSingleUse(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	const p = "+250788123456"
	require.NoError(t, h.svc.RequestOTP(ctx, p, "192.0.2.1"))
	code := h.sender.lastCode(t, p)
	_, err := h.svc.VerifyOTP(ctx, p, code)
	require.NoError(t, err)
	_, err = h.svc.VerifyOTP(ctx, p, code)
	assert.Equal(t, "otp_invalid", apiCode(err))
}

func TestVerifyOTP_CreatesCustomerAndWallet(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()

	pair := h.verifyViaService("0788123456")
	assert.NotEmpty(t, pair.AccessToken)
	assert.NotEmpty(t, pair.RefreshToken)
	assert.Equal(t, 900, pair.ExpiresIn)

	var (
		id       uuid.UUID
		role     string
		balance  int64
		profiles int
	)
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT id, role FROM users WHERE phone = '+250788123456'`).Scan(&id, &role))
	assert.Equal(t, "customer", role)
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM customer_profiles WHERE user_id = $1`, id).Scan(&profiles))
	assert.Equal(t, 1, profiles)
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT balance FROM wallets WHERE user_id = $1`, id).Scan(&balance))
	assert.Equal(t, int64(0), balance)

	// Signing in again reuses the same customer, profile and wallet.
	h.clk.Advance(time.Minute)
	h.verifyViaService("+250 788 123 456")
	var users, wallets int
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users))
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM wallets`).Scan(&wallets))
	assert.Equal(t, 1, users)
	assert.Equal(t, 1, wallets)
}

func TestRefresh_RotatesAndDetectsReuse(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	first := h.verifyViaService("0788123456")

	h.clk.Advance(time.Minute)
	second, err := h.svc.Refresh(ctx, first.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, first.RefreshToken, second.RefreshToken, "rotated")
	assert.NotEmpty(t, second.AccessToken)

	h.clk.Advance(time.Minute)
	third, err := h.svc.Refresh(ctx, second.RefreshToken)
	require.NoError(t, err)

	// Presenting an already-rotated token is treated as theft.
	_, err = h.svc.Refresh(ctx, first.RefreshToken)
	assert.Equal(t, "refresh_reuse_detected", apiCode(err))

	// ... and revokes the whole family, including the newest token.
	_, err = h.svc.Refresh(ctx, third.RefreshToken)
	assert.Equal(t, "refresh_invalid", apiCode(err))

	var live int
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE revoked_at IS NULL`).Scan(&live))
	assert.Equal(t, 0, live)

	// Tokens are stored only as SHA-256.
	var n int
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE encode(token_hash, 'escape') LIKE '%' || $1 || '%'`, third.RefreshToken[:10]).Scan(&n))
	assert.Equal(t, 0, n)

	// A separate login (another family) is unaffected.
	other := h.verifyViaService("0788123456")
	_, err = h.svc.Refresh(ctx, other.RefreshToken)
	assert.NoError(t, err)
}

func TestRefresh_ExpiresAfter30Days(t *testing.T) {
	h := newHarness(t, devCfg())
	pair := h.verifyViaService("0788123456")
	h.clk.Advance(30*24*time.Hour + time.Second)
	_, err := h.svc.Refresh(context.Background(), pair.RefreshToken)
	assert.Equal(t, "refresh_invalid", apiCode(err))

	_, err = h.svc.Refresh(context.Background(), "not-a-token")
	assert.Equal(t, "refresh_invalid", apiCode(err))
}

func TestLogout_RevokesTheFamily(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	pair := h.verifyViaService("0788123456")
	next, err := h.svc.Refresh(ctx, pair.RefreshToken)
	require.NoError(t, err)
	require.NoError(t, h.svc.Logout(ctx, next.RefreshToken))
	_, err = h.svc.Refresh(ctx, next.RefreshToken)
	assert.Equal(t, "refresh_invalid", apiCode(err))
	assert.NoError(t, h.svc.Logout(ctx, "unknown"), "logout is idempotent")
}

func TestStaffLogin_BcryptCost12(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	// This test uses a service with the production default cost (no
	// BcryptCost override); the harness's own service uses MinCost.
	quiet := zerolog.Nop()
	svc, err := identity.NewService(identity.Options{
		Cfg: devCfg(), Pool: h.pool, Redis: h.rdb, Clock: h.clk, Sender: h.sender, Logger: &quiet,
	})
	require.NoError(t, err)
	h.svc = svc

	require.NoError(t, h.svc.EnsureOpsAdmin(ctx, "ops@enebula.test", "correct horse battery"))
	var hash string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE email = 'ops@enebula.test'`).Scan(&hash))
	cost, err := bcrypt.Cost([]byte(hash))
	require.NoError(t, err)
	assert.Equal(t, 12, cost, "the default cost is 12")

	pair, err := h.svc.StaffLogin(ctx, "OPS@enebula.test", "correct horse battery")
	require.NoError(t, err, "email is case-insensitive")
	assert.NotEmpty(t, pair.AccessToken)
	assert.NotEmpty(t, pair.RefreshToken)

	_, wrongPw := h.svc.StaffLogin(ctx, "ops@enebula.test", "wrong")
	began := time.Now()
	_, unknown := h.svc.StaffLogin(ctx, "nobody@enebula.test", "wrong")
	unknownTook := time.Since(began)
	require.Error(t, wrongPw)
	require.Error(t, unknown)
	assert.Equal(t, "invalid_credentials", apiCode(wrongPw))
	assert.Equal(t, wrongPw.Error(), unknown.Error(), "unknown email and wrong password are indistinguishable")
	assert.Greater(t, unknownTook, 20*time.Millisecond, "an unknown email still pays for a bcrypt comparison")

	// A weaker legacy hash is upgraded to cost 12 on a successful login.
	h.addStaff("manager@hotel.test", "hotel-pass-123", "partner_admin", bcrypt.MinCost)
	_, err = h.svc.StaffLogin(ctx, "manager@hotel.test", "hotel-pass-123")
	require.NoError(t, err)
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE email = 'manager@hotel.test'`).Scan(&hash))
	cost, err = bcrypt.Cost([]byte(hash))
	require.NoError(t, err)
	assert.Equal(t, 12, cost)

	// Customers (no password) cannot use staff login.
	h.verifyViaService("0788123456")
	_, err = h.svc.StaffLogin(ctx, "", "")
	assert.Equal(t, "invalid_credentials", apiCode(err))
}

func TestOpsAdminBootstrap(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	const email = "admin@enebula.local"

	// Empty password with no account: nothing is created.
	require.NoError(t, h.svc.EnsureOpsAdmin(ctx, email, ""))
	var n int
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n))
	assert.Equal(t, 0, n)

	// Create.
	require.NoError(t, h.svc.EnsureOpsAdmin(ctx, email, "first-password"))
	var role, hash1 string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT role, password_hash FROM users WHERE email = $1`, email).Scan(&role, &hash1))
	assert.Equal(t, "super_admin", role)
	_, err := h.svc.StaffLogin(ctx, email, "first-password")
	require.NoError(t, err)

	// Same password again: unchanged hash.
	require.NoError(t, h.svc.EnsureOpsAdmin(ctx, email, "first-password"))
	var hash2 string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE email = $1`, email).Scan(&hash2))
	assert.Equal(t, hash1, hash2)

	// Changed password: re-hashed, old one stops working.
	require.NoError(t, h.svc.EnsureOpsAdmin(ctx, email, "second-password"))
	var hash3 string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE email = $1`, email).Scan(&hash3))
	assert.NotEqual(t, hash1, hash3)
	_, err = h.svc.StaffLogin(ctx, email, "first-password")
	assert.Equal(t, "invalid_credentials", apiCode(err))
	_, err = h.svc.StaffLogin(ctx, email, "second-password")
	require.NoError(t, err)

	// Empty password later: does nothing and does not disable the account.
	require.NoError(t, h.svc.EnsureOpsAdmin(ctx, email, ""))
	_, err = h.svc.StaffLogin(ctx, email, "second-password")
	assert.NoError(t, err)

	require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n))
	assert.Equal(t, 1, n)

	// A deliberately demoted ops account is never silently re-promoted.
	_, err = h.pool.Exec(ctx, `UPDATE users SET role = 'support_agent' WHERE email = $1`, email)
	require.NoError(t, err)
	err = h.svc.EnsureOpsAdmin(ctx, email, "third-password")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), email)
	assert.NotContains(t, err.Error(), "support_agent")
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT role, password_hash FROM users WHERE email = $1`, email).Scan(&role, &hash2))
	assert.Equal(t, "support_agent", role)
	assert.Equal(t, hash3, hash2)
}

// TestOpsAdminBootstrap_NeverTakesOverAnotherAccount: an OPS_ADMIN_EMAIL that
// already belongs to a non-admin is refused, and that account is untouched.
func TestOpsAdminBootstrap_NeverTakesOverAnotherAccount(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()

	const partner = "manager@dove.test"
	h.addStaff(partner, "partner-own-password", "partner_admin", bcrypt.MinCost)
	var hashBefore string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE email = $1`, partner).Scan(&hashBefore))

	err := h.svc.EnsureOpsAdmin(ctx, partner, "attacker-chosen")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), partner, "the error never echoes the email")
	assert.NotContains(t, err.Error(), "partner_admin", "or the role")

	var role, hashAfter string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT role, password_hash FROM users WHERE email = $1`, partner).Scan(&role, &hashAfter))
	assert.Equal(t, "partner_admin", role)
	assert.Equal(t, hashBefore, hashAfter)
	_, err = h.svc.StaffLogin(ctx, partner, "partner-own-password")
	assert.NoError(t, err)

	// A customer who has an email is not taken over either.
	const customerEmail = "guest@example.rw"
	pair := h.verifyViaService("0788123456")
	require.NotEmpty(t, pair.AccessToken)
	_, err = h.pool.Exec(ctx, `UPDATE users SET email = $1 WHERE phone = '+250788123456'`, customerEmail)
	require.NoError(t, err)
	err = h.svc.EnsureOpsAdmin(ctx, customerEmail, "attacker-chosen")
	require.Error(t, err)
	var hash *string
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT role, password_hash FROM users WHERE email = $1`, customerEmail).Scan(&role, &hash))
	assert.Equal(t, "customer", role)
	assert.Nil(t, hash)
}

func TestLogSenderRefusedInProduction(t *testing.T) {
	pool := dbtest.New(t)
	h := newHarness(t, devCfg()) // for a Redis client
	quiet := zerolog.Nop()
	base := identity.Options{Pool: pool, Redis: h.rdb, Clock: clock.NewFake(start), Logger: &quiet}

	base.BcryptCost = bcrypt.MinCost
	o := base
	o.Cfg = prodCfg()
	o.Sender = identity.LogSender{Logger: quiet}
	_, err := identity.NewService(o)
	assert.Error(t, err, "LogSender in production")
	o.Sender = &identity.LogSender{Logger: quiet}
	_, err = identity.NewService(o)
	assert.Error(t, err, "*LogSender in production")

	o.Cfg = devCfg()
	_, err = identity.NewService(o)
	assert.NoError(t, err, "LogSender is fine in development")

	o.Cfg = prodCfg()
	o.Sender = &fakeSender{}
	_, err = identity.NewService(o)
	assert.NoError(t, err, "a real sender is fine in production")

	o.Redis = nil
	_, err = identity.NewService(o)
	assert.Error(t, err, "production needs Redis for the OTP limits")

	// No sender at all is allowed, in production too: one-time codes are
	// then unavailable and customers sign in with a password (R107(3)).
	o = base
	o.Cfg = prodCfg()
	o.Sender = nil
	svc, err := identity.NewService(o)
	require.NoError(t, err, "no SMS sender")
	assert.False(t, svc.OTPAvailable())
}

func TestSuspendedUserIsRejected(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	const p = "+250788123456"

	pair := h.verifyViaService(p)
	id := h.userIDByPhone(p)
	h.suspend(id)

	// The live access token is refused by Require.
	r := h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(pair.AccessToken))
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "account_suspended", r.errCode())

	// Refresh is refused.
	_, err := h.svc.Refresh(ctx, pair.RefreshToken)
	assert.Equal(t, "account_suspended", apiCode(err))

	// A fresh OTP login is refused.
	require.NoError(t, h.svc.RequestOTP(ctx, p, "192.0.2.1"))
	_, err = h.svc.VerifyOTP(ctx, p, h.sender.lastCode(t, p))
	assert.Equal(t, "account_suspended", apiCode(err))

	// Staff login is refused too.
	staff := h.addStaff("agent@enebula.test", "agent-password", "support_agent", bcrypt.MinCost)
	h.suspend(staff)
	_, err = h.svc.StaffLogin(ctx, "agent@enebula.test", "agent-password")
	assert.Equal(t, "account_suspended", apiCode(err))
}
