package payments_test

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/intouchpay"
	"github.com/enebula/charge/internal/payments/intouchpay/intouchpaytest"
)

const phoneAirtel = "0728123456"

type itp struct {
	gw     *intouchpaytest.Server
	prov   *intouchpay.Provider
	secret string
}

// withIntouchPay registers an IntouchPay provider (fake gateway) for Airtel.
func withIntouchPay(t *testing.T, secret string) (envOpt, *itp) {
	t.Helper()
	gw := intouchpaytest.New(t)
	cfg := gw.Config()
	cfg.CallbackSecret = secret
	logs := zerolog.Nop()
	prov, err := intouchpay.New(cfg, nil, clock.Real, intouchpay.WithLogger(logs))
	require.NoError(t, err)
	return withProvider(payments.ChannelAirtelMoney, prov), &itp{gw: gw, prov: prov, secret: secret}
}

func (e *env) startAirtel(userID uuid.UUID, amount int64) payments.Payment {
	e.t.Helper()
	p, err := e.svc.StartTopup(e.ctx, payments.StartTopupInput{
		UserID: userID, AmountRWF: amount, Channel: payments.ChannelAirtelMoney, Phone: phoneAirtel, IdempotencyKey: uuid.NewString(),
	})
	require.NoError(e.t, err)
	return p
}

func (e *env) callback(i *itp, ref, code string) (bool, error) {
	e.t.Helper()
	q := url.Values{}
	if i.secret != "" {
		q.Set("key", i.secret)
	}
	return e.svc.HandleWebhook(e.ctx, "intouchpay", http.Header{}, q, intouchpaytest.Callback(ref, i.gw.TransactionID(ref), code))
}

func TestIntouchPay_AirtelTopupGoesToIntouchPay(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, _ := e.customer()
	p := e.startAirtel(userID, 5000)
	assert.Equal(t, payments.StatusPending, p.Status)
	assert.Equal(t, "intouchpay", p.Provider)
	assert.Equal(t, 1, i.gw.Count("/requestpayment/"))
	assert.Zero(t, e.posts(), "Airtel never goes to NexPay")
	assert.Equal(t, "250728123456", i.gw.Requests()[0].Form.Get("mobilephone"))
}

func TestIntouchPay_CallbackSuccessCreditsWallet(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := e.startAirtel(userID, 10000)
	i.gw.Settle(p.Reference, "01")
	dup, err := e.callback(i, p.Reference, "01")
	require.NoError(t, err)
	assert.False(t, dup)
	assert.EqualValues(t, 10000, e.balance(walletID))
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "successful", st)
}

func TestIntouchPay_CallbackIsIdempotent(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := e.startAirtel(userID, 8000)
	i.gw.Settle(p.Reference, "01")
	for n := range 3 { // duplicate deliveries
		dup, err := e.callback(i, p.Reference, "01")
		require.NoError(t, err)
		assert.Equal(t, n > 0, dup, "delivery %d", n)
	}
	// Credited exactly once.
	assert.EqualValues(t, 8000, e.balance(walletID))
	assert.Equal(t, 1, e.deposits(p.ID))
}

func TestIntouchPay_CallbackFailureMarksFailedNoCredit(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := e.startAirtel(userID, 5000)
	i.gw.Settle(p.Reference, "1005") // the gateway confirms the failure
	_, err := e.callback(i, p.Reference, "1005")
	require.NoError(t, err)
	assert.Zero(t, e.balance(walletID))
	st, fc, _ := e.row(p.ID)
	assert.Equal(t, "failed", st)
	assert.Equal(t, "insufficient_funds", fc)
}

func TestIntouchPay_ApplyCallbackUnknownRefReturnsNone(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.ApplyStatus(e.ctx, "MISSING", payments.StatusSuccessful, payments.ApplyEvidence{Source: payments.SourceWebhook})
	assert.ErrorIs(t, err, payments.ErrNotFound)
}

