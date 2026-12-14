package wallet_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/wallet"
)

func (e *env) pinState(userID uuid.UUID) (hash *string, attempts int, locked bool) {
	e.t.Helper()
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`SELECT pin_hash, pin_failed_attempts, pin_locked_at IS NOT NULL FROM customer_profiles WHERE user_id = $1`,
		userID).Scan(&hash, &attempts, &locked))
	return hash, attempts, locked
}

func (e *env) unlock(userID uuid.UUID) {
	e.t.Helper()
	require.NoError(e.t, e.tx(func(tx pgx.Tx) error { return e.svc.UnlockPIN(e.ctx, tx, userID) }))
}

func TestPinMustBeFourDigits(t *testing.T) {
	e := newEnv(t)
	u, _ := e.customer()
	for _, bad := range []string{"", "123", "12345", "abcd", "12a4", " 1234", "1234 ", "１２３４", "١٢٣٤", "-123", "12.4"} {
		require.ErrorIs(t, e.svc.SetPIN(e.ctx, u, bad), wallet.ErrPINFormat, "%q", bad)
	}
	hash, _, _ := e.pinState(u)
	assert.Nil(t, hash, "nothing stored for a refused PIN")

	require.NoError(t, e.svc.SetPIN(e.ctx, u, "0000"))
	hash, _, _ = e.pinState(u)
	require.NotNil(t, hash)
	assert.NotContains(t, *hash, "0000")
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(*hash), []byte("0000")), "stored as bcrypt")

	other, _ := e.customer()
	_, err := e.svc.ChangePIN(e.ctx, other, "1234", "12")
	require.ErrorIs(t, err, wallet.ErrPINFormat, "the new PIN is checked too")
}

func TestPIN_DefaultBcryptCost12(t *testing.T) {
	e := newEnv(t)
	svc, err := wallet.NewService(wallet.Options{Pool: e.pool})
	require.NoError(t, err)
	u, _ := e.customer()
	require.NoError(t, svc.SetPIN(e.ctx, u, "4321"))
	hash, _, _ := e.pinState(u)
	cost, err := bcrypt.Cost([]byte(*hash))
	require.NoError(t, err)
	assert.Equal(t, 12, cost)

	_, err = wallet.NewService(wallet.Options{Pool: e.pool, BcryptCost: 99})
	require.Error(t, err)
	_, err = wallet.NewService(wallet.Options{})
	require.Error(t, err, "a pool is required")
}

func TestPinLockout(t *testing.T) {
	e := newEnv(t)
	u, _ := e.customer()
	require.NoError(t, e.svc.SetPIN(e.ctx, u, "1234"))

	left, err := e.svc.VerifyPIN(e.ctx, u, "1234")
	require.NoError(t, err)
	assert.Equal(t, 3, left)

	left, err = e.svc.VerifyPIN(e.ctx, u, "1111")
	require.ErrorIs(t, err, wallet.ErrWrongPIN)
	assert.Equal(t, 2, left)
	left, err = e.svc.VerifyPIN(e.ctx, u, "2222")
	require.ErrorIs(t, err, wallet.ErrWrongPIN)
	assert.Equal(t, 1, left)
	left, err = e.svc.VerifyPIN(e.ctx, u, "3333")
	require.ErrorIs(t, err, wallet.ErrPinLocked, "the third wrong PIN locks")
	assert.Equal(t, 0, left)
	_, attempts, locked := e.pinState(u)
	assert.Equal(t, 3, attempts)
	assert.True(t, locked)

	left, err = e.svc.VerifyPIN(e.ctx, u, "1234")
	require.ErrorIs(t, err, wallet.ErrPinLocked, "the correct PIN is refused while locked")
	assert.Equal(t, 0, left)
	_, attempts, _ = e.pinState(u)
	assert.Equal(t, 3, attempts, "attempts while locked are not counted further")

	e.unlock(u)
	_, attempts, locked = e.pinState(u)
	assert.Zero(t, attempts)
	assert.False(t, locked)
	left, err = e.svc.VerifyPIN(e.ctx, u, "1234")
	require.NoError(t, err)
	assert.Equal(t, 3, left)
}

func TestVerifyPIN_SuccessResetsCounter(t *testing.T) {
	e := newEnv(t)
	u, _ := e.customer()
	require.NoError(t, e.svc.SetPIN(e.ctx, u, "1234"))
	_, err := e.svc.VerifyPIN(e.ctx, u, "0000")
	require.ErrorIs(t, err, wallet.ErrWrongPIN)
	_, err = e.svc.VerifyPIN(e.ctx, u, "0000")
	require.ErrorIs(t, err, wallet.ErrWrongPIN)
	_, err = e.svc.VerifyPIN(e.ctx, u, "1234")
	require.NoError(t, err)
	_, attempts, _ := e.pinState(u)
	assert.Zero(t, attempts)
	left, err := e.svc.VerifyPIN(e.ctx, u, "0000")
	require.ErrorIs(t, err, wallet.ErrWrongPIN)
	assert.Equal(t, 2, left, "the count started over")
}

