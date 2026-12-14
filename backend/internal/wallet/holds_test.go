package wallet_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/wallet"
)

func TestHold_ReducesAvailable(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	e.mustDeposit(w, 1000)
	s1 := e.session(u)

	h, err := e.placeHold(w, 600, s1, "hold:s1")
	require.NoError(t, err)
	assert.Equal(t, w, h.WalletID)
	assert.Equal(t, s1, h.SessionID)
	assert.Equal(t, int64(600), h.Amount)
	assert.Equal(t, int64(0), h.Consumed)
	assert.Equal(t, wallet.Balance{Total: 1000, Held: 600, Available: 400}, e.balance(w))

	_, err = e.placeHold(w, 401, e.session(u), "hold:s2")
	require.ErrorIs(t, err, wallet.ErrInsufficientFunds, "a second hold only gets what is available")
	for _, amount := range []int64{0, -5} {
		_, err = e.placeHold(w, amount, e.session(u), fmt.Sprintf("hold:bad:%d", amount))
		require.ErrorIs(t, err, wallet.ErrInvalidAmount)
	}

	require.NoError(t, e.releaseHold(h.ID))
	assert.Equal(t, wallet.Balance{Total: 1000, Held: 0, Available: 1000}, e.balance(w))
	assert.Equal(t, int64(1000), e.balance(w).Total, "a hold moves no money")
	assert.Equal(t, 1, e.entryCount(w))
}

func TestHold_Idempotent(t *testing.T) {
	// Holds are idempotent on their key, and the schema allows one hold per
	// session: a second key for the same session is a conflict.
	e := newEnv(t)
	u, w := e.customer()
	_, other := e.customer()
	e.mustDeposit(w, 1000)
	e.mustDeposit(other, 1000)
	s1 := e.session(u)

	h1, err := e.placeHold(w, 500, s1, "hold:s1")
	require.NoError(t, err)
	h2, err := e.placeHold(w, 500, s1, "hold:s1")
	require.NoError(t, err)
	assert.Equal(t, h1, h2)

	_, err = e.placeHold(w, 400, s1, "hold:s1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "same key, other amount")
	_, err = e.placeHold(w, 500, e.session(u), "hold:s1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "same key, other session")
	_, err = e.placeHold(w, 500, s1, "hold:s1:other-key")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "one hold per session")
	_, err = e.placeHold(other, 500, s1, "hold:s1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "same key, other wallet")

	assert.Equal(t, wallet.Balance{Total: 1000, Held: 500, Available: 500}, e.balance(w))

	// A replay after the hold was released still returns it, unchanged.
	require.NoError(t, e.releaseHold(h1.ID))
	h3, err := e.placeHold(w, 500, s1, "hold:s1")
	require.NoError(t, err)
	assert.Equal(t, h1.ID, h3.ID)
	assert.Equal(t, int64(0), e.balance(w).Held, "the replay does not re-open the hold")
}

func TestHold_ConcurrentSameKey(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	e.mustDeposit(w, 1000)
	s1 := e.session(u)
	const n = 10
	var wg sync.WaitGroup
	holds := make([]wallet.Hold, n)
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() { holds[i], errs[i] = e.placeHold(w, 700, s1, "hold:race") })
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, holds[0].ID, holds[i].ID)
	}
	assert.Equal(t, int64(700), e.balance(w).Held)
}

func TestHold_SessionMustBelongToWalletOwner(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()
	stranger, _ := e.customer()
	e.mustDeposit(w, 1000)
	_, err := e.placeHold(w, 100, e.session(stranger), "hold:foreign")
	require.ErrorIs(t, err, wallet.ErrSessionMismatch)
	_, err = e.placeHold(w, 100, uuid.New(), "hold:nosession")
	require.ErrorIs(t, err, wallet.ErrSessionMismatch)
	_, err = e.placeHold(uuid.New(), 100, e.session(stranger), "hold:nowallet")
	require.ErrorIs(t, err, wallet.ErrWalletNotFound)
}

