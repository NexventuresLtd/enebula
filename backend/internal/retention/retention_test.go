package retention_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/retention"
)

var t0 = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

const (
	otpKeep   = 24 * time.Hour
	tokenKeep = 720 * time.Hour
)

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	svc  *retention.Service
}

func newEnv(t *testing.T, mut ...func(*retention.Options)) *env {
	pool := dbtest.New(t)
	o := retention.Options{Pool: pool, Clock: clock.NewFake(t0), OTPRetention: otpKeep,
		TokenRetention: tokenKeep, Logger: zerolog.Nop()}
	for _, m := range mut {
		m(&o)
	}
	svc, err := retention.NewService(o)
	require.NoError(t, err)
	return &env{t: t, pool: pool, svc: svc}
}

func (e *env) otp(expires time.Time, consumed *time.Time) {
	_, err := e.pool.Exec(context.Background(),
		`INSERT INTO otp_codes (phone, code_hash, expires_at, consumed_at, created_at) VALUES ('+250788000001', 'h', $1, $2, $1)`,
		expires, consumed)
	require.NoError(e.t, err)
}

func (e *env) user() uuid.UUID {
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(context.Background(),
		`INSERT INTO users (role, phone) VALUES ('customer', '+250788'||lpad((floor(random()*1e6))::text, 6, '0')) RETURNING id`).Scan(&id))
	return id
}

func (e *env) token(user, family uuid.UUID, expires time.Time, revoked *time.Time) {
	_, err := e.pool.Exec(context.Background(),
		`INSERT INTO refresh_tokens (user_id, family_id, token_hash, expires_at, revoked_at) VALUES ($1, $2, sha256(gen_random_uuid()::text::bytea), $3, $4)`,
		user, family, expires, revoked)
	require.NoError(e.t, err)
}

func (e *env) count(table string) int {
	var n int
	require.NoError(e.t, e.pool.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n))
	return n
}

func ptr(t time.Time) *time.Time { return &t }

func TestPurge_OTPBoundaryBothSides(t *testing.T) {
	e := newEnv(t)
	cut := t0.Add(-otpKeep)
	e.otp(cut.Add(-time.Second), nil)                        // expired just past the window: deleted
	e.otp(cut.Add(time.Second), nil)                         // expired just inside: kept
	e.otp(cut.Add(-2*time.Hour), ptr(cut.Add(-time.Second))) // consumed before expiry, both old: deleted
	e.otp(cut.Add(-2*time.Hour), ptr(cut.Add(time.Second)))  // consumed inside the window: kept
	e.otp(cut.Add(-5*time.Hour), ptr(cut.Add(-4*time.Hour))) // old: deleted
	e.otp(t0.Add(5*time.Minute), nil)                        // still valid: kept
	e.otp(t0.Add(5*time.Minute), ptr(t0.Add(-time.Second)))  // consumed recently, expiry in future: kept
	e.otp(t0.Add(-time.Hour), ptr(cut.Add(-48*time.Hour)))   // expired an hour ago: kept (later of the two)

	res := e.svc.Purge(context.Background())
	assert.Equal(t, 3, res.OTPCodes)
	assert.Zero(t, res.Errors)
	assert.Equal(t, 5, e.count("otp_codes"))

	again := e.svc.Purge(context.Background())
	assert.Zero(t, again.OTPCodes, "idempotent")
}

func TestPurge_TokensBoundaryPerRow(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	cut := t0.Add(-tokenKeep)

	// Old expired, unrevoked, single-token family: deleted; just inside: kept.
	e.token(u, uuid.New(), cut.Add(-time.Second), nil)
	e.token(u, uuid.New(), cut.Add(time.Second), nil)
	// Revoked before it expired, revocation past the window: deleted.
	e.token(u, uuid.New(), t0.Add(24*time.Hour), ptr(cut.Add(-time.Second)))
	// Revoked inside the window (expiry in the future): kept.
	e.token(u, uuid.New(), t0.Add(24*time.Hour), ptr(cut.Add(time.Second)))
	// Still valid: kept.
	e.token(u, uuid.New(), t0.Add(time.Hour), nil)
	// Family with an old dead token and a live one: the old row goes, the live row stays.
	live := uuid.New()
	e.token(u, live, cut.Add(-time.Hour), nil)
	e.token(u, live, t0.Add(time.Hour), nil)
	// Family fully dead past the window: both deleted.
	dead := uuid.New()
	e.token(u, dead, cut.Add(-time.Hour), nil)
	e.token(u, dead, cut.Add(-2*time.Hour), ptr(cut.Add(-3*time.Hour)))
	// Family with one old and one dead only just inside the window: only the old row goes.
	mixed := uuid.New()
	e.token(u, mixed, cut.Add(-time.Hour), nil)
	e.token(u, mixed, cut.Add(time.Hour), nil)

	res := e.svc.Purge(context.Background())
	assert.Equal(t, 6, res.RefreshTokens)
	assert.Equal(t, 5, e.count("refresh_tokens"))
	assert.Zero(t, e.svc.Purge(context.Background()).RefreshTokens)
}

