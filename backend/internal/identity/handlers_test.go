package identity_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestRefreshCookie_HttpOnlySameSiteStrict(t *testing.T) {
	h := newHarness(t, devCfg())
	r := h.loginCustomer("0788123456")

	c := r.cookie("ebc_rt")
	require.NotNil(t, c, "refresh cookie set")
	assert.True(t, c.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, c.SameSite)
	assert.Equal(t, "/api/v1/auth", c.Path)
	assert.Equal(t, 30*24*60*60, c.MaxAge)
	assert.False(t, c.Secure, "plain http in development")
	assert.NotEmpty(t, c.Value)

	// The body carries the access token only, never the refresh token.
	d := r.data()
	assert.NotEmpty(t, d["access_token"])
	assert.EqualValues(t, 900, d["expires_in"])
	assert.Equal(t, "Bearer", d["token_type"])
	user, _ := d["user"].(map[string]any)
	assert.Equal(t, "customer", user["role"])
	assert.Equal(t, "+250788123456", user["phone"])
	assert.NotContains(t, string(r.raw), c.Value)
	assert.NotContains(t, d, "refresh_token")

	// Staff login sets the same cookie.
	require.NoError(t, h.svc.EnsureOpsAdmin(context.Background(), "ops@enebula.test", "ops-password"))
	r = h.do(http.MethodPost, "/api/v1/auth/staff/login", map[string]string{"email": "ops@enebula.test", "password": "ops-password"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	c = r.cookie("ebc_rt")
	require.NotNil(t, c)
	assert.True(t, c.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, c.SameSite)
	assert.NotContains(t, string(r.raw), c.Value)
}

func TestRefreshCookie_SecureInProduction(t *testing.T) {
	h := newHarness(t, prodCfg())
	r := h.loginCustomer("0788123456")
	c := r.cookie("ebc_rt")
	require.NotNil(t, c)
	assert.True(t, c.Secure)
	assert.True(t, c.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, c.SameSite)
}

func TestRefresh_WithoutCsrfHeaderRejected(t *testing.T) {
	h := newHarness(t, devCfg())
	rt := h.loginCustomer("0788123456").cookie("ebc_rt")
	require.NotNil(t, rt)

	r := h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(rt))
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "csrf_required", r.errCode())

	r = h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(rt), withHeader("X-EBC-CSRF", "0"))
	assert.Equal(t, http.StatusForbidden, r.status)

	r = h.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(rt))
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "csrf_required", r.errCode())

	// The refused attempts did not consume the token.
	r = h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(rt), withCSRF())
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	next := r.cookie("ebc_rt")
	require.NotNil(t, next)
	assert.NotEqual(t, rt.Value, next.Value, "rotated on use")
	assert.NotEmpty(t, r.data()["access_token"])
	assert.NotContains(t, string(r.raw), next.Value)
}

func TestRefresh_OverHTTP_ReuseAndMissingCookie(t *testing.T) {
	h := newHarness(t, devCfg())
	rt := h.loginCustomer("0788123456").cookie("ebc_rt")

	r := h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCSRF())
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "refresh_invalid", r.errCode())

	r = h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(rt), withCSRF())
	require.Equal(t, http.StatusOK, r.status)
	r = h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(rt), withCSRF())
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "refresh_reuse_detected", r.errCode())
	cleared := r.cookie("ebc_rt")
	require.NotNil(t, cleared, "a failed refresh clears the cookie")
	assert.Empty(t, cleared.Value)
}

func TestLogout_ClearsCookieAndRevokes(t *testing.T) {
	h := newHarness(t, devCfg())
	rt := h.loginCustomer("0788123456").cookie("ebc_rt")

	r := h.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(rt), withCSRF())
	assert.Equal(t, http.StatusOK, r.status)
	cleared := r.cookie("ebc_rt")
	require.NotNil(t, cleared)
	assert.Empty(t, cleared.Value)
	assert.Equal(t, "/api/v1/auth", cleared.Path)

	r = h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(rt), withCSRF())
	assert.Equal(t, http.StatusUnauthorized, r.status)

	r = h.do(http.MethodPost, "/api/v1/auth/logout", nil, withCSRF())
	assert.Equal(t, http.StatusOK, r.status, "logout without a cookie is harmless")
}

