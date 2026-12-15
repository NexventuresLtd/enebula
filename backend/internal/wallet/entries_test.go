package wallet_test

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/wallet"
)

func TestDeposit_PositiveOnly(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()

	for _, amount := range []int64{0, -1, -5000, math.MinInt64} {
		_, err := e.deposit(w, amount, fmt.Sprintf("dep-bad-%d", amount))
		require.ErrorIs(t, err, wallet.ErrInvalidAmount, "amount %d", amount)
	}
	assert.Equal(t, 0, e.entryCount(w), "refused deposits write nothing")

	en, err := e.deposit(w, 5000, "dep-ok")
	require.NoError(t, err)
	assert.Equal(t, "deposit", en.Type)
	assert.Equal(t, int64(5000), en.Amount)
	assert.Equal(t, int64(5000), en.BalanceAfter)
	assert.Equal(t, w, en.WalletID)
	assert.Equal(t, "dep-ok", en.Key)
	assert.NotZero(t, en.ID)
	assert.False(t, en.CreatedAt.IsZero())
	assert.Equal(t, wallet.Balance{Total: 5000, Held: 0, Available: 5000}, e.balance(w))
}

func TestDeposit_MissingKeyRefused(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()
	_, err := e.deposit(w, 100, "")
	require.ErrorIs(t, err, wallet.ErrMissingKey)
	_, err = e.deduct(w, 100, "  ")
	require.ErrorIs(t, err, wallet.ErrMissingKey)
}

func TestDeposit_UnknownWallet(t *testing.T) {
	e := newEnv(t)
	_, err := e.deposit(uuid.New(), 100, "dep-unknown")
	require.ErrorIs(t, err, wallet.ErrWalletNotFound)
}

func TestDeposit_BalanceOverflowRefused(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()
	_, err := e.deposit(w, math.MaxInt64, "dep-max")
	require.NoError(t, err)
	_, err = e.deposit(w, 1, "dep-one-more")
	require.ErrorIs(t, err, wallet.ErrBalanceOverflow)
	_, err = e.adjust(w, 1, "adj-one-more")
	require.ErrorIs(t, err, wallet.ErrBalanceOverflow)
	assert.Equal(t, int64(math.MaxInt64), e.balance(w).Total)
}

func TestDeduct_InsufficientFunds(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()
	e.mustDeposit(w, 1000)

	_, err := e.deduct(w, 1001, "ded-too-much")
	require.ErrorIs(t, err, wallet.ErrInsufficientFunds)
	assert.Equal(t, 1, e.entryCount(w), "a refused deduction writes nothing")
	assert.Equal(t, int64(1000), e.balance(w).Total)

	for _, amount := range []int64{0, -10} {
		_, err = e.deduct(w, amount, fmt.Sprintf("ded-bad-%d", amount))
		require.ErrorIs(t, err, wallet.ErrInvalidAmount)
	}

	en, err := e.deduct(w, 1000, "ded-all")
	require.NoError(t, err)
	assert.Equal(t, "charge", en.Type)
	assert.Equal(t, int64(-1000), en.Amount)
	assert.Equal(t, int64(0), en.BalanceAfter)
	assert.Equal(t, wallet.Balance{}, e.balance(w))
}

func TestDeduct_LimitedByAvailable(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	e.mustDeposit(w, 1000)
	_, err := e.placeHold(w, 600, e.session(u), "hold-1")
	require.NoError(t, err)

	_, err = e.deduct(w, 401, "ded-held-money")
	require.ErrorIs(t, err, wallet.ErrInsufficientFunds, "held money is spent only through DeductAgainstHold")
	_, err = e.deduct(w, 400, "ded-free-money")
	require.NoError(t, err)
	assert.Equal(t, wallet.Balance{Total: 600, Held: 600, Available: 0}, e.balance(w))
}

