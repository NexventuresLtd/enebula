package sessions_test

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
)

// TestRemoteStopRejected_StaysCharging: a Rejected RemoteStop leaves the
// session charging (stop_reason cleared, hold kept, metering goes on) and
// raises remote_stop_rejected.
func TestRemoteStopRejected_StaysCharging(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 201)
	e.cmd.setStopErr(fmt.Errorf("%w: Rejected", ocpp.ErrRejected))
	require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status)
	e.settle()
	assert.Equal(t, sessions.StateCharging, e.state(id))
	assert.Empty(t, e.stopReason(id))
	assert.Equal(t, 1, e.stopsFor(201))
	assert.Empty(t, e.waits.list(), "a rejection is an answer: no retry")
	assert.False(t, e.holdReleased(id))
	assert.Equal(t, 1, e.alerts("remote_stop_rejected", subject(id)))
	e.meter(s, 201, 2000)
	assert.Equal(t, int64(350), e.billed(id))
}

// TestRemoteStopUnanswered_RetriedThenInterrupted (R90): an unanswered
// RemoteStop is tried 3 times 10 s apart while the session stays
// stop_requested, then the session is interrupted with an alert, keeping its
// reason; when the charger comes back charging the stop is asked again.
func TestRemoteStopUnanswered_RetriedThenInterrupted(t *testing.T) {
	for _, stopErr := range []error{ocpp.ErrTimeout, ocpp.ErrOffline} {
		t.Run(stopErr.Error(), func(t *testing.T) {
			e := newEnv(t)
			s := e.site()
			c := e.customer(5000)
			id := e.charging(s, c, 202)
			e.cmd.setStopErr(fmt.Errorf("%w: RemoteStopTransaction", stopErr))
			require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status)
			e.settle()
			assert.Equal(t, sessions.StopTries, e.stopsFor(202))
			assert.Equal(t, []time.Duration{sessions.StopRetryDelay, sessions.StopRetryDelay}, e.waits.list())
			assert.Equal(t, sessions.StateInterrupted, e.state(id))
			assert.Equal(t, "guest_request", e.stopReason(id))
			assert.Equal(t, 1, e.alerts("remote_stop_unanswered", subject(id)))
			assert.False(t, e.holdReleased(id))

			e.cmd.setStopErr(nil)
			e.meter(s, 202, 2000) // the charger answers again, still charging
			e.settle()
			assert.Equal(t, sessions.StateStopping, e.state(id))
			assert.Equal(t, "guest_request", e.stopReason(id))
			assert.Equal(t, sessions.StopTries+1, e.stopsFor(202))
		})
	}
}

// TestRemoteStopRetry_EndsWhenStopTransactionArrives: the retries stop as
// soon as the session left stop_requested.
func TestRemoteStopRetry_EndsWhenStopTransactionArrives(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 203)
	e.cmd.setStopErr(ocpp.ErrTimeout)
	entered, release := e.waits.hold()
	require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status)
	<-entered
	assert.Equal(t, sessions.StateStopRequested, e.state(id))
	require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status, "a double tap while retrying")
	e.stopTx(s, 203, 2000, "Remote")
	release()
	e.settle()
	assert.Equal(t, 1, e.stopsFor(203))
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Zero(t, e.alerts("remote_stop_unanswered", subject(id)))
}

// TestWatchdog_ResumesAStopWithNoLoop: a stop_requested session whose
// RemoteStop loop is gone (a restart) gets one from the watchdog, never two.
func TestWatchdog_ResumesAStopWithNoLoop(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 204)
	e.exec(`UPDATE charging_sessions SET state = 'stop_requested', stop_reason = 'admin' WHERE id = $1`, id)
	e.cmd.gate = make(chan struct{})
	n, err := e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	n, err = e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "the loop is still running")
	close(e.cmd.gate)
	e.settle()
	assert.Equal(t, 1, e.stopsFor(204))
	assert.Equal(t, sessions.StateStopping, e.state(id))
}

