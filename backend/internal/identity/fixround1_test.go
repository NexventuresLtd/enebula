package identity_test

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/wallet"
)

// withWallet mounts the wallet routes (POST /wallet/pin) next to identity.
func (h *harness) withWallet() {
	h.t.Helper()
	ws, err := wallet.NewService(wallet.Options{Pool: h.pool, Clock: h.clk, BcryptCost: bcrypt.MinCost})
	require.NoError(h.t, err)
	quiet := zerolog.Nop()
	h.app = server.New(server.Deps{Cfg: h.cfg, Pool: h.pool, Redis: h.rdb, Clock: h.clk, Logger: &quiet},
		identity.Mount(h.svc), testRoutes, wallet.Mount(ws, h.rdb))
}

// R116 / C1: the attack on decision 3. Someone registers the victim's number
// with a password and waits; the victim proves the number with a one-time
// code. The registrant's live access token must die with the claim, so it
// cannot set a password or PIN on the now verified account.
func TestOTPClaim_RegistrantIsLockedOutForGood(t *testing.T) {
	h := newHarness(t, devCfg())
	h.withWallet()
	ctx := context.Background()

	reg := h.do(http.MethodPost, "/api/v1/auth/register",
		map[string]string{"phone": pwPhone, "password": pwGood, "full_name": "Squatter Name"})
	require.Equal(t, http.StatusOK, reg.status, "%s", reg.raw)
	attacker := accessToken(t, reg)
	r := h.do(http.MethodPost, "/api/v1/wallet/pin", map[string]string{"pin": "2468"}, withBearer(attacker))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	// The victim signs in with a code (same second: no clock movement).
	victim := h.loginCustomer(pwPhone)
	assert.Equal(t, true, userOf(victim)["phone_verified"])
	assert.Equal(t, false, userOf(victim)["has_password"])
	assert.Equal(t, "", userOf(victim)["full_name"], "the squatter's name is cleared")

	// Every route refuses the registrant's old access token.
	r = h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(attacker))
	assert.Equal(t, http.StatusUnauthorized, r.status, "%s", r.raw)
	r = h.changePassword(attacker, map[string]any{"new_password": pwOther})
	assert.Equal(t, http.StatusUnauthorized, r.status, "%s", r.raw)
	r = h.do(http.MethodPost, "/api/v1/wallet/pin", map[string]string{"pin": "1357"}, withBearer(attacker))
	assert.Equal(t, http.StatusUnauthorized, r.status, "%s", r.raw)
	r = h.do(http.MethodGet, "/api/v1/test/mine", nil, withBearer(attacker))
	assert.Equal(t, http.StatusUnauthorized, r.status)
	r = h.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(reg.cookie("ebc_rt")), withCSRF())
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwGood).errCode())

	// The victim is in control: sets a PIN and a password, keeps them.
	vt := accessToken(t, victim)
	r = h.do(http.MethodPost, "/api/v1/wallet/pin", map[string]string{"pin": "1357"}, withBearer(vt))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	r = h.changePassword(vt, map[string]any{"new_password": pwChanged})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	h.clk.Advance(time.Minute)
	h.loginCustomer(pwPhone)
	assert.Equal(t, http.StatusOK, h.login(pwPhone, pwChanged).status)
	var hasPIN bool
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT pin_hash IS NOT NULL FROM customer_profiles cp
		JOIN users u ON u.id = cp.user_id WHERE u.phone = $1`, pwE164).Scan(&hasPIN))
	assert.True(t, hasPIN)
}

// R116: a password change kills every access token issued before it, even
// one issued in the same second; the reply's new token works.
func TestPasswordChange_InvalidatesOlderAccessTokens(t *testing.T) {
	h := newHarness(t, devCfg())
	r := h.register(pwPhone, pwGood)
	require.Equal(t, http.StatusOK, r.status)
	first := accessToken(t, r)
	second := accessToken(t, h.login(pwPhone, pwGood))

	r = h.changePassword(first, map[string]any{"current_password": pwGood, "new_password": pwChanged})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	fresh := accessToken(t, r)

	for _, old := range []string{first, second} {
		rr := h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(old))
		assert.Equal(t, http.StatusUnauthorized, rr.status, "same-second token from before the change")
		rr = h.do(http.MethodGet, "/api/v1/test/mine", nil, withBearer(old))
		assert.Equal(t, http.StatusUnauthorized, rr.status)
	}
	rr := h.do(http.MethodGet, "/api/v1/test/mine", nil, withBearer(fresh))
	assert.Equal(t, http.StatusOK, rr.status, "%s", rr.raw)

	// The admin-recovery helper (Task 18) does the same.
	id := h.userIDByPhone(pwE164)
	require.NoError(t, identity.RevokeAllSessions(context.Background(), h.pool, id, h.clk.Now()))
	rr = h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(fresh))
	assert.Equal(t, http.StatusUnauthorized, rr.status)
}

// I1: the lock is claimed before the comparison, so a burst of parallel
// guesses gets at most PasswordLockAfter real bcrypt comparisons.
func TestLogin_ParallelGuessesStopAtTheLock(t *testing.T) {
	cfg := devCfg()
	cfg.AuthLoginPerPhone, cfg.AuthLoginPerIP = 1000, 1000
	h := newHarness(t, cfg)
	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)
	var real, dummy atomic.Int32
	identity.SetCompareHook(h.svc, func(isReal bool, _ []byte) {
		if isReal {
			real.Add(1)
		} else {
			dummy.Add(1)
		}
	})

	const n = 40
	var wg sync.WaitGroup
	codes := make([]string, n)
	for i := range n {
		wg.Go(func() {
			_, err := h.svc.PasswordLogin(context.Background(), pwPhone, pwOther)
			codes[i] = apiCode(err)
		})
	}
	wg.Wait()
	for _, c := range codes {
		assert.Equal(t, "invalid_credentials", c)
	}
	assert.LessOrEqual(t, int(real.Load()), identity.PasswordLockAfter, "real comparisons")
	assert.Equal(t, n, int(real.Load()+dummy.Load()), "every attempt paid for one comparison")

	var until *time.Time
	require.NoError(t, h.pool.QueryRow(context.Background(),
		`SELECT password_locked_until FROM users WHERE phone = $1`, pwE164).Scan(&until))
	require.NotNil(t, until, "the account ends locked")
	assert.True(t, until.After(h.clk.Now()))
	assert.Equal(t, "invalid_credentials", h.login(pwPhone, pwGood).errCode())
}

// writeCounter is a pgx tracer counting the statements that write.
type writeCounter struct{ n atomic.Int32 }

var writeStatement = regexp.MustCompile(`(?i)\b(INSERT\s+INTO|UPDATE\s+\w+\s+SET|DELETE\s+FROM)\b`)

func (c *writeCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if writeStatement.MatchString(d.SQL) {
		c.n.Add(1)
	}
	return ctx
}

func (c *writeCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// M5: every failure path does the same work: exactly one bcrypt comparison at
// the configured cost and one write statement. Work is counted, not timed, so
// the result does not depend on the machine's load.
func TestLogin_FailurePathsDoTheSameWork(t *testing.T) {
	const cost = bcrypt.MinCost + 1 // not the minimum, so a hard-coded cost would show
	cfg := devCfg()
	cfg.AuthLoginPerPhone, cfg.AuthLoginPerIP, cfg.AuthRegisterPerIP = 1000, 1000, 1000
	writes := &writeCounter{}
	h := newHarness(t, cfg, func(o *identity.Options) {
		pc := o.Pool.Config()
		pc.ConnConfig.Tracer = writes
		traced, err := pgxpool.NewWithConfig(context.Background(), pc)
		require.NoError(t, err)
		t.Cleanup(traced.Close)
		o.Pool, o.BcryptCost = traced, cost
	})
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		tag, err := h.pool.Exec(ctx, sql, args...)
		require.NoError(t, err)
		require.EqualValues(t, 1, tag.RowsAffected())
	}

	for _, p := range []string{"0780000030", "0780000031", "0780000032", "0780000035"} {
		require.Equal(t, http.StatusOK, h.register(p, pwGood).status)
	}
	h.suspend(h.userIDByPhone("+250780000031"))
	exec(`UPDATE users SET password_locked_until = $2 WHERE phone = $1`, "+250780000032", h.clk.Now().Add(time.Hour))
	exec(`UPDATE users SET password_hash = NULL WHERE phone = $1`, "+250780000035")
	staff := h.addStaff("work@example.test", pwGood, "support_agent", cost)
	exec(`UPDATE users SET phone = '+250780000033' WHERE id = $1`, staff)

	var costs []int
	identity.SetCompareHook(h.svc, func(_ bool, hash []byte) {
		c, err := bcrypt.Cost(hash)
		assert.NoError(t, err)
		costs = append(costs, c)
	})
	for _, tc := range []struct{ name, phone, password string }{
		{"wrong password", "0780000030", pwOther},
		{"unknown phone", "0780000034", pwGood},
		{"locked", "0780000032", pwGood},
		{"no password", "0780000035", pwGood},
		{"suspended", "0780000031", pwGood},
		{"suspended, wrong password", "0780000031", pwOther},
		{"staff", "0780000033", pwGood},
	} {
		t.Run(tc.name, func(t *testing.T) {
			costs = nil
			writes.n.Store(0)
			_, err := h.svc.PasswordLogin(ctx, tc.phone, tc.password)
			assert.Equal(t, "invalid_credentials", apiCode(err))
			assert.Equal(t, []int{cost}, costs, "one comparison at the configured cost")
			assert.EqualValues(t, 1, writes.n.Load(), "one write statement")
		})
	}
}

// R117: the sign-in limiters fail open when Redis is down, with one warning
// a minute rather than one per request.
func TestLoginLimiter_FailsOpenWithARateLimitedWarning(t *testing.T) {
	logs := &syncBuffer{}
	logger := zerolog.New(logs)
	h := newHarness(t, devCfg(), func(o *identity.Options) { o.Logger = &logger })
	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)
	h.mr.Close()
	for range 3 {
		_, err := h.svc.PasswordLogin(context.Background(), pwPhone, pwOther)
		assert.Equal(t, "invalid_credentials", apiCode(err), "still answered, not refused")
	}
	assert.Equal(t, 1, strings.Count(logs.String(), "sign-in limiter unavailable"))
	h.clk.Advance(time.Minute)
	_, err := h.svc.PasswordLogin(context.Background(), pwPhone, pwGood)
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(logs.String(), "sign-in limiter unavailable"))
}

// C1, in flight: a password sign-in whose comparison is still running when the
// code's holder claims the account gets no session, and a password change
// whose token was checked just before the claim sets nothing.
func TestOTPClaim_BeatsRequestsInFlight(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	require.Equal(t, http.StatusOK, h.register(pwPhone, pwGood).status)

	var once sync.Once
	identity.SetCompareHook(h.svc, func(real bool, _ []byte) {
		if real {
			once.Do(func() { h.loginCustomer(pwPhone) }) // the claim, between reading the hash and the session
		}
	})
	_, err := h.svc.PasswordLogin(ctx, pwPhone, pwGood)
	identity.SetCompareHook(h.svc, nil)
	assert.Equal(t, "invalid_credentials", apiCode(err))

	var id uuid.UUID
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT id FROM users WHERE role = 'customer'`).Scan(&id))
	stale := identity.Principal{UserID: id, Role: identity.RoleCustomer} // the registrant's: version 0
	_, err = h.svc.ChangePassword(ctx, stale, nil, pwOther)
	require.Error(t, err)

	var hasPassword bool
	require.NoError(t, h.pool.QueryRow(ctx, `SELECT password_hash IS NOT NULL FROM users WHERE id = $1`, id).Scan(&hasPassword))
	assert.False(t, hasPassword)
}
