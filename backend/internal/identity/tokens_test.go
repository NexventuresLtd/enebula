package identity

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
)

const testSecret = "test-secret-0123456789abcdef0123456789"

var t0 = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

func newTestTokens(clk clock.Clock) tokens {
	return tokens{key: []byte(testSecret), clock: clk}
}

func TestAccessToken_RoundTrip(t *testing.T) {
	clk := clock.NewFake(t0)
	tk := newTestTokens(clk)
	org := uuid.New()
	p := Principal{UserID: uuid.New(), Role: RolePartnerAdmin, OrgID: &org}

	tok, err := tk.issue(p)
	require.NoError(t, err)
	got, err := tk.parse(tok)
	require.NoError(t, err)
	assert.Equal(t, p.UserID, got.UserID)
	assert.Equal(t, p.Role, got.Role)
	require.NotNil(t, got.OrgID)
	assert.Equal(t, org, *got.OrgID)

	// claims: sub, role, org, iat, exp from the injected clock, 15 minutes apart
	claims := jwt.MapClaims{}
	_, _, err = jwt.NewParser().ParseUnverified(tok, claims)
	require.NoError(t, err)
	assert.Equal(t, p.UserID.String(), claims["sub"])
	assert.Equal(t, "partner_admin", claims["role"])
	assert.Equal(t, org.String(), claims["org"])
	assert.EqualValues(t, t0.Unix(), claims["iat"])
	assert.EqualValues(t, t0.Add(15*time.Minute).Unix(), claims["exp"])

	noOrg, err := tk.issue(Principal{UserID: uuid.New(), Role: RoleCustomer})
	require.NoError(t, err)
	got, err = tk.parse(noOrg)
	require.NoError(t, err)
	assert.Nil(t, got.OrgID)
}

func TestAccessTokenExpiredRejected(t *testing.T) {
	clk := clock.NewFake(t0)
	tk := newTestTokens(clk)
	tok, err := tk.issue(Principal{UserID: uuid.New(), Role: RoleCustomer})
	require.NoError(t, err)

	clk.Advance(15*time.Minute - time.Second)
	_, err = tk.parse(tok)
	require.NoError(t, err, "still valid one second before expiry")

	clk.Advance(2 * time.Second)
	_, err = tk.parse(tok)
	assert.Error(t, err, "expired after 15 minutes")
}

func TestAccessToken_NotYetValidRejected(t *testing.T) {
	clk := clock.NewFake(t0)
	tk := newTestTokens(clk)
	tok, err := tk.issue(Principal{UserID: uuid.New(), Role: RoleCustomer})
	require.NoError(t, err)

	clk.Set(t0.Add(-time.Hour))
	_, err = tk.parse(tok)
	assert.Error(t, err, "a token issued in the future is refused")
}

func TestAccessToken_BadSignatureRejected(t *testing.T) {
	clk := clock.NewFake(t0)
	tok, err := tokens{key: []byte("another-secret-0123456789abcdef0123"), clock: clk}.issue(Principal{UserID: uuid.New(), Role: RoleSuperAdmin})
	require.NoError(t, err)
	_, err = newTestTokens(clk).parse(tok)
	assert.Error(t, err)

	good, err := newTestTokens(clk).issue(Principal{UserID: uuid.New(), Role: RoleCustomer})
	require.NoError(t, err)
	parts := strings.Split(good, ".")
	// Swap in a payload claiming super_admin while keeping the old signature.
	forged, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": uuid.NewString(), "role": "super_admin", "iat": t0.Unix(), "exp": t0.Add(time.Minute).Unix(),
	}).SignedString([]byte("x"))
	require.NoError(t, err)
	fparts := strings.Split(forged, ".")
	_, err = newTestTokens(clk).parse(parts[0] + "." + fparts[1] + "." + parts[2])
	assert.Error(t, err)
}

func TestAccessToken_AlgNoneAndOtherAlgsRejected(t *testing.T) {
	clk := clock.NewFake(t0)
	claims := jwt.MapClaims{
		"sub": uuid.NewString(), "role": "super_admin",
		"iat": t0.Unix(), "exp": t0.Add(time.Minute).Unix(),
	}

	none, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	_, err = newTestTokens(clk).parse(none)
	assert.Error(t, err, "alg=none")

	hs512, err := jwt.NewWithClaims(jwt.SigningMethodHS512, claims).SignedString([]byte(testSecret))
	require.NoError(t, err)
	_, err = newTestTokens(clk).parse(hs512)
	assert.Error(t, err, "HS512 with the right key is still refused: only HS256 is accepted")

	hs384, err := jwt.NewWithClaims(jwt.SigningMethodHS384, claims).SignedString([]byte(testSecret))
	require.NoError(t, err)
	_, err = newTestTokens(clk).parse(hs384)
	assert.Error(t, err)
}

func TestAccessToken_GarbageAndMissingClaimsRejected(t *testing.T) {
	clk := clock.NewFake(t0)
	tk := newTestTokens(clk)
	for _, s := range []string{"", "abc", "a.b.c"} {
		_, err := tk.parse(s)
		assert.Error(t, err, s)
	}
	for name, claims := range map[string]jwt.MapClaims{
		"no exp":       {"sub": uuid.NewString(), "role": "customer", "iat": t0.Unix()},
		"bad sub":      {"sub": "not-a-uuid", "role": "customer", "iat": t0.Unix(), "exp": t0.Add(time.Minute).Unix()},
		"unknown role": {"sub": uuid.NewString(), "role": "root", "iat": t0.Unix(), "exp": t0.Add(time.Minute).Unix()},
	} {
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(testSecret))
		require.NoError(t, err)
		_, err = tk.parse(tok)
		assert.Error(t, err, name)
	}
}