func TestOTPRequest_DevCodeOnlyWithDevEcho(t *testing.T) {
	cfg := devCfg()
	cfg.OTPDevEcho = true
	h := newHarness(t, cfg)
	r := h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": "0788123456"})
	require.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, h.sender.lastCode(t, "+250788123456"), r.data()["dev_code"])

	h = newHarness(t, devCfg())
	r = h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": "0788123456"})
	require.Equal(t, http.StatusOK, r.status)
	assert.NotContains(t, r.data(), "dev_code")
	assert.NotContains(t, string(r.raw), h.sender.lastCode(t, "+250788123456"))
}

// stripRequestID removes the per-request id so two replies can be compared.
func stripRequestID(r reply) map[string]any {
	if e, ok := r.body["error"].(map[string]any); ok {
		delete(e, "request_id")
	}
	return r.body
}

func TestOTP_ResponsesDoNotRevealRegisteredPhones(t *testing.T) {
	h := newHarness(t, devCfg())
	h.loginCustomer("0788123456") // registered
	h.clk.Advance(time.Minute)

	known := h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": "0788123456"})
	unknown := h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": "0788654321"})
	assert.Equal(t, known.status, unknown.status)
	assert.Equal(t, known.body, unknown.body)

	known = h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": "0788123456", "code": "999999x"})
	unknown = h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": "0788654321", "code": "999999x"})
	assert.Equal(t, known.status, unknown.status)
	assert.Equal(t, stripRequestID(known), stripRequestID(unknown))

	wrong := func(p string) string {
		if h.sender.lastCode(t, p) == "000000" {
			return "111111"
		}
		return "000000"
	}
	known = h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": "0788123456", "code": wrong("+250788123456")})
	unknown = h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": "0788654321", "code": wrong("+250788654321")})
	assert.Equal(t, http.StatusUnauthorized, known.status)
	assert.Equal(t, known.status, unknown.status)
	assert.Equal(t, stripRequestID(known), stripRequestID(unknown))

	// A phone that never requested a code answers the same way.
	never := h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": "0788777777", "code": "123456"})
	assert.Equal(t, stripRequestID(known), stripRequestID(never))
}

func TestOTP_BadInput(t *testing.T) {
	h := newHarness(t, devCfg())
	r := h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": "12345"})
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "invalid_phone", r.errCode())

	r = h.do(http.MethodPost, "/api/v1/auth/otp/request", nil)
	assert.Equal(t, http.StatusBadRequest, r.status)
}

func TestCustomerCannotCallChargerControl(t *testing.T) {
	h := newHarness(t, devCfg())
	tok, _ := h.loginCustomer("0788123456").data()["access_token"].(string)
	require.NotEmpty(t, tok)

	r := h.do(http.MethodPost, "/api/v1/test/chargers/control", nil, withBearer(tok))
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "forbidden", r.errCode())

	r = h.do(http.MethodPost, "/api/v1/test/chargers/control", nil)
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "unauthorized", r.errCode())

	r = h.do(http.MethodPost, "/api/v1/test/chargers/control", nil, withBearer("garbage"))
	assert.Equal(t, http.StatusUnauthorized, r.status)

	r = h.do(http.MethodPost, "/api/v1/test/chargers/control", nil, withHeader("Authorization", "Basic "+tok))
	assert.Equal(t, http.StatusUnauthorized, r.status)

	require.NoError(t, h.svc.EnsureOpsAdmin(context.Background(), "ops@enebula.test", "ops-password"))
	pair, err := h.svc.StaffLogin(context.Background(), "ops@enebula.test", "ops-password")
	require.NoError(t, err)
	r = h.do(http.MethodPost, "/api/v1/test/chargers/control", nil, withBearer(pair.AccessToken))
	assert.Equal(t, http.StatusOK, r.status, "%s", r.raw)
}