// TestDisconnect_InterruptsThenCompletesOnReconnect (P7): losing the charger
// interrupts the session; after the reconnect its queued StopTransaction
// completes it from the final reading.
func TestDisconnect_InterruptsThenCompletesOnReconnect(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 205)
	e.meter(s, 205, 2000)
	require.NoError(t, e.svc.OnDisconnected(e.ctx, s.chargerID))
	assert.Equal(t, sessions.StateInterrupted, e.state(id))
	assert.False(t, e.get(c.token, id).data()["stoppable"].(bool))

	e.clk.Advance(time.Minute)
	require.NoError(t, e.svc.OnConnected(e.ctx, s.chargerID))
	assert.Equal(t, sessions.StateInterrupted, e.state(id))
	e.stopTx(s, 205, 3000, "PowerLoss")
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	m := e.money(id)
	assert.Equal(t, int64(2000), m.EnergyWh)
	assert.Equal(t, int64(700), m.CostRWF)
	assert.Equal(t, int64(700), e.billed(id))
	assert.Equal(t, "PowerLoss", e.stopReason(id))
	assert.True(t, e.holdReleased(id))
	assert.Empty(t, e.cmd.stopCalls())
	require.NoError(t, e.ws.Verify(e.ctx, c.walletID))
}

// TestDisconnect_ReconnectStillCharging_Resumes: a meter sample after the
// reconnect resumes the session and bills on.
func TestDisconnect_ReconnectStillCharging_Resumes(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(5000), 206)
	require.NoError(t, e.svc.OnDisconnected(e.ctx, s.chargerID))
	require.NoError(t, e.svc.OnConnected(e.ctx, s.chargerID))
	e.meter(s, 206, 2000)
	e.settle()
	assert.Equal(t, sessions.StateCharging, e.state(id))
	assert.Equal(t, int64(350), e.billed(id))
	assert.Empty(t, e.cmd.stopCalls())

	require.NoError(t, e.svc.OnDisconnected(e.ctx, s.chargerID))
	require.NoError(t, e.svc.OnStatus(e.ctx, s.chargerID, 1, "Charging", "NoError", e.clk.Now()))
	assert.Equal(t, sessions.StateCharging, e.state(id), "a Charging status resumes too")
}

// TestReconnect_AvailableNoTransaction_LostContact: back with the connector
// Available and no StopTransaction: completed from the last sample as
// lost_contact (alert), never touched by the orphan reconciler; a late
// StopTransaction with more energy raises an alert and bills nothing.
func TestReconnect_AvailableNoTransaction_LostContact(t *testing.T) {
	spy := &receiptsSpy{}
	e := newEnv(t, withReceipts(spy))
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 207)
	e.meter(s, 207, 2234)
	require.NoError(t, e.svc.OnStatus(e.ctx, s.chargerID, 1, "Available", "NoError", e.clk.Now()))
	assert.Equal(t, sessions.StateCharging, e.state(id), "Available matters only after a loss of contact")

	require.NoError(t, e.svc.OnDisconnected(e.ctx, s.chargerID))
	require.NoError(t, e.svc.OnConnected(e.ctx, s.chargerID))
	require.NoError(t, e.svc.OnStatus(e.ctx, s.chargerID, 1, "Available", "NoError", e.clk.Now()))
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, "lost_contact", e.stopReason(id))
	m := e.money(id)
	assert.Equal(t, int64(1234), m.EnergyWh)
	assert.Equal(t, int64(432), m.CostRWF)
	assert.Equal(t, int64(432), e.billed(id))
	assert.True(t, e.holdReleased(id))
	assert.Equal(t, 1, e.alerts("lost_contact", subject(id)))
	assert.Equal(t, 1, spy.count())

	_, err := e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(t, err)
	e.settle()
	assert.Empty(t, e.cmd.stopCalls(), "the charger said the connector is free")

	lines := e.ledger(id)
	e.stopTx(s, 207, 2500, "PowerLoss")
	assert.Equal(t, lines, e.ledger(id))
	assert.Equal(t, 1, e.alerts("late_stop_transaction", subject(id)))
	assert.Equal(t, 1, spy.count())
}

