package payments_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments"
)

func TestReconcile_RecoversMissedWebhook(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	e.settle(p.Reference, "") // NexPay settled; its webhook never arrived

	checked, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, checked, "a payment younger than 60 s is left to its webhook")

	e.clk.Advance(61 * time.Second)
	checked, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, checked)
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "successful", st)
	assert.EqualValues(t, 5000, e.balance(walletID))

	e.clk.Advance(10 * time.Minute)
	checked, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, checked, "a settled success is never re-read")
	assert.Equal(t, 1, e.deposits(p.ID))
}

func TestReconcile_ExpiresUnansweredSubmitAfter30Minutes(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	e.fake.DropNext(3)
	p := e.start(userID, 5000, phoneMTN)
	e.clk.Advance(29 * time.Minute)
	e.fake.DropNext(3)
	_, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "pending", st, "under 30 minutes it stays pending")

	e.clk.Advance(2 * time.Minute)
	e.fake.DropNext(3)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st, fc, _ := e.row(p.ID)
	assert.Equal(t, "expired", st)
	assert.Equal(t, "unconfirmed", fc)
	assert.Zero(t, e.balance(walletID))
	assert.Empty(t, e.fake.Transactions())
}

func TestReconcile_ExpiresStillPendingThenLateApprovalCredits(t *testing.T) {
	e := newEnv(t)
	userID, walletID := e.customer()
	p := e.start(userID, 5000, phoneOK)
	e.clk.Advance(31 * time.Minute)
	_, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st, _, _ := e.row(p.ID)
	assert.Equal(t, "expired", st, "still pending at the provider after 30 minutes")

	e.settle(p.Reference, "SUCCESSFUL") // the customer approved late
	e.clk.Advance(31 * time.Minute)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st, _, _ = e.row(p.ID)
	assert.Equal(t, "successful", st, "late approvals are re-read for 24 h")
	assert.EqualValues(t, 5000, e.balance(walletID))

	// failed rows older than 24 h are left alone
	p2 := e.start(userID, 5000, phoneOK)
	e.apply(p2.Reference, payments.StatusFailed, 0)
	e.clk.Advance(25 * time.Hour)
	before := len(e.fake.Requests())
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, before, len(e.fake.Requests()))
}

func TestReconcile_FailedRowsReadAtMostEvery30Minutes(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	p := e.start(userID, 5000, phoneMTN)
	e.apply(p.Reference, payments.StatusFailed, 0)
	e.clk.Advance(time.Minute)
	n1, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n1)
	e.clk.Advance(5 * time.Minute)
	n2, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, n2)
}

func TestReconcile_BatchBoundAndPerRowFailures(t *testing.T) {
	e := newEnv(t, withBatch(5))
	userID, _ := e.customer()
	for i := range 7 {
		// rows whose provider reference NexPay does not know: each re-read fails
		_, err := e.pool.Exec(e.ctx, `INSERT INTO payments (user_id, reference, provider, provider_ref, channel, amount,
			idempotency_key, phone, created_at) VALUES ($1, $2, 'nexpay', $3, 'mtn_momo', 5000, $4, '+250788123456', $5)`,
			userID, fmt.Sprintf("EBC-BATCH%05d", i), "missing-"+uuid.NewString(), "u:"+uuid.NewString(),
			e.clk.Now().Add(-time.Duration(10-i)*time.Minute))
		require.NoError(t, err)
	}
	checked, err := e.svc.Reconcile(e.ctx)
	require.Error(t, err, "the first per-row failure is reported")
	assert.Equal(t, 5, checked, "bounded batch; failures do not stop the run")
}

func TestReconcile_AdvisoryLockSkipsSecondInstance(t *testing.T) {
	e := newEnv(t)
	userID, _ := e.customer()
	p := e.start(userID, 5000, phoneOK)
	e.settle(p.Reference, "")
	e.clk.Advance(61 * time.Second)
	conn, err := e.pool.Acquire(e.ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(e.ctx, `SELECT pg_advisory_lock($1)`, payments.ReconcileLockKey)
	require.NoError(t, err)
	checked, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, checked, "another instance is reconciling")
	_, err = conn.Exec(e.ctx, `SELECT pg_advisory_unlock($1)`, payments.ReconcileLockKey)
	require.NoError(t, err)
	checked, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, checked)
}

type countingReconciler struct{ n atomic.Int32 }

func (c *countingReconciler) Reconcile(context.Context) (int, error) {
	c.n.Add(1)
	return 0, errors.New("boom") // errors are logged, the worker keeps going
}

func TestWorker_RunsAtStartAndEveryTick(t *testing.T) {
	rec := &countingReconciler{}
	ticks := make(chan time.Time)
	var gotInterval time.Duration
	w := payments.NewWorker(rec, 5*time.Minute, zerolog.Nop(), payments.WithTicker(func(d time.Duration) (<-chan time.Time, func()) {
		gotInterval = d
		return ticks, func() {}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	require.Eventually(t, func() bool { return rec.n.Load() == 1 }, time.Second, time.Millisecond, "runs at start")
	ticks <- time.Now()
	ticks <- time.Now()
	require.Eventually(t, func() bool { return rec.n.Load() == 3 }, time.Second, time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
	assert.Equal(t, 5*time.Minute, gotInterval)
}
