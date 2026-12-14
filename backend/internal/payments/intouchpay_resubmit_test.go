package payments_test

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/intouchpay"
	"github.com/enebula/charge/internal/payments/intouchpay/intouchpaytest"
)

// withIntouchPayResubmit is withIntouchPay with INTOUCHPAY_ALLOW_RESUBMIT on.
func withIntouchPayResubmit(t *testing.T) (envOpt, *itp) {
	t.Helper()
	gw := intouchpaytest.New(t)
	cfg := gw.Config()
	cfg.CallbackSecret = "k"
	cfg.AllowResubmit = true
	prov, err := intouchpay.New(cfg, nil, clock.Real, intouchpay.WithLogger(zerolog.Nop()))
	require.NoError(t, err)
	return withProvider(payments.ChannelAirtelMoney, prov), &itp{gw: gw, prov: prov, secret: "k"}
}

// R73 (a): by default an ambiguous IntouchPay submission is never re-sent,
// even when a status read by request id claims the transaction does not exist.
func TestReconcile_IntouchPayNeverResentByDefault(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	i.gw.BlindWithoutTransactionID() // 3100 for an existing payment when asked by request id
	i.gw.DropAfterProcessing(1)      // the gateway accepted it; we never heard back
	p := e.startAirtel(userID, 5000)
	require.Equal(t, payments.StatusPending, p.Status)

	for range 3 {
		e.clk.Advance(61 * time.Second)
		_, err := e.svc.Reconcile(e.ctx)
		require.NoError(t, err)
	}
	assert.Equal(t, 1, i.gw.Count("/requestpayment/"), "zero extra requestpayment calls")
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "pending", st)

	e.clk.Advance(30 * time.Minute)
	_, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st, fc, _ := e.row(p.ID)
	assert.Equal(t, "expired", st)
	assert.Equal(t, "unconfirmed", fc)
	assert.Equal(t, 1, e.alerts("payment_unconfirmed"))
	assert.Equal(t, 1, i.gw.Count("/requestpayment/"))

	// R78 (accepted consequence): this gateway cannot answer a read keyed on
	// our reference alone, so a late success callback cannot be confirmed: no
	// credit, the payment stays expired and staff settle it by hand from the
	// payment_unconfirmed alert. The callback's gateway id is never used.
	i.gw.Settle(p.Reference, "01")
	_, err = e.callback(i, p.Reference, "01")
	require.NoError(t, err)
	assert.Zero(t, e.balance(walletID))
	st, _, ref := e.row(p.ID)
	assert.Equal(t, "expired", st)
	assert.Nil(t, ref)
}

// R73 (b): with INTOUCHPAY_ALLOW_RESUBMIT, at most one extra requestpayment per
// payment across any number of runs, and 2400 (duplicate) leaves it pending.
func TestReconcile_IntouchPayAllowResubmitAtMostOnce(t *testing.T) {
	opt, i := withIntouchPayResubmit(t)
	e := newEnv(t, opt)
	userID, _ := e.customer()
	i.gw.BlindWithoutTransactionID()
	i.gw.DropAfterProcessing(1)
	p := e.startAirtel(userID, 5000)

	for range 5 {
		e.clk.Advance(61 * time.Second)
		_, err := e.svc.Reconcile(e.ctx)
		require.NoError(t, err)
		st, _, _ := e.row(p.ID)
		assert.Equal(t, "pending", st, "2400 duplicate is ambiguous: still pending")
	}
	assert.Equal(t, 2, i.gw.Count("/requestpayment/"), "the original plus at most one re-send")
	assert.Equal(t, 2, e.count(`SELECT count(*) FROM payment_attempts WHERE payment_id = $1`, p.ID),
		"no further attempt rows once the re-send limit is reached")
	assert.LessOrEqual(t, i.gw.Count("/gettransactionstatus/"), 1, "no probe once the limit is reached")
}