// TestDisconnect_PastGrace_ReconciliationPendingWithAlert: an interrupted
// session silent past InterruptedGrace becomes reconciliation_pending with an
// alert and keeps its hold; a StopTransaction still settles it.
func TestDisconnect_PastGrace_ReconciliationPendingWithAlert(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 208)
	e.meter(s, 208, 2000)
	require.NoError(t, e.svc.OnDisconnected(e.ctx, s.chargerID))

	e.clk.Advance(e.cfg.InterruptedGrace - time.Second)
	_, err := e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, sessions.StateInterrupted, e.state(id))
	assert.Zero(t, e.alerts("reconciliation_pending", subject(id)))

	e.clk.Advance(time.Second)
	n, err := e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(t, err)
	e.settle()
	assert.Equal(t, 2, n, "moved, and its transaction is now an orphan (R105)")
	assert.Equal(t, sessions.StateReconciliationPending, e.state(id))
	assert.Equal(t, 1, e.alerts("reconciliation_pending", subject(id)))
	assert.False(t, e.holdReleased(id))
	// A reconciliation_pending session cannot resume billing, so its
	// transaction is asked to stop (it was silent: the answer may never come).
	assert.Equal(t, 1, e.stopsFor(208))
	assert.Equal(t, 1, e.alerts("orphan_transaction", subject(id)))

	e.stopTx(s, 208, 2100, "PowerLoss")
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, int64(385), e.billed(id))
	assert.True(t, e.holdReleased(id))
}

// TestStoppingWithoutStopTransaction_InterruptedAfterGrace: an accepted stop
// that never produces a StopTransaction does not stay stopping forever.
func TestStoppingWithoutStopTransaction_InterruptedAfterGrace(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 209)
	require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status)
	e.settle()
	require.Equal(t, sessions.StateStopping, e.state(id))
	e.clk.Advance(e.cfg.InterruptedGrace)
	_, err := e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, sessions.StateInterrupted, e.state(id))
	assert.Equal(t, 1, e.alerts("stop_transaction_missing", subject(id)))
}

// TestWatchdog_InterruptsSessionsOfDisconnectedCharger: a missed
// OnDisconnected is caught from chargers.connected.
func TestWatchdog_InterruptsSessionsOfDisconnectedCharger(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(5000), 210)
	e.exec(`UPDATE chargers SET connected = false WHERE id = $1`, s.chargerID)
	_, err := e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, sessions.StateInterrupted, e.state(id))
	assert.Empty(t, e.cmd.stopCalls())
}