func TestRefund_CreditsTheWallet(t *testing.T) {
	// The schema requires refund entries to be positive (credits, e.g. money
	// returned to the wallet after an overcharge); see the report.
	e := newEnv(t)
	_, w := e.customer()
	for _, amount := range []int64{0, -300} {
		_, err := e.refund(w, amount, fmt.Sprintf("ref-bad-%d", amount))
		require.ErrorIs(t, err, wallet.ErrInvalidAmount)
	}
	en, err := e.refund(w, 300, "ref-ok")
	require.NoError(t, err)
	assert.Equal(t, "refund", en.Type)
	assert.Equal(t, int64(300), en.Amount)
	assert.Equal(t, int64(300), en.BalanceAfter)
}

func TestIdempotentEntry_SameKeyReturnsSameEntry(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()

	first, err := e.deposit(w, 1000, "payment:abc:credit")
	require.NoError(t, err)
	second, err := e.deposit(w, 1000, "payment:abc:credit")
	require.NoError(t, err)
	assert.Equal(t, first, second, "the original entry comes back")
	assert.Equal(t, 1, e.entryCount(w), "second call writes nothing")
	assert.Equal(t, int64(1000), e.balance(w).Total)

	d1, err := e.deduct(w, 300, "session:x:cost:1")
	require.NoError(t, err)
	// Even when the balance could no longer cover it, a replay returns the original.
	_, err = e.deduct(w, 700, "drain")
	require.NoError(t, err)
	d2, err := e.deduct(w, 300, "session:x:cost:1")
	require.NoError(t, err)
	assert.Equal(t, d1, d2)
	assert.Equal(t, 3, e.entryCount(w))
	require.NoError(t, e.svc.Verify(e.ctx, w))
}

func TestIdempotentEntry_ConflictingReuseRefused(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()
	_, other := e.customer()
	e.mustDeposit(other, 5000)
	_, err := e.deposit(w, 1000, "k1")
	require.NoError(t, err)
	before := e.totalEntries()

	_, err = e.deposit(w, 999, "k1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "different amount")
	_, err = e.deposit(other, 1000, "k1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "different wallet")
	_, err = e.refund(w, 1000, "k1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "different type")
	_, err = e.deduct(w, 1000, "k1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "different type and sign")
	_, err = e.adjust(w, 1000, "k1")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict, "adjustment with a deposit's key")

	assert.Equal(t, before, e.totalEntries(), "nothing written")
	assert.Equal(t, int64(1000), e.balance(w).Total)
	assert.Equal(t, int64(5000), e.balance(other).Total)
}

func TestIdempotentEntry_ConcurrentSameKey(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()

	const n = 20
	var wg sync.WaitGroup
	entries := make([]wallet.Entry, n)
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() { entries[i], errs[i] = e.deposit(w, 2500, "payment:race:credit") })
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, entries[0], entries[i])
	}
	assert.Equal(t, 1, e.entryCount(w), "exactly one ledger row")
	assert.Equal(t, int64(2500), e.balance(w).Total)
}

func TestIdempotentEntry_ConcurrentSameKeyDifferentWallets(t *testing.T) {
	e := newEnv(t)
	const n = 10
	wallets := make([]uuid.UUID, n)
	for i := range n {
		_, wallets[i] = e.customer()
	}
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() { _, errs[i] = e.deposit(wallets[i], 100, "shared-key") })
	}
	wg.Wait()
	ok, conflicts := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, wallet.ErrIdempotencyConflict):
			conflicts++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	assert.Equal(t, 1, ok)
	assert.Equal(t, n-1, conflicts)
	assert.Equal(t, 1, e.totalEntries())
	var total int64
	for _, w := range wallets {
		total += e.balance(w).Total
	}
	assert.Equal(t, int64(100), total, "only the winner's wallet was credited")
}

