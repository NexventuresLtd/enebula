package wallet_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/wallet"
)

// ClearPIN (an admin reset) removes the PIN, the failed attempts and the
// lock, in the caller's transaction; the customer then sets a new PIN.
func TestClearPIN_ResetsHashAttemptsAndLock(t *testing.T) {
	e := newEnv(t)
	u, _ := e.customer()
	require.NoError(t, e.svc.SetPIN(e.ctx, u, "1234"))
	for range wallet.MaxPINAttempts {
		_, _ = e.svc.VerifyPIN(e.ctx, u, "0000")
	}
	_, _, locked := e.pinState(u)
	require.True(t, locked)

	// A rolled-back reset changes nothing.
	require.Error(t, e.tx(func(tx pgx.Tx) error {
		require.NoError(t, e.svc.ClearPIN(e.ctx, tx, u))
		return assert.AnError
	}))
	hash, _, locked := e.pinState(u)
	require.NotNil(t, hash)
	require.True(t, locked)

	require.NoError(t, e.tx(func(tx pgx.Tx) error { return e.svc.ClearPIN(e.ctx, tx, u) }))
	hash, attempts, locked := e.pinState(u)
	assert.Nil(t, hash)
	assert.Zero(t, attempts)
	assert.False(t, locked)
	st, err := e.svc.PINStatus(e.ctx, u)
	require.NoError(t, err)
	assert.Equal(t, wallet.PINStatus{}, st)

	require.NoError(t, e.svc.SetPIN(e.ctx, u, "5678"), "a new PIN can be set without the old one")
	left, err := e.svc.VerifyPIN(e.ctx, u, "5678")
	require.NoError(t, err)
	assert.Equal(t, wallet.MaxPINAttempts, left)
}

func TestClearPIN_UnknownUser(t *testing.T) {
	e := newEnv(t)
	err := e.tx(func(tx pgx.Tx) error { return e.svc.ClearPIN(e.ctx, tx, uuid.New()) })
	assert.ErrorIs(t, err, wallet.ErrNoProfile)
}