// failedWithTransaction makes a session on connector 2 of s whose
// RemoteStart was rejected (failed, hold released) and records the
// transaction the charger started for it anyway.
func (e *env) failedWithTransaction(s site, txID int) uuid.UUID {
	e.t.Helper()
	e.cmd.setStartErr(ocpp.ErrRejected)
	r := e.start(e.customer(5000), s.conn[2], e.connectorToken(s.conn[2]), "1234")
	require.Equal(e.t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	e.cmd.setStartErr(nil)
	id := r.id()
	require.Equal(e.t, sessions.StateFailed, e.state(id))
	e.exec(`INSERT INTO ocpp_transactions (ocpp_tx_id, charger_id, connector_no, id_tag, meter_start_wh, started_at)
		VALUES ($1, $2, 2, $3, 0, $4)`, txID, s.chargerID, e.idTag(id), e.clk.Now())
	return id
}

// TestReconcile_OrphanTransactionStopped (R105): a running transaction no
// active session holds is asked to stop (alert, durable attempt count) at
// most MaxOrphanAttempts times; held, interrupted and adoptable transactions
// are left alone.
func TestReconcile_OrphanTransactionStopped(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	failed := e.failedWithTransaction(s, 301)
	other := e.site()
	held := e.charging(other, e.customer(5000), 302)
	third := e.site()
	interrupted := e.charging(third, e.customer(5000), 303)
	require.NoError(t, e.svc.OnDisconnected(e.ctx, third.chargerID))

	for pass := 1; pass <= sessions.MaxOrphanAttempts+2; pass++ {
		_, err := e.svc.ReconcileInterrupted(e.ctx)
		require.NoError(t, err)
		e.settle()
		assert.Equal(t, min(pass, sessions.MaxOrphanAttempts), e.stopsFor(301), "pass %d", pass)
	}
	assert.Zero(t, e.stopsFor(302))
	assert.Zero(t, e.stopsFor(303))
	assert.Equal(t, 1, e.alerts("orphan_transaction", subject(failed)))
	assert.Equal(t, sessions.MaxOrphanAttempts, e.count(`SELECT count(*) FROM charger_events
		WHERE action = 'orphan_remote_stop' AND session_id = $1`, failed))
	assert.Equal(t, sessions.StateFailed, e.state(failed))
	assert.Equal(t, sessions.StateCharging, e.state(held))
	assert.Equal(t, sessions.StateInterrupted, e.state(interrupted))
}

// TestReconcile_OrphansBoundedPerPass: one pass handles at most
// MaxOrphansPerPass transactions; the rest wait for the next pass.
func TestReconcile_OrphansBoundedPerPass(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	total := sessions.MaxOrphansPerPass + 3
	for i := range total {
		e.exec(`INSERT INTO ocpp_transactions (ocpp_tx_id, charger_id, connector_no, id_tag, meter_start_wh, started_at)
			VALUES ($1, $2, 1, $3, 0, $4)`, 400+i, s.chargerID, fmt.Sprintf("%016x", 0xabc000+i), e.clk.Now().Add(time.Duration(i)*time.Second))
	}
	n, err := e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(t, err)
	e.settle()
	assert.Equal(t, sessions.MaxOrphansPerPass, n)
	assert.Len(t, e.cmd.stopCalls(), sessions.MaxOrphansPerPass)
	assert.Equal(t, 1, e.alerts("orphan_transaction", "ocpp_transaction:400"))

	n, err = e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(t, err)
	e.settle()
	assert.Equal(t, sessions.MaxOrphansPerPass, n, "the oldest first, each once per pass")
	assert.Len(t, e.cmd.stopCalls(), 2*sessions.MaxOrphansPerPass)
}

// TestReconcile_AdoptsStartingSessionWithActiveTransaction (Task 14 minor):
// when OnTransactionStarted was lost, the reconciler adopts the running
// transaction instead of letting the session fail and release its hold.
func TestReconcile_AdoptsStartingSessionWithActiveTransaction(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	id := r.id()
	require.Equal(t, sessions.StateStarting, e.state(id))
	e.exec(`INSERT INTO ocpp_transactions (ocpp_tx_id, charger_id, connector_no, id_tag, meter_start_wh, started_at)
		VALUES (310, $1, 1, $2, 1000, $3)`, s.chargerID, e.idTag(id), e.clk.Now())

	n, err := e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(t, err)
	e.settle()
	assert.Equal(t, 1, n)
	assert.Equal(t, sessions.StateCharging, e.state(id))
	assert.Empty(t, e.cmd.stopCalls())
	assert.False(t, e.holdReleased(id))
	e.meter(s, 310, 2000)
	assert.Equal(t, int64(350), e.billed(id))
	// The late callback is a replay.
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, ocpp.StartTx{ChargerID: s.chargerID, ConnectorNo: 1,
		IDTag: e.idTag(id), MeterStartWh: 1000, At: e.clk.Now(), OCPPTxID: 310}))
	assert.Zero(t, e.alerts("orphan_transaction", subject(id)))
}

// TestExpireStalledStarts_AdoptsInsteadOfFailing (Task 14 minor): the start
// timeout does not fail a session whose transaction is running.
func TestExpireStalledStarts_AdoptsInsteadOfFailing(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	id := r.id()
	e.exec(`INSERT INTO ocpp_transactions (ocpp_tx_id, charger_id, connector_no, id_tag, meter_start_wh, started_at)
		VALUES (311, $1, 1, $2, 1000, $3)`, s.chargerID, e.idTag(id), e.clk.Now())
	e.clk.Advance(e.cfg.StartTimeout + time.Second)
	n, err := e.svc.ExpireStalledStarts(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Equal(t, sessions.StateCharging, e.state(id))
	assert.False(t, e.holdReleased(id))
}

// TestStopTransactionBeforeAdoption_Settles: the charger's StopTransaction
// for a transaction whose start was never applied adopts and settles it.
func TestStopTransactionBeforeAdoption_Settles(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	id := r.id()
	e.exec(`INSERT INTO ocpp_transactions (ocpp_tx_id, charger_id, connector_no, id_tag, meter_start_wh, started_at)
		VALUES (312, $1, 1, $2, 1000, $3)`, s.chargerID, e.idTag(id), e.clk.Now())
	e.stopTx(s, 312, 2234, "Local")
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, int64(432), e.billed(id))
}