func TestLedgerSumEqualsBalance(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	rng := rand.New(rand.NewPCG(6, 2026))
	var holds []uuid.UUID
	var entries []int64

	for i := range 200 {
		key := fmt.Sprintf("op-%d", i)
		amount := rng.Int64N(3000) + 1
		var err error
		var en wallet.Entry
		switch rng.IntN(7) {
		case 0, 1:
			en, err = e.deposit(w, amount, key)
		case 2:
			en, err = e.deduct(w, amount, key)
		case 3:
			en, err = e.adjust(w, amount-1500, key)
			if amount == 1500 {
				require.ErrorIs(t, err, wallet.ErrInvalidAmount)
				continue
			}
		case 4:
			var h wallet.Hold
			h, err = e.placeHold(w, amount, e.session(u), key)
			if err == nil {
				holds = append(holds, h.ID)
			}
		case 5:
			if len(holds) > 0 {
				_, en, err = e.deductAgainstHold(holds[rng.IntN(len(holds))], amount, key)
				if errors.Is(err, wallet.ErrHoldReleased) {
					err = nil
				}
			}
		case 6:
			if len(entries) > 0 && rng.IntN(2) == 0 {
				en, err = e.reverse(entries[rng.IntN(len(entries))], key)
				if errors.Is(err, wallet.ErrAlreadyReversed) || errors.Is(err, wallet.ErrCannotReverseReversal) {
					err = nil
				}
			} else if len(holds) > 0 {
				err = e.releaseHold(holds[rng.IntN(len(holds))])
			}
		}
		if errors.Is(err, wallet.ErrInsufficientFunds) {
			err = nil
		}
		require.NoError(t, err, "op %d", i)
		if en.ID != 0 {
			entries = append(entries, en.ID)
		}
		require.NoError(t, e.svc.Verify(e.ctx, w), "after op %d", i)
		b := e.balance(w)
		require.GreaterOrEqual(t, b.Total, int64(0))
		require.GreaterOrEqual(t, b.Available, int64(0))
	}
	require.Greater(t, len(entries), 50, "the random walk exercised the ledger")
}

func TestVerify_DetectsMismatch(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()
	e.mustDeposit(w, 1000)
	require.NoError(t, e.svc.Verify(e.ctx, w))

	_, err := e.pool.Exec(e.ctx, `UPDATE wallets SET balance = 1001 WHERE id = $1`, w)
	require.NoError(t, err)
	require.ErrorIs(t, e.svc.Verify(e.ctx, w), wallet.ErrLedgerMismatch)
	require.ErrorIs(t, e.svc.Verify(e.ctx, uuid.New()), wallet.ErrWalletNotFound)
}

func TestConcurrentDeductions_NeverNegative(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()
	e.mustDeposit(w, 1000)

	const n = 50
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() { _, errs[i] = e.deduct(w, 30, fmt.Sprintf("tick-%d", i)) })
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		require.ErrorIs(t, err, wallet.ErrInsufficientFunds)
	}
	assert.Equal(t, 33, ok, "1000 / 30 = 33 deductions fit")
	assert.Equal(t, int64(10), e.balance(w).Total)
	require.NoError(t, e.svc.Verify(e.ctx, w))
}

func TestAdjust_Limits(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	e.mustDeposit(w, 1000)
	h, err := e.placeHold(w, 800, e.session(u), "hold-adj")
	require.NoError(t, err)

	_, err = e.adjust(w, 0, "adj-zero")
	require.ErrorIs(t, err, wallet.ErrInvalidAmount)
	_, err = e.adjust(w, -1001, "adj-below-zero")
	require.ErrorIs(t, err, wallet.ErrInsufficientFunds, "never below zero")

	// A staff debit may not take money held for a session: at most what is
	// available (200 here), with no way around it.
	_, err = e.adjust(w, -201, "adj-into-held")
	require.ErrorIs(t, err, wallet.ErrInsufficientFunds, "held money is not staff's to take")
	assert.Equal(t, wallet.Balance{Total: 1000, Held: 800, Available: 200}, e.balance(w))
	en, err := e.adjust(w, -200, "adj-available")
	require.NoError(t, err)
	assert.Equal(t, "adjustment", en.Type)
	assert.Equal(t, int64(-200), en.Amount)
	assert.Equal(t, int64(800), en.BalanceAfter)

	en, err = e.adjust(w, 50, "adj-up")
	require.NoError(t, err)
	assert.Equal(t, int64(850), en.BalanceAfter)

	// Replaying the debit returns the original, though 200 is no longer available.
	en, err = e.adjust(w, -200, "adj-available")
	require.NoError(t, err)
	assert.Equal(t, int64(800), en.BalanceAfter)

	// The session can still use all of its hold.
	taken, _, err := e.deductAgainstHold(h.ID, 800, "dah-whole-hold")
	require.NoError(t, err)
	assert.Equal(t, int64(800), taken)
	require.NoError(t, e.svc.Verify(e.ctx, w))
}