func TestRequire_ExpiredAccessTokenOverHTTP(t *testing.T) {
	h := newHarness(t, devCfg())
	tok, _ := h.loginCustomer("0788123456").data()["access_token"].(string)

	r := h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(tok))
	require.Equal(t, http.StatusOK, r.status)

	h.clk.Advance(15*time.Minute + time.Second)
	r = h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(tok))
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "unauthorized", r.errCode())
}

func TestRequire_RoleChangeInvalidatesToken(t *testing.T) {
	h := newHarness(t, devCfg())
	id := h.addStaff("agent@enebula.test", "agent-password", "operations_manager", bcrypt.MinCost)
	pair, err := h.svc.StaffLogin(context.Background(), "agent@enebula.test", "agent-password")
	require.NoError(t, err)
	_, err = h.pool.Exec(context.Background(), `UPDATE users SET role = 'support_agent' WHERE id = $1`, id)
	require.NoError(t, err)

	r := h.do(http.MethodPost, "/api/v1/test/chargers/control", nil, withBearer(pair.AccessToken))
	assert.Equal(t, http.StatusUnauthorized, r.status, "a demoted user's old token no longer carries the old role")
}

func TestMe_ReturnsPrincipalAndProfile(t *testing.T) {
	h := newHarness(t, devCfg())
	tok, _ := h.loginCustomer("0788123456").data()["access_token"].(string)
	r := h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(tok))
	require.Equal(t, http.StatusOK, r.status)
	d := r.data()
	assert.Equal(t, h.userIDByPhone("+250788123456").String(), d["id"])
	assert.Equal(t, "customer", d["role"])
	assert.Equal(t, "+250788123456", d["phone"])
	assert.Nil(t, d["org_id"])
	assert.Contains(t, d, "permissions")

	r = h.do(http.MethodGet, "/api/v1/auth/me", nil)
	assert.Equal(t, http.StatusUnauthorized, r.status)
}

