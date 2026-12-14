package payments_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
)

// (a) A pending row whose provider is not registered must not hold the
// oldest-first batch forever: it is expired after 30 minutes (no credit,
// payment_unconfirmed alert) and newer recoverable rows are always reached.
func TestReconcile_UnregisteredProviderDoesNotBlockTheBatch(t *testing.T) {
	e := newEnv(t, withBatch(1))
	userID, walletID := e.customer()
	insertGhost := func(ref string, age time.Duration) uuid.UUID {
		var id uuid.UUID
		require.NoError(t, e.pool.QueryRow(e.ctx, `INSERT INTO payments (user_id, reference, provider, channel, amount,
			idempotency_key, phone, created_at) VALUES ($1, $2, 'ghost', 'airtel_money', 5000, $3, '+250728123456', $4) RETURNING id`,
			userID, ref, "u:"+uuid.NewString(), e.clk.Now().Add(-age)).Scan(&id))
		return id
	}
	old := insertGhost("EBC-GHOST00001", 40*time.Minute)
	young := insertGhost("EBC-GHOST00002", 10*time.Minute)
	withRef := insertGhost("EBC-GHOST00003", 45*time.Minute)
	_, err := e.pool.Exec(e.ctx, `UPDATE payments SET provider_ref = 'ghost-tx-1' WHERE id = $1`, withRef)
	require.NoError(t, err)

	p := e.start(userID, 5000, phoneOK)
	e.settle(p.Reference, "")
	e.clk.Advance(61 * time.Second)

	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err, "rows of an unregistered provider are not errors on every run")
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "successful", st, "the newer recoverable row was reached despite the batch of 1")
	assert.EqualValues(t, 5000, e.balance(walletID))

	st, fc, _ := e.row(old)
	assert.Equal(t, "expired", st)
	assert.Equal(t, "unconfirmed", fc)
	st, _, _ = e.row(withRef)
	assert.Equal(t, "expired", st)
	assert.Equal(t, 2, e.alerts("payment_unconfirmed"), "every orphan expiry alerts, with or without a provider reference")
	st, _, _ = e.row(young)
	assert.Equal(t, "pending", st, "under 30 minutes it waits")

	e.clk.Advance(21 * time.Minute)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st, _, _ = e.row(young)
	assert.Equal(t, "expired", st, "and is expired once 30 minutes old, never retried forever")
	assert.Equal(t, 3, e.alerts("payment_unconfirmed"))
	assert.EqualValues(t, 5000, e.balance(walletID), "no credit for an expired row")
}