func TestVerifyPIN_NoPIN(t *testing.T) {
	e := newEnv(t)
	u, _ := e.customer()
	_, err := e.svc.VerifyPIN(e.ctx, u, "1234")
	require.ErrorIs(t, err, wallet.ErrNoPIN)
	_, err = e.svc.VerifyPIN(e.ctx, uuid.New(), "1234")
	require.ErrorIs(t, err, wallet.ErrNoPIN, "an unknown user looks the same as one without a PIN")

	// A malformed guess is refused before any lookup and is not counted.
	require.NoError(t, e.svc.SetPIN(e.ctx, u, "1234"))
	_, err = e.svc.VerifyPIN(e.ctx, u, "12")
	require.ErrorIs(t, err, wallet.ErrPINFormat)
	_, attempts, _ := e.pinState(u)
	assert.Zero(t, attempts)
}

func TestSetPIN_OnlyTheFirstTime(t *testing.T) {
	e := newEnv(t)
	u, _ := e.customer()
	require.NoError(t, e.svc.SetPIN(e.ctx, u, "1234"))
	require.ErrorIs(t, e.svc.SetPIN(e.ctx, u, "9999"), wallet.ErrPINExists, "changing needs the current PIN")
	_, err := e.svc.VerifyPIN(e.ctx, u, "1234")
	require.NoError(t, err)
	require.ErrorIs(t, e.svc.SetPIN(e.ctx, uuid.New(), "1234"), wallet.ErrNoProfile)
}

func TestChangePIN_RequiresCurrent(t *testing.T) {
	e := newEnv(t)
	u, _ := e.customer()
	_, err := e.svc.ChangePIN(e.ctx, u, "1234", "5678")
	require.ErrorIs(t, err, wallet.ErrNoPIN)

	require.NoError(t, e.svc.SetPIN(e.ctx, u, "1234"))
	left, err := e.svc.ChangePIN(e.ctx, u, "0000", "5678")
	require.ErrorIs(t, err, wallet.ErrWrongPIN, "a wrong current PIN is a counted attempt")
	assert.Equal(t, 2, left)

	left, err = e.svc.ChangePIN(e.ctx, u, "1234", "5678")
	require.NoError(t, err)
	assert.Equal(t, 3, left)
	_, attempts, _ := e.pinState(u)
	assert.Zero(t, attempts)
	_, err = e.svc.VerifyPIN(e.ctx, u, "1234")
	require.ErrorIs(t, err, wallet.ErrWrongPIN)
	_, err = e.svc.VerifyPIN(e.ctx, u, "5678")
	require.NoError(t, err)

	// Lock it, then even the correct current PIN cannot change it.
	for range 3 {
		_, _ = e.svc.VerifyPIN(e.ctx, u, "0000")
	}
	_, err = e.svc.ChangePIN(e.ctx, u, "5678", "1111")
	require.ErrorIs(t, err, wallet.ErrPinLocked)
	_, err = e.svc.VerifyPIN(e.ctx, u, "1111")
	require.ErrorIs(t, err, wallet.ErrPinLocked)
	e.unlock(u)
	_, err = e.svc.VerifyPIN(e.ctx, u, "5678")
	require.NoError(t, err, "the locked change did not take")
}

func TestVerifyPIN_ConcurrentWrongGuesses(t *testing.T) {
	e := newEnv(t)
	u, _ := e.customer()
	require.NoError(t, e.svc.SetPIN(e.ctx, u, "1234"))

	const n = 12
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() { _, errs[i] = e.svc.VerifyPIN(e.ctx, u, "9999") })
	}
	wg.Wait()
	wrong, locked := 0, 0
	for _, err := range errs {
		switch {
		case errors.Is(err, wallet.ErrWrongPIN):
			wrong++
		case errors.Is(err, wallet.ErrPinLocked):
			locked++
		default:
			t.Fatalf("unexpected: %v", err)
		}
	}
	assert.Equal(t, 2, wrong, "only two guesses are answered 'wrong' before the lock")
	assert.Equal(t, n-2, locked)
	_, attempts, isLocked := e.pinState(u)
	assert.Equal(t, 3, attempts, "never more than 3 counted attempts")
	assert.True(t, isLocked)
}

func TestVerifyPIN_CorrectRacingWrongCannotBypassLock(t *testing.T) {
	for round := range 5 {
		e := newEnv(t)
		u, _ := e.customer()
		require.NoError(t, e.svc.SetPIN(e.ctx, u, "1234"))

		var wg sync.WaitGroup
		const wrongs = 6
		errs := make([]error, wrongs)
		var correctErr error
		for i := range wrongs {
			wg.Go(func() { _, errs[i] = e.svc.VerifyPIN(e.ctx, u, "9999") })
		}
		wg.Go(func() { _, correctErr = e.svc.VerifyPIN(e.ctx, u, "1234") })
		wg.Wait()

		// Serialised under the row lock, the correct guess either ran before
		// the lock (and reset the count) or was refused by it.
		if correctErr != nil {
			require.ErrorIs(t, correctErr, wallet.ErrPinLocked, "round %d", round)
		}
		wrong := 0
		for _, err := range errs {
			if errors.Is(err, wallet.ErrWrongPIN) {
				wrong++
			} else {
				require.ErrorIs(t, err, wallet.ErrPinLocked, "round %d", round)
			}
		}
		_, attempts, locked := e.pinState(u)
		assert.LessOrEqual(t, attempts, 3, "round %d", round)
		assert.LessOrEqual(t, wrong, 4, "at most 2 wrong answers on each side of one reset")
		if correctErr != nil {
			assert.True(t, locked)
			assert.Equal(t, 2, wrong, "the lock came first: only two wrong answers before it")
		}
		if locked {
			_, err := e.svc.VerifyPIN(e.ctx, u, "1234")
			require.ErrorIs(t, err, wallet.ErrPinLocked)
		}
	}
}
