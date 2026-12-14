package payments_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/nexpay"
)

func TestWebhook_DuplicateAckedNotReapplied(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	h, body := e.fake.SignedWebhook("", e.settle(p.Reference, ""))
	dup, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	assert.False(t, dup)
	assert.EqualValues(t, 5000, e.balance(walletID))

	// A refund then arrives, then the success event is redelivered: the
	// duplicate must not re-credit.
	dup, err = e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	assert.True(t, dup)
	assert.Equal(t, 1, e.deposits(p.ID))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM payment_webhooks`))
	var outcome string
	var linked bool
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT outcome, payment_id = $1 FROM payment_webhooks`, p.ID).Scan(&outcome, &linked))
	assert.Equal(t, "applied", outcome)
	assert.True(t, linked)
}

func TestWebhook_BadSignature401(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	h, body := e.fake.SignedWebhook("", e.settle(p.Reference, ""))
	tampered := []byte(string(body[:len(body)-1]) + " }")
	_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, tampered)
	require.ErrorIs(t, err, payments.ErrWebhookUnauthorized)
	h.Set("X-NexPay-Signature", "bm90IGEgc2lnbmF0dXJl")
	_, err = e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.ErrorIs(t, err, payments.ErrWebhookUnauthorized)
	h.Del("X-NexPay-Signature")
	_, err = e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.ErrorIs(t, err, payments.ErrWebhookUnauthorized)
	assert.Zero(t, e.balance(walletID))
	assert.Zero(t, e.count(`SELECT count(*) FROM payment_webhooks`), "nothing recorded before verification")
}

func TestWebhook_StaleTimestamp401(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	h, body := e.fake.SignedWebhook("", e.settle(p.Reference, ""))
	for _, off := range []time.Duration{-301 * time.Second, 301 * time.Second} {
		ts := strconv.FormatInt(time.Now().Add(off).Unix(), 10)
		h.Set("X-NexPay-Timestamp", ts)
		h.Set("X-NexPay-Signature", e.fake.SignWebhookBody(ts, body)) // correctly signed, but stale
		_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
		require.ErrorIs(t, err, payments.ErrWebhookUnauthorized, off)
	}
	assert.Zero(t, e.balance(walletID))
}

func TestWebhook_EventIdHeaderMismatch400(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	h, body := e.fake.SignedWebhook("", e.settle(p.Reference, ""))
	h.Set("X-NexPay-Event-Id", "5f0c8a52-0000-4000-8000-000000000000")
	_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.ErrorIs(t, err, payments.ErrWebhookMalformed)
	h.Del("X-NexPay-Event-Id")
	_, err = e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.ErrorIs(t, err, payments.ErrWebhookMalformed)
	assert.Zero(t, e.balance(walletID))
}

// signed builds a delivery with a hand-written envelope.
func (e *env) signed(eventID string, env map[string]any) (http.Header, []byte) {
	e.t.Helper()
	body, err := json.Marshal(env)
	require.NoError(e.t, err)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	h := http.Header{}
	h.Set("X-NexPay-Event-Id", eventID)
	h.Set("X-NexPay-Timestamp", ts)
	h.Set("X-NexPay-Signature", e.fake.SignWebhookBody(ts, body))
	return h, body
}

func TestWebhook_MalformedSignedBodies400(t *testing.T) {
	e := newEnv(t)
	for name, env := range map[string]map[string]any{
		"no data":      {"id": "evt-1", "type": "payment.succeeded"},
		"no reference": {"id": "evt-1", "type": "payment.succeeded", "data": map[string]any{"id": "tx", "status": "SUCCESSFUL", "amount": 5000}},
		"bad amount":   {"id": "evt-1", "type": "payment.succeeded", "data": map[string]any{"id": "tx", "reference": "EBC-AAAAAAAAAA", "status": "SUCCESSFUL", "amount": "lots"}},
	} {
		h, body := e.signed("evt-1", env)
		_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
		require.ErrorIs(t, err, payments.ErrWebhookMalformed, name)
	}
	h, _ := e.signed("evt-1", map[string]any{})
	raw := []byte("not json")
	h.Set("X-NexPay-Signature", e.fake.SignWebhookBody(h.Get("X-NexPay-Timestamp"), raw))
	_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, raw)
	require.ErrorIs(t, err, payments.ErrWebhookMalformed)
}

func TestWebhook_EventIdsAreOpaque(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	tx := e.settle(p.Reference, "")
	h, body := e.signed("opaque:42", map[string]any{"id": "opaque:42", "type": "payment.succeeded",
		"data": map[string]any{"id": tx.ID, "type": "collection", "reference": tx.Reference, "status": "SUCCESSFUL", "amount": 5000}})
	dup, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	assert.False(t, dup)
	assert.EqualValues(t, 5000, e.balance(walletID))
}