// (b) A row expired as unconfirmed without a provider reference raises a
// payment_unconfirmed staff alert (with no phone number in it).
func TestReconcile_UnconfirmedExpiryAlertsStaff(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	e.fake.DropNext(3)
	p := e.start(userID, 5000, phoneMTN)
	e.clk.Advance(31 * time.Minute)
	e.fake.DropNext(3)
	_, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st, fc, ref := e.row(p.ID)
	require.Equal(t, "expired", st)
	assert.Equal(t, "unconfirmed", fc)
	assert.Nil(t, ref)
	assert.Equal(t, 1, e.alerts("payment_unconfirmed"))
	var msg string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT message FROM notifications WHERE code = 'payment_unconfirmed'`).Scan(&msg))
	assert.Contains(t, msg, p.Reference)
	assert.NotContains(t, msg, "788123456")

	// an expiry of a row with a provider reference is not this alert
	e2 := newEnv(t)
	u2, _ := e2.customer()
	p2 := e2.start(u2, 5000, phoneExpires) // NexPay has it, never settles
	e2.clk.Advance(31 * time.Minute)
	_, err = e2.svc.Reconcile(e2.ctx)
	require.NoError(t, err)
	st, _, _ = e2.row(p2.ID)
	require.Equal(t, "expired", st)
	assert.Zero(t, e2.alerts("payment_unconfirmed"))
}

type panickyReconciler struct{ n atomic.Int32 }

func (p *panickyReconciler) Reconcile(context.Context) (int, error) {
	if p.n.Add(1) == 1 {
		panic("boom in reconcile")
	}
	return 0, nil
}

// (c) The worker survives a panic inside Reconcile and keeps its schedule.
func TestWorker_RecoversFromPanic(t *testing.T) {
	rec := &panickyReconciler{}
	ticks := make(chan time.Time)
	logs := &syncBuffer{}
	w := payments.NewWorker(rec, time.Minute, zerolog.New(logs), payments.WithTicker(func(time.Duration) (<-chan time.Time, func()) {
		return ticks, func() {}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	require.Eventually(t, func() bool { return rec.n.Load() == 1 }, time.Second, time.Millisecond)
	ticks <- time.Now()
	require.Eventually(t, func() bool { return rec.n.Load() == 2 }, time.Second, time.Millisecond, "still running after the panic")
	cancel()
	<-done
	assert.Contains(t, logs.String(), "panicked")
	assert.NotContains(t, logs.String(), "goroutine ", "no stack in the log")
}

func gz(b []byte) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return buf.Bytes()
}

// (d) Webhooks are verified on the raw wire body: an encoded body is refused
// (never decoded first), and the 64 KiB limit applies to what was declared.
func TestWebhookHTTP_RawBodyOnly(t *testing.T) {
	a := newAPI(t)
	userID, walletID := a.customer()
	p := a.start(userID, 5000, phoneOK)
	h, body := a.fake.SignedWebhook("", a.settle(p.Reference, ""))

	// gzip-encoded: refused with the uniform malformed answer, nothing applied
	enc := h.Clone()
	enc.Set("Content-Encoding", "gzip")
	r := a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", enc, gz(body))
	assert.Equal(t, http.StatusBadRequest, r.status, "%s", r.raw)
	assert.Equal(t, "bad_request", r.code())
	assert.Zero(t, a.balance(walletID))
	// any Content-Encoding, even with a plain body
	enc.Set("Content-Encoding", "identity")
	r = a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", enc, body)
	assert.Equal(t, http.StatusBadRequest, r.status)

	// a small gzip that inflates beyond 64 KiB is refused as encoded, not inflated
	bomb := h.Clone()
	bomb.Set("Content-Encoding", "gzip")
	r = a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", bomb, gz(bytes.Repeat([]byte(" "), 1<<20)))
	assert.Equal(t, http.StatusBadRequest, r.status)

	// oversized: 413 on the declared length
	big := h.Clone()
	big.Set("Content-Length", strconv.Itoa(payments.MaxWebhookBody+1))
	r = a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", big, bytes.Repeat([]byte(" "), payments.MaxWebhookBody+1))
	assert.Equal(t, http.StatusRequestEntityTooLarge, r.status)
	r = a.raw(http.MethodPost, "/api/v1/webhooks/intouchpay", nil, bytes.Repeat([]byte(" "), payments.MaxWebhookBody+1))
	assert.Equal(t, http.StatusRequestEntityTooLarge, r.status, "every webhook route")

	// the normal body is applied
	r = a.raw(http.MethodPost, "/api/v1/webhooks/nexpay", h, body)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.EqualValues(t, 5000, a.balance(walletID))
}

// (f) ApplyStatus reads the payment under SELECT … FOR UPDATE: it waits for
// a concurrent holder of the row lock and then sees that holder's change.
func TestApplyStatus_WaitsForThePaymentRowLock(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)

	tx, err := e.pool.Begin(e.ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM payments WHERE id = $1 FOR UPDATE`, p.ID)
	require.NoError(t, err)

	// a no-op apply writes nothing, yet still waits for the row lock
	short, cancel := context.WithTimeout(e.ctx, 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err = e.svc.ApplyStatus(short, p.Reference, payments.StatusPending, payments.ApplyEvidence{Source: payments.SourceWebhook})
	require.Error(t, err, "blocked on the lock until the deadline")
	assert.GreaterOrEqual(t, time.Since(started), 250*time.Millisecond)

	// the holder reverses the payment while a success is being applied: the
	// applier must see "reversed" (final) after the lock, not the stale pending
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.ApplyStatus(e.ctx, p.Reference, payments.StatusSuccessful, payments.ApplyEvidence{Source: payments.SourceWebhook})
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("ApplyStatus did not wait for the row lock (err %v)", err)
	default:
	}
	_, err = tx.Exec(e.ctx, `UPDATE payments SET status = 'reversed' WHERE id = $1`, p.ID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(e.ctx))
	require.NoError(t, <-done)
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "reversed", st)
	assert.Zero(t, e.balance(walletID), "never credited from a stale read")
}
