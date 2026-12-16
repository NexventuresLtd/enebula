package payments_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/simulator"
)

func TestSimulator_BothChannels(t *testing.T) {
	var sim *simulator.Provider
	e := newEnv(t, func(o *payments.Options) {
		sim = simulator.New(o.Clock, 5*time.Second)
		o.Providers = map[payments.Channel]payments.Provider{payments.ChannelMTNMoMo: sim, payments.ChannelAirtelMoney: sim}
	})
	userID, walletID := e.customer()
	mtn := e.start(userID, 5000, phoneMTN)
	airtel := e.startAirtel(userID, 6000)
	for _, p := range []payments.Payment{mtn, airtel} {
		assert.Equal(t, "simulator", p.Provider)
		assert.Equal(t, payments.StatusPending, p.Status)
	}
	e.clk.Advance(5 * time.Second)
	for _, p := range []payments.Payment{mtn, airtel} {
		got, err := e.svc.Get(e.ctx, userID, p.ID, true)
		require.NoError(t, err)
		assert.Equal(t, payments.StatusSuccessful, got.Status)
	}
	assert.EqualValues(t, 11000, e.balance(walletID))
	assert.Zero(t, e.posts())
}

// GET /payments/:id polls at most every PollEvery (20 s) for real providers;
// a provider may ask for a shorter interval (the simulator does).
func TestGetPayment_PollIntervalFromProvider(t *testing.T) {
	var sim *simulator.Provider
	e := newEnv(t, func(o *payments.Options) {
		sim = simulator.New(o.Clock, 2*time.Second)
		o.Providers = map[payments.Channel]payments.Provider{payments.ChannelMTNMoMo: sim}
	})
	userID, _ := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	got, err := e.svc.Get(e.ctx, userID, p.ID, true)
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, got.Status)

	e.clk.Advance(3 * time.Second)
	e.mr.FastForward(sim.PollInterval() + 100*time.Millisecond)
	got, err = e.svc.Get(e.ctx, userID, p.ID, true)
	require.NoError(t, err)
	assert.Equal(t, payments.StatusSuccessful, got.Status, "polled again after the simulator's short interval")
}

func TestAirtelWithNoProviderIsChannelUnavailable(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	_, err := e.svc.StartTopup(e.ctx, payments.StartTopupInput{UserID: userID, AmountRWF: 5000,
		Channel: payments.ChannelAirtelMoney, Phone: phoneAirtel, IdempotencyKey: uuid.NewString()})
	assert.ErrorIs(t, err, payments.ErrChannelUnavailable)
	assert.Zero(t, e.posts())
}