func TestReverse_MirrorEntry(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	sessionID := e.session(u)
	e.mustDeposit(w, 1000)
	var charge wallet.Entry
	require.NoError(t, e.tx(func(tx pgx.Tx) error {
		var err error
		charge, err = e.svc.Deduct(e.ctx, tx, w, 300, "session:s:cost:1", wallet.Ref{SessionID: &sessionID, Note: "charging"})
		return err
	}))

	rev, err := e.reverse(charge.ID, "reverse:charge")
	require.NoError(t, err)
	assert.Equal(t, "reversal", rev.Type)
	assert.Equal(t, int64(300), rev.Amount, "mirror of -300")
	assert.Equal(t, int64(1000), rev.BalanceAfter)
	require.NotNil(t, rev.ReversesEntryID)
	assert.Equal(t, charge.ID, *rev.ReversesEntryID)
	assert.Equal(t, w, rev.WalletID)

	var target *int64
	var sess *uuid.UUID
	require.NoError(t, e.pool.QueryRow(e.ctx,
		`SELECT reverses_entry_id, session_id FROM wallet_ledger_entries WHERE id = $1`, rev.ID).Scan(&target, &sess))
	require.NotNil(t, target)
	assert.Equal(t, charge.ID, *target, "tied to its target")
	require.NotNil(t, sess)
	assert.Equal(t, sessionID, *sess, "carries the target's session")

	again, err := e.reverse(charge.ID, "reverse:charge")
	require.NoError(t, err)
	assert.Equal(t, rev, again, "same key: the original reversal")

	_, err = e.reverse(charge.ID, "reverse:charge:again")
	require.ErrorIs(t, err, wallet.ErrAlreadyReversed)
	_, err = e.reverse(rev.ID, "reverse:the-reversal")
	require.ErrorIs(t, err, wallet.ErrCannotReverseReversal)
	_, err = e.reverse(999999, "reverse:unknown")
	require.ErrorIs(t, err, wallet.ErrEntryNotFound)

	assert.Equal(t, 3, e.entryCount(w))
	require.NoError(t, e.svc.Verify(e.ctx, w))
}

func TestReverse_DepositBelowZeroRefused(t *testing.T) {
	e := newEnv(t)
	_, w := e.customer()
	dep := e.mustDeposit(w, 1000)
	_, err := e.deduct(w, 800, "spend")
	require.NoError(t, err)

	_, err = e.reverse(dep.ID, "reverse:deposit")
	require.ErrorIs(t, err, wallet.ErrInsufficientFunds)
	assert.Equal(t, int64(200), e.balance(w).Total)

	// A reversal key reused for another purpose conflicts.
	_, err = e.deposit(w, 800, "top-up-again")
	require.NoError(t, err)
	rev, err := e.reverse(dep.ID, "reverse:deposit")
	require.NoError(t, err)
	assert.Equal(t, int64(-1000), rev.Amount)
	_, err = e.deposit(w, 1000, "reverse:deposit")
	require.ErrorIs(t, err, wallet.ErrIdempotencyConflict)
	require.NoError(t, e.svc.Verify(e.ctx, w))
}

func TestWalletFor(t *testing.T) {
	e := newEnv(t)
	u, w := e.customer()
	got, err := wallet.WalletFor(e.ctx, e.pool, u)
	require.NoError(t, err)
	assert.Equal(t, w, got)
	_, err = wallet.WalletFor(e.ctx, e.pool, uuid.New())
	require.ErrorIs(t, err, wallet.ErrWalletNotFound)
}