func TestPartnerPrincipalCarriesOrg(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	var org uuid.UUID
	require.NoError(t, h.pool.QueryRow(ctx, `INSERT INTO organizations (name, kind) VALUES ('Dove Hotel', 'partner') RETURNING id`).Scan(&org))
	id := h.addStaff("manager@dove.test", "dove-password", "partner_admin", bcrypt.MinCost)
	_, err := h.pool.Exec(ctx, `INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, 'partner_admin')`, org, id)
	require.NoError(t, err)

	r := h.do(http.MethodPost, "/api/v1/auth/staff/login", map[string]string{"email": "manager@dove.test", "password": "dove-password"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	tok, _ := r.data()["access_token"].(string)

	r = h.do(http.MethodGet, "/api/v1/test/whoami", nil, withBearer(tok))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, org.String(), r.data()["org_id"])
	assert.Equal(t, "partner_admin", r.data()["role"])
}

func TestStaffLogin_OverHTTP_SameErrorForUnknownEmail(t *testing.T) {
	h := newHarness(t, devCfg())
	require.NoError(t, h.svc.EnsureOpsAdmin(context.Background(), "ops@enebula.test", "ops-password"))

	wrong := h.do(http.MethodPost, "/api/v1/auth/staff/login", map[string]string{"email": "ops@enebula.test", "password": "nope"})
	unknown := h.do(http.MethodPost, "/api/v1/auth/staff/login", map[string]string{"email": "who@enebula.test", "password": "nope"})
	assert.Equal(t, http.StatusUnauthorized, wrong.status)
	assert.Equal(t, "invalid_credentials", wrong.errCode())
	assert.Equal(t, stripRequestID(wrong), stripRequestID(unknown))
	assert.Nil(t, wrong.cookie("ebc_rt"))
	assert.False(t, strings.Contains(string(wrong.raw), "ops@enebula.test"))
}

// TestVerifyOTP_StaffPhoneMustUseStaffLogin: SMS possession alone never signs
// a staff account in. After a correct code the answer is 403 use_staff_login
// with no tokens and no cookie; a wrong code looks like any unknown phone.
func TestVerifyOTP_StaffPhoneMustUseStaffLogin(t *testing.T) {
	for _, role := range []string{"super_admin", "partner_admin", "operations_manager", "support_agent"} {
		t.Run(role, func(t *testing.T) {
			h := newHarness(t, devCfg())
			ctx := context.Background()
			const staffPhone = "+250788111222"
			id := h.addStaff(role+"@enebula.test", "staff-password", role, bcrypt.MinCost)
			_, err := h.pool.Exec(ctx, `UPDATE users SET phone = $2 WHERE id = $1`, id, staffPhone)
			require.NoError(t, err)

			// Wrong code: identical to a phone nobody owns.
			r := h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": staffPhone})
			require.Equal(t, http.StatusOK, r.status)
			r = h.do(http.MethodPost, "/api/v1/auth/otp/request", map[string]string{"phone": "0788999000"})
			require.Equal(t, http.StatusOK, r.status)
			wrong := func(p string) string {
				if h.sender.lastCode(t, p) == "000000" {
					return "111111"
				}
				return "000000"
			}
			staffWrong := h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": staffPhone, "code": wrong(staffPhone)})
			unknownWrong := h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": "0788999000", "code": wrong("+250788999000")})
			assert.Equal(t, http.StatusUnauthorized, staffWrong.status)
			assert.Equal(t, "otp_invalid", staffWrong.errCode())
			assert.Equal(t, stripRequestID(unknownWrong), stripRequestID(staffWrong))

			// Correct code: refused, nothing minted.
			code := h.sender.lastCode(t, staffPhone)
			r = h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": staffPhone, "code": code})
			assert.Equal(t, http.StatusForbidden, r.status)
			assert.Equal(t, "use_staff_login", r.errCode())
			assert.Nil(t, r.cookie("ebc_rt"), "no refresh cookie")
			assert.Empty(t, r.header.Values("Set-Cookie"))
			assert.NotContains(t, string(r.raw), "access_token")

			var tokens, wallets, profiles int
			require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE user_id = $1`, id).Scan(&tokens))
			require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM wallets WHERE user_id = $1`, id).Scan(&wallets))
			require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM customer_profiles WHERE user_id = $1`, id).Scan(&profiles))
			assert.Equal(t, 0, tokens)
			assert.Equal(t, 0, wallets)
			assert.Equal(t, 0, profiles)

			// The code was consumed.
			r = h.do(http.MethodPost, "/api/v1/auth/otp/verify", map[string]string{"phone": staffPhone, "code": code})
			assert.Equal(t, "otp_invalid", r.errCode())

			// Service level too.
			require.NoError(t, h.svc.RequestOTP(ctx, staffPhone, "192.0.2.1"))
			pair, err := h.svc.VerifyOTP(ctx, staffPhone, h.sender.lastCode(t, staffPhone))
			assert.Equal(t, "use_staff_login", apiCode(err))
			assert.Empty(t, pair.AccessToken)
			assert.Empty(t, pair.RefreshToken)

			// Staff login with the password still works.
			_, err = h.svc.StaffLogin(ctx, role+"@enebula.test", "staff-password")
			assert.NoError(t, err)

			// The customer path is unchanged.
			r = h.loginCustomer("0788999000")
			assert.Equal(t, "customer", r.data()["user"].(map[string]any)["role"])
			assert.NotNil(t, r.cookie("ebc_rt"))
		})
	}
}