// A customer who refreshes daily: every rotated row is used, never revoked,
// and only expires. Old rotated rows must go even though the family is live.
func TestPurge_RotatedChainKeepsOnlyLiveAndInWindowRows(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	fam := uuid.New()
	for i := 1; i <= 10; i++ { // expired 40..49 days ago
		e.token(u, fam, t0.Add(-time.Duration(30+i)*24*time.Hour), nil)
	}
	e.token(u, fam, t0.Add(-10*24*time.Hour), nil) // expired 10 days ago, used: reuse window, kept
	e.token(u, fam, t0.Add(30*24*time.Hour), nil)  // live
	_, err := e.pool.Exec(context.Background(), `UPDATE refresh_tokens SET used_at = expires_at - interval '30 days' WHERE expires_at < $1`, t0)
	require.NoError(t, err)

	res := e.svc.Purge(context.Background())
	assert.Equal(t, 10, res.RefreshTokens)
	assert.Equal(t, 2, e.count("refresh_tokens"))
}

func TestPurge_NeverDeletesValidRows(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	e.otp(t0.Add(time.Minute), nil)
	e.token(u, uuid.New(), t0.Add(time.Hour), nil)
	// Used (rotated) but unexpired tokens are reuse-detection evidence.
	_, err := e.pool.Exec(context.Background(), `UPDATE refresh_tokens SET used_at = $1`, t0.Add(-time.Hour))
	require.NoError(t, err)
	res := e.svc.Purge(context.Background())
	assert.Zero(t, res.OTPCodes+res.RefreshTokens)
	assert.Equal(t, 1, e.count("otp_codes"))
	assert.Equal(t, 1, e.count("refresh_tokens"))
}

func TestPurge_BatchBoundHonoured(t *testing.T) {
	e := newEnv(t, func(o *retention.Options) { o.Batch = 10; o.MaxBatches = 100 })
	old := t0.Add(-48 * time.Hour)
	for range 25 {
		e.otp(old, nil)
	}
	res := e.svc.Purge(context.Background())
	assert.Equal(t, 25, res.OTPCodes, "loops across batches until a short one")
	assert.Zero(t, e.count("otp_codes"))

	// The hard cap per pass stops the loop; the next pass continues.
	capped := newEnv(t, func(o *retention.Options) { o.Batch = 10; o.MaxBatches = 2 })
	for range 25 {
		capped.otp(old, nil)
	}
	assert.Equal(t, 20, capped.svc.Purge(context.Background()).OTPCodes)
	assert.Equal(t, 5, capped.count("otp_codes"))
	assert.Equal(t, 5, capped.svc.Purge(context.Background()).OTPCodes)
}

func TestPurge_AdvisoryLockSkipsConcurrentPass(t *testing.T) {
	e := newEnv(t)
	e.otp(t0.Add(-48*time.Hour), nil)

	other, err := e.pool.Acquire(context.Background())
	require.NoError(t, err)
	var got bool
	require.NoError(t, other.QueryRow(context.Background(), `SELECT pg_try_advisory_lock($1)`, retention.LockKey).Scan(&got))
	require.True(t, got)

	res := e.svc.Purge(context.Background())
	assert.True(t, res.Skipped)
	assert.Equal(t, 1, e.count("otp_codes"), "nothing purged while the lock is held")

	_, err = other.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, retention.LockKey)
	require.NoError(t, err)
	other.Release()

	res = e.svc.Purge(context.Background())
	assert.False(t, res.Skipped)
	assert.Equal(t, 1, res.OTPCodes)
	// The pass released its own lock.
	res = e.svc.Purge(context.Background())
	assert.False(t, res.Skipped)
}

func TestPurge_CancelledContextStops(t *testing.T) {
	e := newEnv(t)
	e.otp(t0.Add(-48*time.Hour), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := e.svc.Purge(ctx)
	assert.Zero(t, res.OTPCodes+res.RefreshTokens)
	assert.Equal(t, 1, e.count("otp_codes"))
	assert.False(t, e.svc.Purge(context.Background()).Skipped, "no lock leaked")
}

func TestNewService_Validates(t *testing.T) {
	pool := dbtest.New(t)
	_, err := retention.NewService(retention.Options{Pool: pool, Clock: clock.Real})
	require.Error(t, err)
	_, err = retention.NewService(retention.Options{Clock: clock.Real, OTPRetention: 1, TokenRetention: 1})
	require.Error(t, err)
}

type countPurger struct{ n atomic.Int32 }

func (c *countPurger) Purge(context.Context) retention.Result { c.n.Add(1); return retention.Result{} }

func TestWorker_RunsAtStartAndEveryTickAndStopsOnCancel(t *testing.T) {
	p := &countPurger{}
	tick := make(chan time.Time)
	w := retention.NewWorker(p, time.Hour, zerolog.Nop(), retention.WithTicker(func(time.Duration) (<-chan time.Time, func()) {
		return tick, func() {}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	require.Eventually(t, func() bool { return p.n.Load() == 1 }, 5*time.Second, time.Millisecond)
	tick <- t0
	require.Eventually(t, func() bool { return p.n.Load() == 2 }, 5*time.Second, time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
}