func TestDeductAgainstHold_CappedAtRemaining(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	e.mustDeposit(w, 1000)
	s1 := e.session(u)
	h, err := e.placeHold(w, 600, s1, "hold:s1")
	require.NoError(t, err)

	taken, en, err := e.deductAgainstHold(h.ID, 400, "session:s1:cost:1")
	require.NoError(t, err)
	assert.Equal(t, int64(400), taken)
	assert.Equal(t, "charge", en.Type)
	assert.Equal(t, int64(-400), en.Amount)
	assert.Equal(t, int64(600), en.BalanceAfter)
	assert.Equal(t, wallet.Balance{Total: 600, Held: 200, Available: 400}, e.balance(w))

	taken, en, err = e.deductAgainstHold(h.ID, 400, "session:s1:cost:2")
	require.NoError(t, err)
	assert.Equal(t, int64(200), taken, "never more than the hold's remaining amount")
	assert.Equal(t, int64(-200), en.Amount)
	assert.Equal(t, wallet.Balance{Total: 400, Held: 0, Available: 400}, e.balance(w))

	taken, en, err = e.deductAgainstHold(h.ID, 100, "session:s1:cost:3")
	require.NoError(t, err)
	assert.Equal(t, int64(0), taken)
	assert.Zero(t, en.ID, "nothing to take: no entry")

	_, _, err = e.deductAgainstHold(h.ID, 0, "session:s1:cost:zero")
	require.ErrorIs(t, err, wallet.ErrInvalidAmount)
	_, _, err = e.deductAgainstHold(uuid.New(), 10, "session:x:cost:1")
	require.ErrorIs(t, err, wallet.ErrHoldNotFound)

	consumed, _ := e.holdState(h.ID)
	assert.Equal(t, int64(600), consumed)
	var sessions []uuid.UUID
	rows, err := e.pool.Query(e.ctx, `SELECT session_id FROM wallet_ledger_entries WHERE type = 'charge'`)
	require.NoError(t, err)
	for rows.Next() {
		var s uuid.UUID
		require.NoError(t, rows.Scan(&s))
		sessions = append(sessions, s)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []uuid.UUID{s1, s1}, sessions, "charges name the hold's session")
	require.NoError(t, e.svc.Verify(e.ctx, w))
}

func TestDeductAgainstHold_Idempotent(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	e.mustDeposit(w, 1000)
	h, err := e.placeHold(w, 600, e.session(u), "hold:s1")
	require.NoError(t, err)

	t1, e1, err := e.deductAgainstHold(h.ID, 250, "session:s1:cost:1")
	require.NoError(t, err)
	t2, e2, err := e.deductAgainstHold(h.ID, 250, "session:s1:cost:1")
	require.NoError(t, err)
	assert.Equal(t, t1, t2)
	assert.Equal(t, e1, e2)
	consumed, _ := e.holdState(h.ID)
	assert.Equal(t, int64(250), consumed, "a replay consumes nothing")

	_, _, err = e.deductAgainstHold(h.ID, 100, "session:s1:cost:1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "same key, smaller amount than was taken")
	_, err = e.deposit(w, 250, "session:s1:cost:1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict)
	assert.Equal(t, 2, e.entryCount(w))
}

func TestDeductAgainstHold_ReleasedHoldRefused(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	e.mustDeposit(w, 1000)
	h, err := e.placeHold(w, 600, e.session(u), "hold:s1")
	require.NoError(t, err)
	require.NoError(t, e.releaseHold(h.ID))
	_, _, err = e.deductAgainstHold(h.ID, 100, "late-tick")
	require.ErrorIs(t, err, wallet.ErrHoldReleased)
	assert.Equal(t, int64(1000), e.balance(w).Total)
}

func TestReleaseHold_Idempotent(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	e.mustDeposit(w, 1000)
	h, err := e.placeHold(w, 600, e.session(u), "hold:s1")
	require.NoError(t, err)
	require.NoError(t, e.releaseHold(h.ID))
	var first time.Time
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT released_at FROM wallet_holds WHERE id = $1`, h.ID).Scan(&first))
	require.NoError(t, e.releaseHold(h.ID), "second release is a no-op")
	var second time.Time
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT released_at FROM wallet_holds WHERE id = $1`, h.ID).Scan(&second))
	assert.Equal(t, first, second)
	require.ErrorIs(t, e.releaseHold(uuid.New()), wallet.ErrHoldNotFound)
}

