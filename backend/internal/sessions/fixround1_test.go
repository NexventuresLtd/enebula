package sessions_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
)

// orphanAttempts counts the recorded RemoteStop attempts for txID.
func (e *env) orphanAttempts(chargerID uuid.UUID, txID int) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM charger_events WHERE action = 'orphan_remote_stop'
		AND charger_id = $1 AND payload->>'ocpp_tx_id' = $2`, chargerID, fmt.Sprint(txID))
}

// connected sets the charger's connected flag as the gateway does.
func (e *env) connected(s site, on bool) {
	e.t.Helper()
	e.exec(`UPDATE chargers SET connected = $2 WHERE id = $1`, s.chargerID, on)
}

// disconnect is what the gateway does when the connection ends.
func (e *env) disconnect(s site) {
	e.t.Helper()
	e.connected(s, false)
	require.NoError(e.t, e.svc.OnDisconnected(e.ctx, s.chargerID))
}

// reconnect is what the gateway does when the charger comes back.
func (e *env) reconnect(s site) {
	e.t.Helper()
	e.connected(s, true)
	require.NoError(e.t, e.svc.OnConnected(e.ctx, s.chargerID))
}

// status stores a connector status as the gateway does (row first, at the
// clock's now) and tells the service.
func (e *env) status(s site, connectorNo int, status string) {
	e.t.Helper()
	e.exec(`UPDATE connectors SET ocpp_status = $3, status_updated_at = $4 WHERE charger_id = $1 AND connector_no = $2`,
		s.chargerID, connectorNo, status, e.clk.Now())
	require.NoError(e.t, e.svc.OnStatus(e.ctx, s.chargerID, connectorNo, status, "NoError", e.clk.Now()))
}

func (e *env) reconcile() int {
	e.t.Helper()
	n, err := e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(e.t, err)
	e.settle()
	return n
}

func (e *env) watchdog() int {
	e.t.Helper()
	n, err := e.svc.CheckLimits(e.ctx)
	require.NoError(e.t, err)
	e.settle()
	return n
}

// TestOrphan_DisconnectedChargerConsumesNoAttempt: an orphan on a charger
// that is not connected is not sent to and keeps its attempts; once the
// charger is back the RemoteStop goes out.
func TestOrphan_DisconnectedChargerConsumesNoAttempt(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	e.failedWithTransaction(s, 501)
	e.connected(s, false)
	for range sessions.MaxOrphanAttempts + 1 {
		e.reconcile()
	}
	assert.Zero(t, e.stopsFor(501))
	assert.Zero(t, e.orphanAttempts(s.chargerID, 501))

	e.connected(s, true)
	e.reconcile()
	assert.Equal(t, 1, e.stopsFor(501))
	assert.Equal(t, 1, e.orphanAttempts(s.chargerID, 501))
}

// TestOrphan_OfflineAnswerConsumesNoAttempt: a RemoteStop that the gateway
// answers ErrOffline (the connection just dropped) was never sent: it does
// not count against the bound.
func TestOrphan_OfflineAnswerConsumesNoAttempt(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	e.failedWithTransaction(s, 502)
	e.cmd.setStopErr(fmt.Errorf("%w: gone", ocpp.ErrOffline))
	for range sessions.MaxOrphanAttempts + 2 {
		e.reconcile()
	}
	assert.Equal(t, sessions.MaxOrphanAttempts+2, e.stopsFor(502))
	assert.Zero(t, e.orphanAttempts(s.chargerID, 502))
}

// TestOrphan_BoundHoldsForUnansweredConnectedCharger: a connected charger
// that never answers gets exactly MaxOrphanAttempts RemoteStops.
func TestOrphan_BoundHoldsForUnansweredConnectedCharger(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	e.failedWithTransaction(s, 503)
	e.cmd.setStopErr(fmt.Errorf("%w: no answer", ocpp.ErrTimeout))
	for range sessions.MaxOrphanAttempts + 3 {
		e.reconcile()
	}
	assert.Equal(t, sessions.MaxOrphanAttempts, e.stopsFor(503))
	assert.Equal(t, sessions.MaxOrphanAttempts, e.orphanAttempts(s.chargerID, 503))
}

// TestOrphan_LeastRecentlyAttemptedFirst: a pass does not re-select the same
// oldest orphans while others wait untried.
func TestOrphan_LeastRecentlyAttemptedFirst(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	total := sessions.MaxOrphansPerPass + 3
	for i := range total {
		e.exec(`INSERT INTO ocpp_transactions (ocpp_tx_id, charger_id, connector_no, id_tag, meter_start_wh, started_at)
			VALUES ($1, $2, 1, $3, 0, $4)`, 600+i, s.chargerID, fmt.Sprintf("%016x", 0xdef000+i),
			e.clk.Now().Add(time.Duration(i)*time.Second))
	}
	e.reconcile()
	for i := sessions.MaxOrphansPerPass; i < total; i++ {
		assert.Zero(t, e.stopsFor(600+i), "tx %d not in the first pass", 600+i)
	}
	e.reconcile()
	for i := sessions.MaxOrphansPerPass; i < total; i++ {
		assert.Equal(t, 1, e.stopsFor(600+i), "the untried tx %d comes first in the second pass", 600+i)
	}
}

// TestReconciliationPending_ReconnectStillCharging: a charger silent past
// the grace (offline: no RemoteStop, no attempt) comes back still charging.
// Its samples are still billed against the kept hold, the reconciler then
// reaches it with a RemoteStop, and its StopTransaction settles the session
// (completed, hold released, receipt issued).
func TestReconciliationPending_ReconnectStillCharging(t *testing.T) {
	spy := &receiptsSpy{}
	e := newEnv(t, withReceipts(spy))
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 504)
	e.meter(s, 504, 2000)
	e.disconnect(s)
	e.clk.Advance(e.cfg.InterruptedGrace)
	e.reconcile()
	require.Equal(t, sessions.StateReconciliationPending, e.state(id))
	assert.Zero(t, e.stopsFor(504), "the charger is offline")
	assert.Zero(t, e.orphanAttempts(s.chargerID, 504))

	e.reconnect(s)
	e.meter(s, 504, 3000)
	assert.Equal(t, sessions.StateReconciliationPending, e.state(id), "it does not resume")
	assert.Equal(t, int64(700), e.billed(id), "samples are still billed against the hold")
	e.reconcile()
	assert.Equal(t, 1, e.stopsFor(504))

	e.stopTx(s, 504, 3100, "Remote")
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, int64(735), e.billed(id))
	assert.True(t, e.holdReleased(id))
	assert.Equal(t, 1, spy.count())
	require.NoError(t, e.ws.Verify(e.ctx, c.walletID))
}

// TestAutoStopRejected_BackoffAndCap (R109): a charger that keeps rejecting
// an automatic stop is re-asked with exponential backoff (5 s doubling,
// capped at the reconcile interval), at most AutoStopCap times in all, with
// one audit row per ask; then one remote_stop_rejected_persistent alert and
// no more automatic asks. A customer's own stop is not capped.
func TestAutoStopRejected_BackoffAndCap(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 505)
	e.cmd.setStopErr(fmt.Errorf("%w: Rejected", ocpp.ErrRejected))
	e.clk.Advance(240 * time.Minute) // max_duration holds from now on

	var at []time.Time
	for range 800 { // 4000 s of 5 s watchdog passes
		before := e.stopsFor(505)
		e.watchdog()
		if e.stopsFor(505) > before {
			at = append(at, e.clk.Now())
		}
		e.clk.Advance(5 * time.Second)
	}
	require.Len(t, at, sessions.AutoStopCap)
	for k := 1; k < len(at); k++ {
		want := min(5*time.Second<<(k-1), e.cfg.ReconcileInterval)
		assert.GreaterOrEqual(t, at[k].Sub(at[k-1]), want, "gap before ask %d", k+1)
		assert.Less(t, at[k].Sub(at[k-1]), want+5*time.Second, "ask %d comes on the first pass allowed", k+1)
	}
	assert.Equal(t, sessions.AutoStopCap, e.count(`SELECT count(*) FROM audit_logs
		WHERE action = 'session.stop' AND target = $1`, subject(id)))
	assert.Equal(t, 1, e.alerts("remote_stop_rejected_persistent", subject(id)))
	assert.Equal(t, sessions.StateCharging, e.state(id))

	require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status)
	e.settle()
	assert.Equal(t, sessions.AutoStopCap+1, e.stopsFor(505), "the customer's own stop still goes out")
}

// TestLostContact_StopTransactionInsideWindowSettlesNormally (R110): a
// charger that reports Available before flushing its queued StopTransaction
// is settled from that StopTransaction, not as lost_contact.
func TestLostContact_StopTransactionInsideWindowSettlesNormally(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 506)
	e.meter(s, 506, 2000)
	e.disconnect(s)
	e.clk.Advance(time.Minute)
	e.reconnect(s)
	e.status(s, 1, "Available")
	assert.Equal(t, sessions.StateInterrupted, e.state(id))
	e.clk.Advance(sessions.LostContactDefer - time.Second)
	e.watchdog()
	assert.Equal(t, sessions.StateInterrupted, e.state(id))

	e.stopTx(s, 506, 3000, "PowerLoss")
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, "PowerLoss", e.stopReason(id))
	assert.Equal(t, int64(700), e.billed(id))
	assert.Zero(t, e.alerts("lost_contact", subject(id)))
}

// TestLostContact_AfterDeferFromLastSample (R110): Available and silence for
// LostContactDefer completes the session from its last sample.
func TestLostContact_AfterDeferFromLastSample(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(5000), 507)
	e.meter(s, 507, 2234)
	e.disconnect(s)
	e.reconnect(s)
	e.status(s, 1, "Available")
	e.clk.Advance(sessions.LostContactDefer - time.Second)
	e.watchdog()
	assert.Equal(t, sessions.StateInterrupted, e.state(id))
	e.clk.Advance(time.Second)
	e.watchdog()
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, "lost_contact", e.stopReason(id))
	assert.Equal(t, int64(432), e.billed(id))
	assert.Equal(t, 1, e.alerts("lost_contact", subject(id)))
}

// TestLostContact_StatusChangeRestartsWindow (R110): leaving Available (and
// coming back) restarts the window; Available reported before the loss of
// contact does not count.
func TestLostContact_StatusChangeRestartsWindow(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(5000), 508)
	e.status(s, 1, "Available") // before the loss of contact
	e.clk.Advance(time.Minute)
	e.disconnect(s)
	e.reconnect(s)
	e.watchdog()
	assert.Equal(t, sessions.StateInterrupted, e.state(id), "an Available from before the interruption does not count")

	e.status(s, 1, "Available")
	e.clk.Advance(30 * time.Second)
	e.status(s, 1, "Preparing")
	e.clk.Advance(30 * time.Second)
	e.status(s, 1, "Available")
	e.clk.Advance(sessions.LostContactDefer - time.Second)
	e.watchdog()
	assert.Equal(t, sessions.StateInterrupted, e.state(id), "the window restarted at the last Available")
	e.clk.Advance(time.Second)
	e.watchdog()
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, "lost_contact", e.stopReason(id))
}