// TestLateStartAfterAuthorizationExpired_Orphan (Task 14 minor): an accepted
// StartTransaction for a session that never asked to start raises
// orphan_transaction; the session then fails at the start timeout and the
// reconciler stops the transaction.
func TestLateStartAfterAuthorizationExpired_Orphan(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	sess, err := e.svc.Authorize(e.ctx, sessions.AuthorizeInput{UserID: c.id, ConnectorID: s.conn[1],
		QRToken: e.connectorToken(s.conn[1]), PIN: "1234", IdempotencyKey: uuid.NewString()})
	require.NoError(t, err)
	id := sess.ID
	e.exec(`INSERT INTO ocpp_transactions (ocpp_tx_id, charger_id, connector_no, id_tag, meter_start_wh, started_at)
		VALUES (313, $1, 1, $2, 1000, $3)`, s.chargerID, e.idTag(id), e.clk.Now())
	e.clk.Advance(e.cfg.AuthLifetime + time.Second)
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 1, id, 313)))
	assert.Equal(t, sessions.StateAuthorized, e.state(id))
	assert.Equal(t, 1, e.alerts("orphan_transaction", subject(id)))

	n, err := e.svc.ExpireStalledStarts(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, sessions.StateFailed, e.state(id))
	_, err = e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(t, err)
	e.settle()
	assert.Equal(t, 1, e.stopsFor(313))
}

// TestLateStartAfterAuthorizationExpired_StartingAdopts: a session still
// waiting to start adopts a transaction the gateway accepted while its tag
// was valid, even when the expiry passed before the callback ran.
func TestLateStartAfterAuthorizationExpired_StartingAdopts(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	id := r.id()
	e.clk.Advance(e.cfg.AuthLifetime + time.Second)
	require.NoError(t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 1, id, 314)))
	assert.Equal(t, sessions.StateCharging, e.state(id))
	assert.Zero(t, e.alerts("orphan_transaction", subject(id)))
}

// TestExpireStalledStarts_StopsOnCancel (Task 14 minor): a cancelled
// context ends the pass at once instead of failing every remaining session
// with an error.
func TestExpireStalledStarts_StopsOnCancel(t *testing.T) {
	e := newEnv(t)
	var ids []uuid.UUID
	for range 3 {
		s := e.site()
		c := e.customer(5000)
		sess, err := e.svc.Authorize(e.ctx, sessions.AuthorizeInput{UserID: c.id, ConnectorID: s.conn[1],
			QRToken: e.connectorToken(s.conn[1]), PIN: "1234", IdempotencyKey: uuid.NewString()})
		require.NoError(t, err)
		ids = append(ids, sess.ID)
	}
	e.clk.Advance(e.cfg.StartTimeout + time.Second)
	ctx, cancel := context.WithCancel(e.ctx)
	var seen atomic.Int32
	sessions.SetExpireHook(e.svc, func(uuid.UUID) { seen.Add(1); cancel() })
	n, err := e.svc.ExpireStalledStarts(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, n)
	assert.EqualValues(t, 1, seen.Load())
	for _, id := range ids {
		assert.Equal(t, sessions.StateAuthorized, e.state(id))
	}
}

// TestRunLoops_StopOnCancel: the watchdog and reconciler loops tick and end
// when their context does.
func TestRunLoops_StopOnCancel(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(5000), 320)
	e.clk.Advance(240 * time.Minute)
	ticks := make(chan time.Time)
	passes := make(chan string, 4)
	sessions.SetLoopHooks(e.svc, ticks, func(what string, _ int, err error) {
		assert.NoError(t, err)
		passes <- what
	})
	for name, run := range map[string]func(context.Context){
		"watchdog":   e.svc.RunWatchdog,
		"reconciler": func(ctx context.Context) { e.svc.RunReconciler(ctx, time.Hour) },
	} {
		ctx, cancel := context.WithCancel(e.ctx)
		done := make(chan struct{})
		go func() { run(ctx); close(done) }()
		ticks <- e.clk.Now()
		assert.Equal(t, name, <-passes)
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not stop", name)
		}
	}
	e.settle()
	assert.Equal(t, sessions.StateStopping, e.state(id), "the watchdog pass stopped the session at its time limit")
}
