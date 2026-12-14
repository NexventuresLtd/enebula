package payments_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/intouchpay/intouchpaytest"
)

// R78: a confirming poll never uses a gateway transaction id taken from the
// (unsigned) callback; a payment without a stored provider reference is
// confirmed only by a status read keyed on our reference alone.

// noRefPayment is a pending Airtel top-up the gateway accepted but whose
// answer was lost: no provider reference is stored.
func noRefPayment(t *testing.T, e *env, i *itp, userID uuid.UUID) payments.Payment {
	t.Helper()
	i.gw.DropAfterProcessing(1)
	p := e.startAirtel(userID, 5000)
	require.Equal(t, payments.StatusPending, p.Status)
	require.Empty(t, p.ProviderRef)
	return p
}

func (e *env) forged(i *itp, ref, gatewayID, code string) {
	e.t.Helper()
	_, err := e.svc.HandleWebhook(e.ctx, "intouchpay", http.Header{}, url.Values{"key": {i.secret}},
		intouchpaytest.Callback(ref, gatewayID, code))
	require.NoError(e.t, err)
}

func (e *env) assertUntouched(p payments.Payment, walletID uuid.UUID) {
	e.t.Helper()
	st, fc, ref := e.row(p.ID)
	assert.Equal(e.t, "pending", st)
	assert.Empty(e.t, fc)
	assert.Nil(e.t, ref, "no callback-supplied gateway id is ever stored")
	assert.Zero(e.t, e.balance(walletID))
	assert.Zero(e.t, e.count(`SELECT count(*) FROM payment_webhooks`), "nothing claimed")
	assert.Equal(e.t, 1, e.count(`SELECT count(*) FROM payment_attempts WHERE payment_id = $1`, p.ID), "no attempt noise")
	assert.Zero(e.t, e.count(`SELECT count(*) FROM notifications WHERE kind = 'alert'`), "no alert noise")
}

func TestCallback_ForgedFailedOnANoRefPaymentChangesNothing(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := noRefPayment(t, e, i, userID)
	i.gw.BlindWithoutTransactionID() // a request-id-only read answers 3100

	e.forged(i, p.Reference, "999999", "1005")
	e.forged(i, p.Reference, "", "1005")
	e.assertUntouched(p, walletID)

	// the genuine success is not blocked by a planted id (still unconfirmable
	// on a blind gateway: left to expiry and the staff alert)
	i.gw.Settle(p.Reference, "01")
	e.forged(i, p.Reference, i.gw.TransactionID(p.Reference), "01")
	e.assertUntouched(p, walletID)
}

func TestCallback_ForgedSuccessWithABogusGatewayIDNoCredit(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := noRefPayment(t, e, i, userID)
	e.forged(i, p.Reference, "999999", "01")
	e.assertUntouched(p, walletID)
}

func TestCallback_BlindGatewaySuccessClaimUnconfirmed(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := noRefPayment(t, e, i, userID)
	i.gw.BlindWithoutTransactionID()
	i.gw.Settle(p.Reference, "01")
	e.forged(i, p.Reference, i.gw.TransactionID(p.Reference), "01")
	e.assertUntouched(p, walletID)
}

// A gateway that looks a status up by transactionid alone would confirm any
// successful transaction a key-holder names: the poll must not name it.
func TestCallback_AnotherTransactionsIDNeverCredits(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	other := e.startAirtel(userID, 5000) // a small genuine top-up of the attacker
	i.gw.Settle(other.Reference, "01")
	p := noRefPayment(t, e, i, userID)
	i.gw.LookupByTransactionIDOnly()

	e.forged(i, p.Reference, i.gw.TransactionID(other.Reference), "01")
	st, _, ref := e.row(p.ID)
	assert.Equal(t, "pending", st)
	assert.Nil(t, ref)
	assert.Zero(t, e.balance(walletID))
	assert.Zero(t, e.deposits(p.ID))
}

// With a request-id-keyed read that works, a genuine success on a no-ref
// payment is still confirmed and credited; nothing from the callback is stored.
func TestCallback_NoRefPaymentConfirmedByOurReferenceAlone(t *testing.T) {
	opt, i := withIntouchPay(t, "k")
	e := newEnv(t, opt)
	userID, walletID := e.customer()
	p := noRefPayment(t, e, i, userID)
	i.gw.Settle(p.Reference, "01")
	e.forged(i, p.Reference, "999999", "01")
	assert.EqualValues(t, 5000, e.balance(walletID))
	_, _, ref := e.row(p.ID)
	assert.Nil(t, ref, "the callback's gateway id is not persisted")
	for _, r := range i.gw.Requests() {
		if r.Path == "/gettransactionstatus/" {
			assert.Equal(t, "", r.JSON["transactionid"], "polled by our reference alone")
		}
	}
}
