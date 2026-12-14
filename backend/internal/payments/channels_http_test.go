package payments_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/intouchpay/intouchpaytest"
	"github.com/enebula/charge/internal/payments/simulator"
)

func TestIntouchPay_CallbackHTTP(t *testing.T) {
	opt, i := withIntouchPay(t, "s3cr3t")
	a := newAPI(t, opt)
	userID, walletID := a.customer()
	p := a.startAirtel(userID, 6000)
	i.gw.Settle(p.Reference, "01")
	body := intouchpaytest.Callback(p.Reference, i.gw.TransactionID(p.Reference), "01")
	h := http.Header{"Content-Type": {"application/json"}}

	// secret guard: without or with a wrong key -> rejected, no credit
	r := a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay", h, body)
	assert.Equal(t, http.StatusUnauthorized, r.status)
	r = a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay?key=nope", h, body)
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "unauthorized", r.code())
	assert.Zero(t, a.balance(walletID))

	// with the key -> accepted (in the gateway's expected shape), credited
	r = a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay?key=s3cr3t", h, body)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.JSONEq(t, `{"message":"success","success":true,"request_id":"`+p.Reference+`"}`, string(r.raw))
	assert.EqualValues(t, 6000, a.balance(walletID))

	// unknown reference: still 200, so the gateway does not retry forever
	r = a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay?key=s3cr3t", h, intouchpaytest.Callback("NOPE", "", "01"))
	assert.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, true, r.body["success"])

	// missing reference: 400
	r = a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay?key=s3cr3t", h, []byte(`{"jsonpayload":{"responsecode":"01"}}`))
	assert.Equal(t, http.StatusBadRequest, r.status)

	logs := a.logs.String() + a.srvLogs.String()
	for _, secret := range []string{"s3cr3t", intouchpaytest.PartnerPassword, "728123456"} {
		assert.NotContains(t, logs, secret, "logs never carry the key, the password or the phone")
	}
}

func TestIntouchPay_CallbackUnknownRefStill200(t *testing.T) {
	opt, _ := withIntouchPay(t, "")
	a := newAPI(t, opt)
	r := a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay", nil, intouchpaytest.Callback("NOPE", "", "01"))
	assert.Equal(t, http.StatusOK, r.status)
}

func TestIntouchPay_CallbackMissingRef400(t *testing.T) {
	opt, _ := withIntouchPay(t, "")
	a := newAPI(t, opt)
	r := a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay", nil, []byte(`{"jsonpayload":{"responsecode":"01"}}`))
	assert.Equal(t, http.StatusBadRequest, r.status)
}

func TestIntouchPay_CallbackSecretGuard(t *testing.T) {
	opt, i := withIntouchPay(t, "s3cr3t")
	a := newAPI(t, opt)
	userID, walletID := a.customer()
	p := a.startAirtel(userID, 6000)
	i.gw.Settle(p.Reference, "01")
	body := intouchpaytest.Callback(p.Reference, "", "01")
	r := a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay", nil, body)
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Zero(t, a.balance(walletID))
	r = a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay?key=s3cr3t", nil, body)
	assert.Equal(t, http.StatusOK, r.status)
	assert.EqualValues(t, 6000, a.balance(walletID))
}

func TestTopupHTTP_AirtelNumberOnMTNRefused(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	a := newAPI(t, opt)
	tok, _ := a.signIn(randomPhone())
	r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k1", topupBody(5000, phoneAirtel))
	assert.Equal(t, http.StatusUnprocessableEntity, r.status)
	assert.Equal(t, "invalid_phone", r.code())
	r = a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k2",
		map[string]any{"amount": 5000, "channel": "airtel_money", "phone": phoneMTN})
	assert.Equal(t, http.StatusUnprocessableEntity, r.status, "an MTN number is refused for Airtel Money")
	assert.Equal(t, "invalid_phone", r.code())
	assert.Contains(t, r.body["error"].(map[string]any)["message"], "Airtel")
	assert.Zero(t, a.posts(), "nothing reached NexPay")
	assert.Empty(t, i.gw.Requests(), "nothing reached IntouchPay")

	r = a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k3",
		map[string]any{"amount": 5000, "channel": "airtel_money", "phone": phoneAirtel})
	assert.Equal(t, http.StatusCreated, r.status)
	assert.Zero(t, a.posts(), "Airtel never reaches NexPay")
}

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
