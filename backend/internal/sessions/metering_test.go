package sessions_test

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/sessions"
)

// The harness site sells at 350 RWF/kWh, limits 240 min / 60000 Wh, and
// e.charging starts the meter at 1000 Wh.

// TestMeter_FloorPerTickRoundAtSettlement (P7): each tick bills the floor of
// the cumulative cost; settlement rounds the final energy and bills the
// difference. 1234 Wh at 350/kWh = 431.9: ticks total 431, settlement 432.
func TestMeter_FloorPerTickRoundAtSettlement(t *testing.T) {
	spy := &receiptsSpy{}
	e := newEnv(t, withReceipts(spy))
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 101)

	e.meter(s, 101, 1500) // 500 Wh -> 175
	e.meter(s, 101, 2000) // 1000 Wh -> 350
	e.meter(s, 101, 2234) // 1234 Wh -> 431.9 -> 431
	assert.Equal(t, []ledgerLine{
		{fmt.Sprintf("session:%s:cost:175", id), -175},
		{fmt.Sprintf("session:%s:cost:350", id), -175},
		{fmt.Sprintf("session:%s:cost:431", id), -81},
	}, e.ledger(id))
	m := e.money(id)
	assert.Equal(t, int64(1234), m.EnergyWh)
	assert.Equal(t, int64(431), m.CostRWF)
	assert.Equal(t, int64(7000), m.PowerW)
	g := e.get(c.token, id).data()
	assert.EqualValues(t, 1234, g["energy_wh"])
	assert.EqualValues(t, 431, g["cost_rwf"])

	e.stopTx(s, 101, 2234, "Local")
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	lines := e.ledger(id)
	require.Len(t, lines, 4)
	assert.Equal(t, ledgerLine{fmt.Sprintf("session:%s:settle:432", id), -1}, lines[3])
	m = e.money(id)
	assert.Equal(t, int64(432), m.CostRWF)
	assert.Zero(t, m.UnbilledRWF)
	assert.Zero(t, m.PowerW)
	require.NotNil(t, m.MeterStopWh)
	assert.Equal(t, int64(2234), *m.MeterStopWh)
	require.NotNil(t, m.StoppedAt)
	assert.Equal(t, "Local", e.stopReason(id), "the charger's reason when none was asked for")
	assert.True(t, e.holdReleased(id))
	b := e.balance(c)
	assert.Equal(t, int64(5000-432), b.Total)
	assert.Zero(t, b.Held)
	assert.Equal(t, int64(5000-432), b.Available)
	var entry int64
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT id FROM wallet_ledger_entries WHERE idempotency_key = $1`,
		fmt.Sprintf("session:%s:settle:432", id)).Scan(&entry))
	require.NotNil(t, m.SettlementEntryID)
	assert.Equal(t, entry, *m.SettlementEntryID)
	assert.Equal(t, 1, spy.count())
	assert.Equal(t, []string{"completed"}, spy.states, "the receipt sees the completed session in the same transaction")
	require.NoError(t, e.ws.Verify(e.ctx, c.walletID))
}

// TestMeter_RegressionIgnored: a reading below the recorded energy or below
// the meter start never lowers the energy, bills nothing and is recorded as
// a meter_anomaly; settlement uses the last good energy.
func TestMeter_RegressionIgnored(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 102)
	e.meter(s, 102, 2000) // 1000 Wh, 350
	e.clk.Advance(time.Second)
	e.meter(s, 102, 1800) // regression
	e.clk.Advance(time.Second)
	e.meter(s, 102, 900) // below the start (a meter reset)
	m := e.money(id)
	assert.Equal(t, int64(1000), m.EnergyWh)
	assert.Equal(t, int64(350), m.CostRWF)
	assert.Len(t, e.ledger(id), 1)
	assert.Equal(t, 2, e.anomalies(id))

	e.meter(s, 102, 2000) // equal: a duplicate, silently ignored
	assert.Equal(t, 2, e.anomalies(id))

	e.stopTx(s, 102, 500, "Local") // a stop below the start
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	m = e.money(id)
	assert.Equal(t, int64(1000), m.EnergyWh)
	assert.Equal(t, int64(350), m.CostRWF)
	assert.Len(t, e.ledger(id), 1, "round(1000 Wh) = 350 is already billed")
	assert.Equal(t, 3, e.anomalies(id))
	assert.Equal(t, int64(5000-350), e.balance(c).Available)
}

// TestMeter_DuplicateSampleNoDoubleBilling (R45): a replayed tick is a
// no-op: same ledger, same balance, same hold.
func TestMeter_DuplicateSampleNoDoubleBilling(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 103)
	e.meter(s, 103, 2000)
	before, held := e.ledger(id), e.balance(c)
	for range 3 {
		e.meter(s, 103, 2000)
	}
	assert.Equal(t, before, e.ledger(id))
	assert.Equal(t, held, e.balance(c))
	assert.Zero(t, e.anomalies(id))
	require.NoError(t, e.ws.Verify(e.ctx, c.walletID))
}

// TestMeter_ConcurrentSamplesBillOnce: samples racing (some duplicated, out
// of order) end with exactly the floor of the highest energy billed, one
// entry per cumulative cost, and a consistent ledger. Run with -count=50.
func TestMeter_ConcurrentSamplesBillOnce(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 104)
	var samples []int64
	for i := 1; i <= 8; i++ {
		samples = append(samples, 1000+int64(i)*250, 1000+int64(i)*250)
	}
	rand.Shuffle(len(samples), func(i, j int) { samples[i], samples[j] = samples[j], samples[i] })
	var wg sync.WaitGroup
	for _, wh := range samples {
		wg.Go(func() {
			assert.NoError(t, e.svc.OnMeter(e.ctx, ocpp.MeterSample{ChargerID: s.chargerID, ConnectorNo: 1,
				OCPPTxID: 104, EnergyWh: wh, At: e.clk.Now()}))
		})
	}
	wg.Wait()
	m := e.money(id)
	assert.Equal(t, int64(2000), m.EnergyWh)
	assert.Equal(t, int64(700), m.CostRWF)
	assert.Equal(t, int64(700), e.billed(id))
	keys := map[string]bool{}
	for _, l := range e.ledger(id) {
		assert.False(t, keys[l.Key], "key %s used twice", l.Key)
		keys[l.Key] = true
	}
	require.NoError(t, e.ws.Verify(e.ctx, c.walletID))
}

// TestAutoStop_LowBalance (P7): the stop goes out when what is left of the
// hold is 100 RWF or less, from the service's own goroutine (R97).
func TestAutoStop_LowBalance(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(600)
	id := e.charging(s, c, 105)
	e.meter(s, 105, 1000+1426) // 499 billed, 101 left
	e.settle()
	assert.Empty(t, e.cmd.stopCalls())
	assert.Equal(t, sessions.StateCharging, e.state(id))

	e.cmd.gate = make(chan struct{})
	e.cmd.entered = make(chan struct{}, 1)
	e.meter(s, 105, 1000+1429) // 500 billed, 100 left: OnMeter returns before the command answers
	select {
	case <-e.cmd.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("RemoteStop was never sent")
	}
	assert.EqualValues(t, 1, e.cmd.inFlight.Load())
	close(e.cmd.gate)
	e.settle()
	assert.Equal(t, []stopCall{{s.chargerID, 105}}, e.cmd.stopCalls())
	assert.Equal(t, sessions.StateStopping, e.state(id))
	assert.Equal(t, "low_balance", e.stopReason(id))
	assert.False(t, e.holdReleased(id), "completed only on StopTransaction")
}

// TestAutoStop_MaxDuration: the watchdog stops a session at the tariff's
// MaxSessionMinutes (240) since it started.
func TestAutoStop_MaxDuration(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(5000), 106)
	e.clk.Advance(240*time.Minute - time.Second)
	n, err := e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	e.clk.Advance(time.Second)
	n, err = e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	e.settle()
	assert.Equal(t, sessions.StateStopping, e.state(id))
	assert.Equal(t, "max_duration", e.stopReason(id))
	assert.Equal(t, 1, e.stopsFor(106))

	n, err = e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "a stopping session is not stopped again")
	e.settle()
	assert.Equal(t, 1, e.stopsFor(106))
}

// TestAutoStop_MaxEnergy: the session stops at the tariff's MaxSessionWh
// (60000).
func TestAutoStop_MaxEnergy(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	id := e.charging(s, e.customer(50000), 107)
	e.meter(s, 107, 1000+59999)
	e.settle()
	assert.Equal(t, sessions.StateCharging, e.state(id))
	e.meter(s, 107, 1000+60000)
	e.settle()
	assert.Equal(t, sessions.StateStopping, e.state(id))
	assert.Equal(t, "max_energy", e.stopReason(id))
}

// TestAutoStop_Fault: a Faulted connector (or charger, connector 0) stops
// its charging sessions; the watchdog also stops one whose connector is
// recorded Faulted.
func TestAutoStop_Fault(t *testing.T) {
	e := newEnv(t)
	a, b, w := e.site(), e.site(), e.site()
	ida := e.charging(a, e.customer(5000), 108)
	idb := e.charging(b, e.customer(5000), 109)
	idw := e.charging(w, e.customer(5000), 110)

	require.NoError(t, e.svc.OnStatus(e.ctx, a.chargerID, 2, "Faulted", "GroundFailure", e.clk.Now()))
	e.settle()
	assert.Equal(t, sessions.StateCharging, e.state(ida), "another connector's fault")
	require.NoError(t, e.svc.OnStatus(e.ctx, a.chargerID, 1, "Faulted", "GroundFailure", e.clk.Now()))
	require.NoError(t, e.svc.OnStatus(e.ctx, b.chargerID, 0, "Faulted", "InternalError", e.clk.Now()))
	e.settle()
	assert.Equal(t, sessions.StateStopping, e.state(ida))
	assert.Equal(t, "charger_fault", e.stopReason(ida))
	assert.Equal(t, sessions.StateStopping, e.state(idb))
	assert.Equal(t, "charger_fault", e.stopReason(idb))

	e.exec(`UPDATE connectors SET ocpp_status = 'Faulted' WHERE id = $1`, w.conn[1])
	n, err := e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	e.settle()
	assert.Equal(t, sessions.StateStopping, e.state(idw))
	assert.Equal(t, "charger_fault", e.stopReason(idw))
}

// TestAutoStop_CableUnplugged (P7): the charger ends the transaction itself
// (EVDisconnected); the session completes and settles.
func TestAutoStop_CableUnplugged(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 111)
	e.meter(s, 111, 2000)
	e.stopTx(s, 111, 2100, "EVDisconnected")
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, "EVDisconnected", e.stopReason(id))
	assert.Equal(t, int64(385), e.money(id).CostRWF)
	assert.Equal(t, int64(5000-385), e.balance(c).Available)
}

// TestStopConfirmedOnlyOnStopTransaction: an accepted RemoteStop leaves the
// session stopping (still metered and billed, hold kept) until the charger's
// StopTransaction completes it; the asked-for reason is kept.
func TestStopConfirmedOnlyOnStopTransaction(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 112)
	e.meter(s, 112, 2000)
	require.Equal(t, http.StatusAccepted, e.stop(c.token, id).status)
	e.settle()
	assert.Equal(t, sessions.StateStopping, e.state(id))

	e.meter(s, 112, 2500) // the car still draws until the charger stops
	e.clk.Advance(time.Minute)
	_, err := e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	_, err = e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(t, err)
	e.settle()
	assert.Equal(t, sessions.StateStopping, e.state(id))
	assert.False(t, e.holdReleased(id))
	assert.Equal(t, int64(525), e.billed(id))

	e.stopTx(s, 112, 2600, "Remote")
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, "guest_request", e.stopReason(id))
	assert.Equal(t, int64(560), e.billed(id))
	assert.True(t, e.holdReleased(id))
}

// TestStopTransactionReplayed_NoDoubleSettlement: a second StopTransaction
// (even with another reading) settles nothing more and issues no second
// receipt.
func TestStopTransactionReplayed_NoDoubleSettlement(t *testing.T) {
	spy := &receiptsSpy{}
	e := newEnv(t, withReceipts(spy))
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 113)
	e.meter(s, 113, 2234)
	e.stopTx(s, 113, 2234, "Local")
	lines, bal := e.ledger(id), e.balance(c)
	for _, wh := range []int64{2234, 3000} {
		require.NoError(t, e.svc.OnTransactionStopped(e.ctx, ocpp.StopTx{ChargerID: s.chargerID, OCPPTxID: 113,
			MeterStopWh: wh, Reason: "Local", At: e.clk.Now()}))
	}
	_, err := e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, lines, e.ledger(id))
	assert.Equal(t, bal, e.balance(c))
	assert.Equal(t, 1, spy.count())
	assert.Equal(t, int64(1234), e.money(id).EnergyWh)
}

// TestSettlement_ShortHold_RecordsUnbilledNeverNegative: what the hold
// cannot cover is stored as unbilled_rwf with an alert; the wallet stops at
// zero.
func TestSettlement_ShortHold_RecordsUnbilledNeverNegative(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(600)
	id := e.charging(s, c, 114)
	e.meter(s, 114, 2000)           // 350 billed, 250 left
	e.stopTx(s, 114, 4000, "Local") // 3000 Wh = 1050
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	m := e.money(id)
	assert.Equal(t, int64(1050), m.CostRWF)
	assert.Equal(t, int64(450), m.UnbilledRWF)
	assert.Equal(t, int64(600), e.billed(id))
	b := e.balance(c)
	assert.Zero(t, b.Total)
	assert.Zero(t, b.Held)
	assert.Equal(t, 1, e.alerts("unbilled_shortfall", subject(id)))
	require.NoError(t, e.ws.Verify(e.ctx, c.walletID))
}

// TestWalletLedgerSumEqualsBalanceAfterSession: after each of several
// sessions the ledger sums to the balance and no hold is left.
func TestWalletLedgerSumEqualsBalanceAfterSession(t *testing.T) {
	e := newEnv(t)
	c := e.customer(5000)
	want := int64(5000)
	for i, wh := range []int64{1234, 2001, 999} {
		s := e.site()
		tx := 120 + i
		id := e.charging(s, c, tx)
		e.meter(s, tx, 1000+wh/2)
		e.meter(s, tx, 1000+wh)
		e.stopTx(s, tx, 1000+wh, "Local")
		require.Equal(t, sessions.StateCompleted, e.state(id))
		want -= (wh*350 + 500) / 1000
		b := e.balance(c)
		assert.Equal(t, want, b.Total, "session %d", i)
		assert.Zero(t, b.Held)
		require.NoError(t, e.ws.Verify(e.ctx, c.walletID))
	}
}

// TestSettlement_ReceiptFailureRollsBack_WatchdogSettlesLater: settlement
// and the receipt are one transaction; when it fails the watchdog settles
// from the recorded StopTransaction.
func TestSettlement_ReceiptFailureRollsBack_WatchdogSettlesLater(t *testing.T) {
	spy := &receiptsSpy{}
	e := newEnv(t, withReceipts(spy))
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 115)
	e.meter(s, 115, 2000)
	spy.fail.Store(true)
	e.exec(`UPDATE ocpp_transactions SET stopped_at = $2, meter_stop_wh = 2234, stop_reason = 'Local' WHERE ocpp_tx_id = $1`,
		115, e.clk.Now())
	err := e.svc.OnTransactionStopped(e.ctx, ocpp.StopTx{ChargerID: s.chargerID, OCPPTxID: 115, MeterStopWh: 2234,
		Reason: "Local", At: e.clk.Now()})
	require.ErrorIs(t, err, errReceipt)
	assert.Equal(t, sessions.StateCharging, e.state(id))
	assert.Len(t, e.ledger(id), 1)
	assert.False(t, e.holdReleased(id))

	spy.fail.Store(false)
	n, err := e.svc.CheckLimits(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, int64(432), e.billed(id))
	assert.True(t, e.holdReleased(id))
}