// R75: a FAILED callback is confirmed by polling like a success claim.
func TestCallback_ForgedFailedDoesNotEndAPendingPayment(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := e.startAirtel(userID, 5000)

	_, err := e.callback(i, p.Reference, "1005") // the gateway still says pending
	require.NoError(t, err)
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "pending", st, "an unconfirmed failure changes nothing")
	assert.Zero(t, e.count(`SELECT count(*) FROM payment_webhooks`), "nothing claimed: a redelivery re-polls")
	assert.Equal(t, 1, i.gw.Count("/gettransactionstatus/"))

	i.gw.Settle(p.Reference, "01") // the payer approved after all
	_, err = e.callback(i, p.Reference, "1005")
	require.NoError(t, err)
	st, _, _ = e.row(p.ID)
	assert.Equal(t, "pending", st, "the gateway does not report failed")
	_, err = e.callback(i, p.Reference, "01")
	require.NoError(t, err)
	assert.EqualValues(t, 5000, e.balance(walletID))
}

func TestCallback_NamingANexPayPaymentIsNotApplied(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK) // a NexPay (MTN) payment
	for _, code := range []string{"01", "1005"} {
		_, err := e.svc.HandleWebhook(e.ctx, "intouchpay", http.Header{}, url.Values{"key": {"k"}},
			intouchpaytest.Callback(p.Reference, "1", code))
		require.NoError(t, err)
	}
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "pending", st)
	assert.Zero(t, e.balance(walletID))
	assert.Equal(t, 1, e.alerts("provider_ref_mismatch"))
	assert.Zero(t, i.gw.Count("/gettransactionstatus/"), "another provider's payment is never polled at IntouchPay")
}

func TestCallback_FailedThenSuccessfulFollowsTheMonotonicRules(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()

	// within 24 h: a late approval credits once
	p := e.startAirtel(userID, 5000)
	i.gw.Settle(p.Reference, "1005")
	_, err := e.callback(i, p.Reference, "1005")
	require.NoError(t, err)
	st, fc, _ := e.row(p.ID)
	require.Equal(t, "failed", st)
	assert.Equal(t, "insufficient_funds", fc)
	e.clk.Advance(2 * time.Hour)
	i.gw.Settle(p.Reference, "01")
	for range 2 {
		_, err = e.callback(i, p.Reference, "01")
		require.NoError(t, err)
	}
	st, _, _ = e.row(p.ID)
	assert.Equal(t, "successful", st)
	assert.Equal(t, 1, e.deposits(p.ID))
	assert.EqualValues(t, 5000, e.balance(walletID))

	// after 24 h: not credited; staff alerted
	q := e.startAirtel(userID, 6000)
	i.gw.Settle(q.Reference, "1005")
	_, err = e.callback(i, q.Reference, "1005")
	require.NoError(t, err)
	e.clk.Advance(25 * time.Hour)
	i.gw.Settle(q.Reference, "01")
	_, err = e.callback(i, q.Reference, "01")
	require.NoError(t, err)
	st, _, _ = e.row(q.ID)
	assert.Equal(t, "failed", st)
	assert.Zero(t, e.deposits(q.ID))
	assert.EqualValues(t, 5000, e.balance(walletID))
	assert.Equal(t, 1, e.alerts("late_approval_outside_window"))
}

func TestTopupHTTP_ChannelUnavailableMessageIsNeutral(t *testing.T) {
	a := newAPI(t)
	tok, _ := a.signIn(randomPhone())
	r := a.do(http.MethodPost, "/api/v1/payments/topups", tok, "k",
		map[string]any{"amount": 5000, "channel": "airtel_money", "phone": phoneAirtel})
	require.Equal(t, http.StatusUnprocessableEntity, r.status)
	assert.Equal(t, "channel_unavailable", r.code())
	assert.Equal(t, "This payment channel is currently unavailable.", r.body["error"].(map[string]any)["message"])
}