func TestIntouchPay_ApplyCallbackCreditsOnceThenGuards(t *testing.T) {
	opt, i := withIntouchPay(t, "")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := e.startAirtel(userID, 7000)
	_ = i
	e.apply(p.Reference, payments.StatusSuccessful, 0)
	// Second call (e.g. callback after a poll already settled it) is a no-op.
	e.apply(p.Reference, payments.StatusSuccessful, 0)
	assert.EqualValues(t, 7000, e.balance(walletID))
	// One deposit ledger row only.
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM wallet_ledger_entries WHERE wallet_id = $1`, walletID))
}

// The callback is not signed: a success claim is confirmed with a signed
// status poll before anything is credited.
func TestCallback_SuccessConfirmedByPollingBeforeCredit(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := e.startAirtel(userID, 5000)

	// the gateway still says pending: no credit, nothing claimed
	dup, err := e.callback(i, p.Reference, "01")
	require.NoError(t, err)
	assert.False(t, dup)
	assert.Zero(t, e.balance(walletID))
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "pending", st)
	assert.Equal(t, 1, i.gw.Count("/gettransactionstatus/"), "the claim was checked with the gateway")
	assert.Zero(t, e.count(`SELECT count(*) FROM payment_webhooks`), "an unconfirmed claim is not recorded")

	// the gateway cannot be reached: no credit either
	i.gw.DropNext(1)
	_, err = e.callback(i, p.Reference, "01")
	require.NoError(t, err)
	assert.Zero(t, e.balance(walletID))

	// the gateway says the payment failed: the claim is not applied
	i.gw.Settle(p.Reference, "1005")
	_, err = e.callback(i, p.Reference, "01")
	require.NoError(t, err)
	assert.Zero(t, e.balance(walletID))
	st, _, _ = e.row(p.ID)
	assert.Equal(t, "pending", st, "left for the reconciler's own read")

	// confirmed: credited once
	i.gw.Settle(p.Reference, "01")
	dup, err = e.callback(i, p.Reference, "01")
	require.NoError(t, err)
	assert.False(t, dup)
	assert.EqualValues(t, 5000, e.balance(walletID))

	// redelivery: a duplicate
	dup, err = e.callback(i, p.Reference, "01")
	require.NoError(t, err)
	assert.True(t, dup)
	assert.Equal(t, 1, e.deposits(p.ID))
	var eventID string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT event_id FROM payment_webhooks`).Scan(&eventID))
	assert.Equal(t, "intouchpay:"+p.Reference+":successful", eventID)
}

func TestCallback_PendingAcknowledgedWithoutEffect(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, _ := e.customer()
	p := e.startAirtel(userID, 5000)
	_, err := e.callback(i, p.Reference, "1000")
	require.NoError(t, err)
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "pending", st)
	assert.Zero(t, e.count(`SELECT count(*) FROM payment_webhooks`))
}

func TestCallback_WrongKeyNoCredit(t *testing.T) {
	opt, i := withIntouchPay(t, "right-key")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := e.startAirtel(userID, 5000)
	i.gw.Settle(p.Reference, "01")
	_, err := e.svc.HandleWebhook(e.ctx, "intouchpay", http.Header{}, url.Values{"key": {"wrong-key"}},
		intouchpaytest.Callback(p.Reference, "1", "01"))
	require.ErrorIs(t, err, payments.ErrWebhookUnauthorized)
	assert.Zero(t, e.balance(walletID))
	assert.Zero(t, i.gw.Count("/gettransactionstatus/"), "an unauthenticated delivery triggers no gateway call")
}

// Reconcile: an ambiguous IntouchPay submission is never re-sent blindly.
func TestReconcile_IntouchPayAmbiguousSubmissionNotSentTwice(t *testing.T) {
	opt, i := withIntouchPayResubmit(t)
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	i.gw.DropAfterProcessing(1) // the gateway created it; we never heard back
	p := e.startAirtel(userID, 5000)
	assert.Equal(t, payments.StatusPending, p.Status)
	assert.Empty(t, p.ProviderRef)

	e.clk.Advance(61 * time.Second)
	_, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, i.gw.Count("/requestpayment/"), "the gateway knew it: not re-requested")
	_, _, ref := e.row(p.ID)
	require.NotNil(t, ref)

	i.gw.Settle(p.Reference, "01")
	e.clk.Advance(61 * time.Second)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 5000, e.balance(walletID))
	assert.Equal(t, 1, i.gw.Count("/requestpayment/"))
}

func TestReconcile_IntouchPayNeverReceivedIsSent(t *testing.T) {
	opt, i := withIntouchPayResubmit(t)
	e := newEnv(t, opt)
	userID, _ := e.customer()
	i.gw.DropNext(1) // lost before the gateway saw it
	p := e.startAirtel(userID, 5000)
	e.clk.Advance(61 * time.Second)
	_, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, i.gw.Count("/requestpayment/"), "unknown to the gateway (3100): sent once")
	_, _, ref := e.row(p.ID)
	require.NotNil(t, ref)
}