// TestLockOrder_ConcurrentMix runs every hold and ledger operation against one
// wallet from many goroutines. Each function locks the wallet row before any
// hold, so they serialise without deadlock; the balance never goes negative and
// the ledger still sums to it.
func TestLockOrder_ConcurrentMix(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	e.mustDeposit(w, 50000)

	var holds []uuid.UUID
	for i := range 8 {
		h, err := e.placeHold(w, 4000, e.session(u), fmt.Sprintf("pre-hold-%d", i))
		require.NoError(t, err)
		holds = append(holds, h.ID)
	}
	fresh := make([]uuid.UUID, 12)
	for i := range fresh {
		fresh[i] = e.session(u)
	}

	ctx, cancel := context.WithTimeout(e.ctx, 2*time.Minute)
	defer cancel()
	run := func(fn func(tx pgx.Tx) error) error { return db.WithTx(ctx, e.pool, fn) }

	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []error
	record := func(err error) {
		if err == nil || errors.Is(err, wallet.ErrInsufficientFunds) || errors.Is(err, wallet.ErrHoldReleased) {
			return
		}
		mu.Lock()
		failures = append(failures, err)
		mu.Unlock()
	}
	for i := range 80 {
		rng := rand.New(rand.NewPCG(uint64(i), 99))
		wg.Go(func() {
			key := fmt.Sprintf("mix-%d", i)
			switch i % 5 {
			case 0, 1:
				h := holds[rng.IntN(len(holds))]
				record(run(func(tx pgx.Tx) error {
					_, _, err := e.svc.DeductAgainstHold(ctx, tx, h, rng.Int64N(1500)+1, key)
					return err
				}))
			case 2:
				record(run(func(tx pgx.Tx) error {
					_, err := e.svc.Deduct(ctx, tx, w, rng.Int64N(3000)+1, key, wallet.Ref{})
					return err
				}))
			case 3:
				s := fresh[i/5%len(fresh)]
				record(run(func(tx pgx.Tx) error {
					_, err := e.svc.PlaceHold(ctx, tx, w, rng.Int64N(3000)+1, s, "mix-hold-"+s.String())
					if errors.Is(err, wallet.ErrIdempotencyConflict) {
						return nil // another goroutine already holds for this session
					}
					return err
				}))
			case 4:
				h := holds[rng.IntN(len(holds))]
				record(run(func(tx pgx.Tx) error {
					if rng.IntN(4) == 0 {
						return e.svc.ReleaseHold(ctx, tx, h)
					}
					_, err := e.svc.Adjust(ctx, tx, w, -(rng.Int64N(500) + 1), key, wallet.Ref{Note: "mix"})
					return err
				}))
			}
		})
	}
	wg.Wait()
	require.NoError(t, ctx.Err(), "no deadlock or stall")
	require.Empty(t, failures)

	require.NoError(t, e.svc.Verify(e.ctx, w))
	b := e.balance(w)
	assert.GreaterOrEqual(t, b.Total, int64(0))
	assert.GreaterOrEqual(t, b.Available, int64(0))
	var bad int
	require.NoError(t, e.pool.QueryRow(e.ctx,
		`SELECT count(*) FROM wallet_holds WHERE consumed < 0 OR consumed > amount`).Scan(&bad))
	assert.Zero(t, bad)
}