func TestWebhook_UnknownReferenceAckedNoEffect(t *testing.T) {
	e := newEnv(t)
	h, body := e.fake.SignedWebhook("", nexpay.Transaction{ID: "tx-unknown", Reference: "EBC-ZZZZZZZZZZ", Status: "SUCCESSFUL", Amount: 5000})
	dup, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	assert.False(t, dup)
	var outcome string
	var pid *string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT outcome, payment_id::text FROM payment_webhooks`).Scan(&outcome, &pid))
	assert.Equal(t, "unknown_reference", outcome, "recorded, so a later investigation can find it")
	assert.Nil(t, pid)
	assert.Zero(t, e.count(`SELECT count(*) FROM wallet_ledger_entries`))
}

func TestWebhook_PingAndOtherTypesAcked(t *testing.T) {
	e := newEnv(t)
	for _, typ := range []string{"ping", "payout.succeeded"} {
		h, body := e.fake.SignedWebhook(typ, nexpay.Transaction{ID: "x", Reference: "EBC-ZZZZZZZZZZ", Status: "SUCCESSFUL"})
		dup, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
		require.NoError(t, err, typ)
		assert.False(t, dup)
	}
	// a payment event about a payout (data.type) is not ours either
	h, body := e.signed("evt-p", map[string]any{"id": "evt-p", "type": "payment.succeeded",
		"data": map[string]any{"id": "x", "type": "payout", "reference": "EBC-ZZZZZZZZZZ", "status": "SUCCESSFUL", "amount": 5000}})
	_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	assert.Zero(t, e.count(`SELECT count(*) FROM payment_webhooks`))
}

func TestWebhook_UnknownProvider(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.HandleWebhook(e.ctx, "intouchpay", http.Header{}, nil, []byte(`{}`))
	require.ErrorIs(t, err, payments.ErrNotFound)
}

func TestWebhook_LateExpiredAfterSuccessIgnored(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	h, body := e.fake.SignedWebhook("", e.settle(p.Reference, ""))
	_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	h, body = e.fake.SignedWebhook("", e.settle(p.Reference, "EXPIRED"))
	_, err = e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err)
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "successful", st)
	assert.EqualValues(t, 5000, e.balance(walletID))
}

func TestWebhook_ProviderRefMismatchNotApplied(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	h, body := e.fake.SignedWebhook("", nexpay.Transaction{ID: "someone-elses-tx", Reference: p.Reference, Status: "SUCCESSFUL", Amount: 5000})
	_, err := e.svc.HandleWebhook(e.ctx, "nexpay", h, nil, body)
	require.NoError(t, err, "acknowledged: redelivery would not change it")
	assert.Zero(t, e.balance(walletID))
	assert.Equal(t, 1, e.alerts("provider_ref_mismatch"))
}

// The whole flow: a top-up, NexPay settles it, the webhook is delivered 5
// times at once while the GET poll and the reconciler race it.
func TestFlow_CreditedExactlyOnceUnderRacingDeliveries(t *testing.T) {
	e := newEnv(t, withoutRedis())
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	tx := e.settle(p.Reference, "")
	h, body := e.fake.SignedWebhook("", tx)
	e.clk.Advance(61 * time.Second)

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	dups := make(chan bool, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dup, err := e.svc.HandleWebhook(e.ctx, "nexpay", h.Clone(), nil, body)
			dups <- dup
			errs <- err
		}()
	}
	for range 3 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := e.svc.Get(e.ctx, userID, p.ID, true)
			errs <- err
		}()
		go func() {
			defer wg.Done()
			_, err := e.svc.Reconcile(e.ctx)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	close(dups)
	for err := range errs {
		require.NoError(t, err)
	}
	fresh := 0
	for d := range dups {
		if !d {
			fresh++
		}
	}
	assert.Equal(t, 1, fresh, "one delivery claims the event; the rest are duplicates")
	assert.Equal(t, 1, e.deposits(p.ID))
	assert.EqualValues(t, 5000, e.balance(walletID))
	require.NoError(t, e.wallet.Verify(e.ctx, walletID))
}

func TestParseWebhook_SignedByTheFake(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	p := e.start(userID, 5000, phoneExpires)
	tx := e.settle(p.Reference, "")
	h, body := e.fake.SignedWebhook("", tx)
	ev, err := e.prov.ParseWebhook(e.ctx, h, nil, body)
	require.NoError(t, err)
	assert.Equal(t, h.Get("X-NexPay-Event-Id"), ev.EventID)
	assert.Equal(t, "payment.expired", ev.EventType)
	assert.Equal(t, p.Reference, ev.Reference)
	assert.Equal(t, tx.ID, ev.ProviderRef)
	assert.Equal(t, payments.StatusExpired, ev.Status)
	assert.EqualValues(t, 5000, ev.AmountRWF)
	assert.Equal(t, "timeout", ev.FailureCode)
	assert.False(t, ev.Ignore)
	assert.Equal(t, "nexpay", e.prov.Name())
}
