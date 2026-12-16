package payments_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
)

func TestAdminSetsTheMinimumTopup(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	before, err := e.svc.MinTopup(e.ctx)
	require.NoError(t, err)

	require.NoError(t, e.svc.SetMinTopup(e.ctx, userID, 100))
	p := e.start(userID, 100, phoneMTN)
	assert.EqualValues(t, 100, p.AmountRWF)

	require.NoError(t, e.svc.SetMinTopup(e.ctx, userID, before+500))
	_, err = e.svc.StartTopup(e.ctx, payments.StartTopupInput{UserID: userID, AmountRWF: before, Channel: payments.ChannelMTNMoMo, Phone: phoneMTN, IdempotencyKey: uuid.NewString()})
	assert.ErrorIs(t, err, payments.ErrAmountTooLow)

	for _, bad := range []int64{0, -1, payments.MaxMinimumTopup + 1} {
		assert.Error(t, e.svc.SetMinTopup(e.ctx, userID, bad))
	}
}
