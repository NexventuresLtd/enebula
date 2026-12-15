package sim

import (
	"crypto/x509"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSim_BootsAndHeartbeats(t *testing.T) {
	r := newRig(t).start()

	// BootNotification first, as an EnebulaSim charger, with Basic auth and the ocpp1.6 subprotocol.
	all := r.csms.all()
	require.Equal(t, "BootNotification", all[0].action)
	boot := all[0]
	assert.Equal(t, "EnebulaSim", boot.str("chargePointVendor"))
	assert.Equal(t, "Sim-36kW", boot.str("chargePointModel"))
	assert.Equal(t, "SIM-DOVE-01", boot.str("chargePointSerialNumber"))
	assert.Equal(t, "sim-test", boot.str("firmwareVersion"))
	r.csms.mu.Lock()
	assert.Equal(t, "ocpp1.6", r.csms.subprotocol)
	r.csms.mu.Unlock()

	// Then StatusNotification Available for connector 0 and the connector.
	assert.Equal(t, []string{"0:Available", "1:Available"}, r.csms.statuses())
	assert.Empty(t, r.csms.of("Heartbeat"), "no heartbeat before the interval passed")

	// The heartbeat period is the interval of the BootNotification confirmation (30 s).
	r.advanceTo(t0.Add(30 * time.Second))
	r.csms.waitN("Heartbeat", 1)
	r.clk.Advance(30 * time.Second)
	r.csms.waitN("Heartbeat", 2)
	assert.Len(t, r.csms.of("BootNotification"), 1)
}

func TestSim_HeartbeatOverrideReplacesTheGatewaysInterval(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.HeartbeatOverride = 5 * time.Second }).start()
	r.advanceTo(t0.Add(5 * time.Second))
	r.csms.waitN("Heartbeat", 1)
}

func TestSim_RemoteStartStartsTransactionAndMeters(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.MeterStartWh = 1000 }).start()

	require.Equal(t, "Accepted", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))
	assert.Empty(t, r.csms.of("StartTransaction"), "nothing happens until the car is plugged in")

	// Plug-in delay passes: Preparing, then StartTransaction.
	r.advanceTo(t0.Add(3 * time.Second))
	start := r.csms.waitN("StartTransaction", 1)[0]
	assert.EqualValues(t, 1, start.num("connectorId"))
	assert.Equal(t, testTag, start.str("idTag"))
	assert.EqualValues(t, 1000, start.num("meterStart"))
	assert.Equal(t, "2026-12-14T08:00:03.000Z", start.str("timestamp"))

	// Charging (and the meter) only after the CSMS accepted the tag.
	r.waitStatus("1:Charging", 1)
	assert.Equal(t, []string{"0:Available", "1:Available", "1:Preparing", "1:Charging"}, r.csms.statuses())
	var order []string
	for _, f := range r.csms.all() {
		order = append(order, f.action+":"+f.str("status"))
	}
	assert.Equal(t, []string{"BootNotification:", "StatusNotification:Available", "StatusNotification:Available",
		"StatusNotification:Preparing", "StartTransaction:", "StatusNotification:Charging"}, order,
		"Preparing precedes StartTransaction, Charging follows its confirmation")
	txID := r.csms.lastTx()

	// MeterValues every interval: energy in Wh (monotonic, start + power x time) and power in W.
	for k := int64(1); k <= 5; k++ {
		f := r.tick()
		assert.EqualValues(t, txID, f.num("transactionId"))
		assert.EqualValues(t, 1, f.num("connectorId"))
		assert.Equal(t, 1000+k, energy(t, f), "36 kW is exactly 1 Wh per 100 ms")
		p, unit := f.sample("Power.Active.Import")
		assert.Equal(t, "36000", p)
		assert.Equal(t, "W", unit)
		assert.Equal(t, t0.Add(3*time.Second+time.Duration(k)*100*time.Millisecond).Format("2006-01-02T15:04:05.000Z"),
			f.str("meterValue", 0, "timestamp"), "stamped with the sample's own time")
	}
}

func TestSim_RemoteStopSendsStopTransaction(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.MeterStartWh = 500 }).start()
	txID := r.startSession(1)
	r.tick()
	last := r.tick()
	require.EqualValues(t, 502, energy(t, last))

	// A transaction id that is not running is refused and nothing stops.
	assert.Equal(t, "Rejected", r.csms.status("RemoteStopTransaction", map[string]any{"transactionId": txID + 1}))
	assert.Empty(t, r.csms.of("StopTransaction"))

	require.Equal(t, "Accepted", r.csms.status("RemoteStopTransaction", map[string]any{"transactionId": txID}))
	stop := r.csms.waitN("StopTransaction", 1)[0]
	assert.EqualValues(t, txID, stop.num("transactionId"))
	assert.EqualValues(t, 502, stop.num("meterStop"), "the register at the moment of the stop")
	assert.Equal(t, "Remote", stop.str("reason"))
	assert.Equal(t, "2026-12-14T08:00:03.200Z", stop.str("timestamp"))

	// Finishing, then Available once the car is unplugged.
	r.waitStatus("1:Finishing", 1)
	r.advanceTo(r.clk.Now().Add(2 * time.Second))
	r.waitStatus("1:Available", 2)
	n := len(r.csms.of("MeterValues"))
	r.clk.Advance(time.Second)
	assert.Len(t, r.csms.of("MeterValues"), n, "no energy after the stop")
}

func TestSim_EnergyMonotonic(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.MeterStartWh = 10_000 }).start()
	var readings []int64

	for session := 1; session <= 2; session++ {
		txID := r.startSession(1)
		for i := 0; i < 3; i++ {
			readings = append(readings, energy(t, r.tick()))
		}
		require.Equal(t, "Accepted", r.csms.status("RemoteStopTransaction", map[string]any{"transactionId": txID}))
		stops := r.csms.waitN("StopTransaction", session)
		readings = append(readings, stops[session-1].num("meterStop"))
		r.waitStatus("1:Finishing", session)
		r.advanceTo(r.clk.Now().Add(2 * time.Second))
		r.waitStatus("1:Available", session+1)
	}

	// A Reset (the charger reconnects and boots again) keeps the register.
	require.Equal(t, "Accepted", r.csms.status("Reset", map[string]any{"type": "Soft"}))
	r.advanceTo(r.clk.Now().Add(resetGrace)) // it answers first, then closes
	r.advanceTo(r.clk.Now().Add(time.Second))
	r.csms.waitN("BootNotification", 2)
	r.waitStatus("1:Available", 4)
	r.startSession(1)
	starts := r.csms.waitN("StartTransaction", 3)
	readings = append(readings, starts[2].num("meterStart"), energy(t, r.tick()))

	for i := 1; i < len(readings); i++ {
		assert.GreaterOrEqual(t, readings[i], readings[i-1], "register went down at %d: %v", i, readings)
	}
	assert.Greater(t, readings[len(readings)-1], readings[0])
	assert.EqualValues(t, 10_000+3+3+1, readings[len(readings)-1], "10 000 Wh start plus every Wh delivered, none lost or counted twice")
}

func TestSim_FaultScenario(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.Scenario = ScenarioFault; c.MeterStartWh = 100 }).start()
	txID := r.startSession(1)
	first := r.tick()
	require.EqualValues(t, 101, energy(t, first))

	// After the first MeterValues: Faulted (GroundFailure), then StopTransaction EmergencyStop.
	r.waitStatus("1:Faulted:GroundFailure", 1)
	stop := r.csms.waitN("StopTransaction", 1)[0]
	assert.EqualValues(t, txID, stop.num("transactionId"))
	assert.Equal(t, "EmergencyStop", stop.str("reason"))
	assert.EqualValues(t, 101, stop.num("meterStop"), "no energy is delivered after the fault")
	var seq []string
	for _, f := range r.csms.all() {
		if f.action == "MeterValues" || f.action == "StopTransaction" || (f.action == "StatusNotification" && f.str("status") == "Faulted") {
			seq = append(seq, f.action+":"+f.str("status"))
		}
	}
	assert.Equal(t, []string{"MeterValues:", "StatusNotification:Faulted", "StopTransaction:"}, seq)

	// It stays faulted: no more samples, no new session.
	r.clk.Advance(time.Second)
	r.clk.Advance(time.Second)
	assert.Len(t, r.csms.of("MeterValues"), 1)
	assert.Equal(t, "Rejected", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))

	// A Reset clears the fault: the charger boots again and announces Available.
	require.Equal(t, "Accepted", r.csms.status("Reset", map[string]any{"type": "Hard"}))
	r.advanceTo(r.clk.Now().Add(resetGrace))
	r.advanceTo(r.clk.Now().Add(time.Second))
	r.csms.waitN("BootNotification", 2)
	r.waitStatus("1:Available", 2)
	assert.Equal(t, "Accepted", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))
}

func TestSim_DropReconnectsWithBackoff(t *testing.T) {
	r := newRig(t, func(c *SimConfig) {
		c.Scenario = ScenarioDrop
		c.MeterInterval = time.Second
		c.DropAfter = 2500 * time.Millisecond
		c.MeterStartWh = 0
	}).start()
	txID := r.startSession(1) // charging from 08:00:03
	r.csms.set(func(c *csms) { c.refuseUpgrades = 2 })

	r.tick() // 04
	r.tick() // 05
	live := len(r.csms.of("MeterValues"))
	r.waitDelivered()
	r.advanceTo(t0.Add(5500 * time.Millisecond))        // the socket is cut now
	r.clk.waitTimerAt(t, t0.Add(6500*time.Millisecond)) // it will try again in 1 s

	// While offline the meter keeps running and its samples are queued.
	r.advanceTo(t0.Add(6 * time.Second))
	r.advanceTo(t0.Add(6500 * time.Millisecond))        // backoff 1 s over: refused (503)
	r.clk.waitTimerAt(t, t0.Add(8500*time.Millisecond)) // the next wait is 2 s
	r.advanceTo(t0.Add(7 * time.Second))
	r.advanceTo(t0.Add(8 * time.Second))
	r.advanceTo(t0.Add(8500 * time.Millisecond))         // backoff 2 s over: refused again
	r.clk.waitTimerAt(t, t0.Add(12500*time.Millisecond)) // and now 4 s
	r.advanceTo(t0.Add(9 * time.Second))
	r.advanceTo(t0.Add(10 * time.Second))
	r.advanceTo(t0.Add(11 * time.Second))
	r.advanceTo(t0.Add(12 * time.Second))
	r.advanceTo(t0.Add(12500 * time.Millisecond)) // backoff 4 s over: this attempt is accepted

	boots := r.csms.waitN("BootNotification", 2)
	assert.EqualValues(t, 2, boots[1].conn)
	assert.Equal(t, 4, r.csms.upgradeCount(), "the first connection, two refused attempts, then the reconnection")
	assert.Equal(t, websocket.CloseAbnormalClosure, r.csms.closeCode(1), "the socket was cut (1006: gone without a close frame)")

	// Backoff: 1 s, 2 s, 4 s (no jitter here), each logged.
	var waits []float64
	for _, l := range r.logLines() {
		if v, ok := l["retry_in"].(float64); ok && (l["message"] == "connection lost: reconnecting" || l["message"] == "could not connect to the gateway") {
			waits = append(waits, v)
		}
	}
	assert.Equal(t, []float64{1000, 2000, 4000}, waits)

	// The queued samples are replayed in order with their original timestamps, after the new BootNotification.
	r.csms.waitN("MeterValues", live+7)
	var replay []frame
	for _, f := range r.csms.all() {
		if f.conn == 2 {
			replay = append(replay, f)
		}
	}
	require.Equal(t, "BootNotification", replay[0].action)
	var times []string
	var values []int64
	for _, f := range replay[1:] {
		if f.action != "MeterValues" {
			break
		}
		assert.EqualValues(t, txID, f.num("transactionId"))
		times = append(times, f.str("meterValue", 0, "timestamp"))
		values = append(values, energy(t, f))
	}
	assert.Equal(t, []string{"2026-12-14T08:00:06.000Z", "2026-12-14T08:00:07.000Z", "2026-12-14T08:00:08.000Z",
		"2026-12-14T08:00:09.000Z", "2026-12-14T08:00:10.000Z", "2026-12-14T08:00:11.000Z", "2026-12-14T08:00:12.000Z"}, times)
	assert.Equal(t, []int64{30, 40, 50, 60, 70, 80, 90}, values, "36 kW is 10 Wh per second; energy kept accumulating offline")

	// After the replay the current status is announced again, and the session carries on.
	r.waitStatus("1:Charging", 2)
	r.advanceTo(t0.Add(13 * time.Second))
	f := r.csms.waitN("MeterValues", live+8)[live+7]
	assert.EqualValues(t, 100, energy(t, f))
	assert.EqualValues(t, 2, f.conn)
	assert.Len(t, r.csms.of("StartTransaction"), 1, "the transaction was kept, not restarted")
	require.Equal(t, "Accepted", r.csms.status("RemoteStopTransaction", map[string]any{"transactionId": txID}))
}

func TestSim_DropReplaysAStopTransactionThatWasPending(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.MeterStartWh = 200 }).start()
	txID := r.startSession(1)
	r.tick()
	r.tick()
	// The CSMS receives the StopTransaction and hangs up without answering it.
	r.csms.set(func(c *csms) { c.hangUp["StopTransaction"] = 1 })
	require.Equal(t, "Accepted", r.csms.status("RemoteStopTransaction", map[string]any{"transactionId": txID}))
	first := r.csms.waitN("StopTransaction", 1)[0]

	r.advanceTo(r.clk.Now().Add(time.Second)) // reconnect after the backoff
	stops := r.csms.waitN("StopTransaction", 2)
	assert.EqualValues(t, 2, stops[1].conn)
	assert.Equal(t, first.payload, stops[1].payload, "the replayed stop carries the original reading and timestamp")
	assert.Equal(t, "2026-12-14T08:00:03.200Z", stops[1].str("timestamp"))
	assert.EqualValues(t, 202, stops[1].num("meterStop"))

	// Order on the new connection: BootNotification, the stop, then Finishing.
	r.waitStatus("1:Finishing", 1)
	var conn2 []string
	for _, f := range r.csms.all() {
		if f.conn == 2 {
			conn2 = append(conn2, f.action+":"+f.str("status"))
		}
	}
	require.GreaterOrEqual(t, len(conn2), 3)
	assert.Equal(t, []string{"BootNotification:", "StopTransaction:", "StatusNotification:Finishing"}, conn2[:3])
}

func TestSim_WrongPasswordIsFatalAndNotRetried(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.Password = "not-the-password" })
	r.run()
	var err error
	select {
	case err = <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run kept going after a 401")
	}
	r.closed = true

	var fe *FatalError
	require.ErrorAs(t, err, &fe)
	assert.Equal(t, 401, fe.HTTPStatus)
	assert.ErrorIs(t, err, ErrAuthRefused)
	assert.Contains(t, err.Error(), "401")
	assert.NotContains(t, err.Error(), "not-the-password")
	assert.NotContains(t, r.logs.String(), "not-the-password")

	r.clk.Advance(time.Hour)
	assert.Equal(t, 1, r.csms.upgradeCount(), "no retry loop")
	select {
	case <-r.sim.Booted():
		t.Fatal("it booted")
	default:
	}
}

func TestSim_CredentialsRotatedWhileRunningIsFatal(t *testing.T) {
	r := newRig(t).start()
	r.csms.set(func(c *csms) { c.password = "rotated" })
	r.csms.drop()
	r.advanceTo(r.clk.Now().Add(time.Second)) // the reconnection attempt
	select {
	case err := <-r.done:
		r.closed = true
		assert.ErrorIs(t, err, ErrAuthRefused)
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not give up after the credentials were refused")
	}
	assert.Equal(t, 2, r.csms.upgradeCount())
}

func TestSim_WrongPathAndForbiddenAreFatalToo(t *testing.T) {
	for _, status := range []int{403, 404} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := newRig(t)
			r.csms.set(func(c *csms) { c.authStatus = status })
			r.run()
			select {
			case err := <-r.done:
				r.closed = true
				var fe *FatalError
				require.ErrorAs(t, err, &fe)
				assert.Equal(t, status, fe.HTTPStatus)
			case <-time.After(5 * time.Second):
				t.Fatal("Run kept retrying")
			}
		})
	}
}

func TestSim_ServerErrorsAreRetried(t *testing.T) {
	r := newRig(t)
	r.csms.set(func(c *csms) { c.refuseUpgrades = 1 })
	r.run()
	r.csms.wait("the first, refused attempt", func() bool { return r.csms.upgrades >= 1 })
	r.advanceTo(t0.Add(time.Second))
	select {
	case <-r.sim.Booted():
	case <-time.After(5 * time.Second):
		t.Fatal("it did not connect after the 503")
	}
}

func TestSim_RemoteStartRejectedWhenBusy(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.Connectors = 2 }).start()
	start := func(connector int) string {
		return r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": connector, "idTag": testTag})
	}
	assert.Equal(t, "Rejected", start(3), "no such connector")
	require.Equal(t, "Accepted", start(1))
	assert.Equal(t, "Rejected", start(1), "waiting for the car to be plugged in")

	r.advanceTo(t0.Add(3 * time.Second))
	r.waitStatus("1:Charging", 1)
	assert.Equal(t, "Rejected", start(1), "charging")
	assert.Equal(t, "Accepted", start(2), "the other connector is free")
	// Without a connectorId the charger picks a free one: none is left.
	assert.Equal(t, "Rejected", r.csms.status("RemoteStartTransaction", map[string]any{"idTag": testTag}))

	// Stop it: Finishing is still not available, Available is.
	txID := r.csms.lastTx()
	require.Equal(t, "Accepted", r.csms.status("RemoteStopTransaction", map[string]any{"transactionId": txID}))
	r.waitStatus("1:Finishing", 1)
	assert.Equal(t, "Rejected", start(1), "unplugging")
	r.advanceTo(r.clk.Now().Add(2 * time.Second))
	r.waitStatus("1:Available", 2)
	assert.Equal(t, "Accepted", start(1))
}

func TestSim_ChangeAvailability(t *testing.T) {
	r := newRig(t).start()
	change := func(connector int, typ string) string {
		return r.csms.status("ChangeAvailability", map[string]any{"connectorId": connector, "type": typ})
	}

	// Idle and Inoperative: Unavailable at once, and no session can start.
	assert.Equal(t, "Accepted", change(1, "Inoperative"))
	r.waitStatus("1:Unavailable", 1)
	assert.Equal(t, "Rejected", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))
	assert.Equal(t, "Accepted", change(1, "Operative"))
	r.waitStatus("1:Available", 2)

	// A connector that does not exist.
	assert.Equal(t, "Rejected", change(2, "Inoperative"))

	// During a session Inoperative is Scheduled and applies when it ends.
	txID := r.startSession(1)
	assert.Equal(t, "Scheduled", change(1, "Inoperative"))
	assert.Equal(t, 1, r.countStatus("1:Unavailable"), "still charging: nothing changes yet")
	require.Equal(t, "Accepted", r.csms.status("RemoteStopTransaction", map[string]any{"transactionId": txID}))
	r.waitStatus("1:Finishing", 1)
	r.advanceTo(r.clk.Now().Add(2 * time.Second))
	r.waitStatus("1:Unavailable", 2)

	// The whole charger (connector 0).
	assert.Equal(t, "Accepted", change(0, "Operative"))
	r.waitStatus("1:Available", 3)
	assert.Equal(t, "Accepted", change(0, "Inoperative"))
	r.waitStatus("0:Unavailable", 1)
	r.waitStatus("1:Unavailable", 3)
}

func TestSim_UnsupportedRequestsAreAnsweredNotSupported(t *testing.T) {
	r := newRig(t).start()

	_, ce := r.csms.call("TriggerMessage", map[string]any{"requestedMessage": "BootNotification"})
	require.NotNil(t, ce)
	assert.Equal(t, "NotSupported", ce.code)

	_, ce = r.csms.call("Frobnicate", map[string]any{})
	require.NotNil(t, ce)
	assert.Equal(t, "NotSupported", ce.code)

	res, ce := r.csms.call("DataTransfer", map[string]any{"vendorId": "acme"})
	require.Nil(t, ce)
	assert.Equal(t, "UnknownVendorId", res["status"])
	assert.Equal(t, "NotSupported", r.csms.status("ChangeConfiguration", map[string]any{"key": "HeartbeatInterval", "value": "10"}))
	assert.Equal(t, "Rejected", r.csms.status("ClearCache", map[string]any{}))
	assert.Equal(t, "NotSupported", r.csms.status("UnlockConnector", map[string]any{"connectorId": 1}))
	_, ce = r.csms.call("GetConfiguration", map[string]any{})
	assert.Nil(t, ce)

	// Still alive and working.
	assert.Equal(t, "Accepted", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))
	r.advanceTo(t0.Add(3 * time.Second))
	r.csms.waitN("StartTransaction", 1)
}

func TestSim_TagNotAcceptedStopsTheTransaction(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.MeterStartWh = 50 }).start()
	r.csms.set(func(c *csms) { c.tagStatus = "Blocked" })
	require.Equal(t, "Accepted", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))
	r.advanceTo(t0.Add(3 * time.Second))

	stop := r.csms.waitN("StopTransaction", 1)[0]
	assert.Equal(t, "DeAuthorized", stop.str("reason"))
	assert.EqualValues(t, 50, stop.num("meterStop"), "nothing was delivered")
	r.waitStatus("1:Finishing", 1)
	r.advanceTo(r.clk.Now().Add(2 * time.Second))
	r.waitStatus("1:Available", 2)
	assert.Empty(t, r.csms.of("MeterValues"))
	assert.NotContains(t, r.csms.statuses(), "1:Charging")
}

func TestSim_ShutdownClosesCleanlyAndDoesNotStopTheTransaction(t *testing.T) {
	r := newRig(t).start()
	r.startSession(1)
	r.tick()

	require.NoError(t, r.stop(), "a cancelled context is a normal end")
	assert.Equal(t, 1000, r.csms.closeCode(1), "closed with a normal close frame")
	assert.Empty(t, r.csms.of("StopTransaction"), "a simulated unplug is not a stop")
}

func TestSim_TransactionMessagesAreRetriedAfterAnError(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.RetryInterval = 2 * time.Second }).start()
	r.csms.set(func(c *csms) { c.callError["StartTransaction"] = 1 })
	require.Equal(t, "Accepted", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))
	r.advanceTo(t0.Add(3 * time.Second))
	first := r.csms.waitN("StartTransaction", 1)[0]

	r.advanceTo(r.clk.Now().Add(2 * time.Second))
	second := r.csms.waitN("StartTransaction", 2)[1]
	assert.Equal(t, first.payload, second.payload, "the same start, with its original timestamp")
	r.waitStatus("1:Charging", 1)
}

func TestSim_GivesUpOnAStartTheCSMSNeverAccepts(t *testing.T) {
	r := newRig(t, func(c *SimConfig) { c.RetryInterval = time.Second }).start()
	r.csms.set(func(c *csms) { c.callError["StartTransaction"] = 3 })
	require.Equal(t, "Accepted", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))
	r.advanceTo(t0.Add(3 * time.Second))
	r.csms.waitN("StartTransaction", 1)
	r.advanceTo(r.clk.Now().Add(time.Second))
	r.csms.waitN("StartTransaction", 2)
	r.advanceTo(r.clk.Now().Add(time.Second))
	r.csms.waitN("StartTransaction", 3)

	// Three refusals: the transaction is dropped and the connector is free again.
	r.waitStatus("1:Available", 2)
	assert.Empty(t, r.csms.of("StopTransaction"), "the CSMS never knew this transaction")
	assert.Equal(t, "Accepted", r.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))
}

func TestSim_BootRejectedIsRetriedAfterTheInterval(t *testing.T) {
	r := newRig(t)
	r.csms.set(func(c *csms) { c.bootStatus = "Rejected"; c.interval = 20 })
	r.run()
	r.csms.waitN("BootNotification", 1)
	select {
	case <-r.sim.Booted():
		t.Fatal("booted although the gateway rejected it")
	default:
	}
	assert.Len(t, r.csms.all(), 1, "nothing but BootNotification is sent before it is accepted")

	r.csms.set(func(c *csms) { c.bootStatus = "Accepted" })
	r.advanceTo(t0.Add(20 * time.Second))
	r.csms.waitN("BootNotification", 2)
	select {
	case <-r.sim.Booted():
	case <-time.After(5 * time.Second):
		t.Fatal("it did not boot after being accepted")
	}
	r.csms.waitStatuses(2)
}

func TestSim_StateFileContinuesTheRegister(t *testing.T) {
	file := t.TempDir() + "/state.json"
	withState := func(c *SimConfig) { c.StateFile = file; c.MeterStartWh = 5000 }

	r1 := newRig(t, withState).start()
	r1.startSession(1)
	r1.tick()
	last := energy(t, r1.tick())
	require.EqualValues(t, 5002, last)
	require.NoError(t, r1.stop())

	// A new process (new rig) starts from the saved register, whatever --meter-start-wh says.
	r2 := newRig(t, withState, func(c *SimConfig) { c.MeterStartWh = 0 }).start()
	require.Equal(t, "Accepted", r2.csms.status("RemoteStartTransaction", map[string]any{"connectorId": 1, "idTag": testTag}))
	r2.advanceTo(t0.Add(3 * time.Second))
	start := r2.csms.waitN("StartTransaction", 1)[0]
	assert.EqualValues(t, 5002, start.num("meterStart"))
}

func TestSim_InvalidConfigurationIsReportedByRun(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Password = "x"
	cfg.ID = "bad id!"
	err := New(cfg).Run(t.Context())
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "charger id"), err.Error())

	var fe *FatalError
	assert.False(t, errors.As(err, &fe))
}

func TestSim_ConnectsOverTLSWithBasicAuth(t *testing.T) {
	cs := newCSMSWith(t, true)
	require.True(t, strings.HasPrefix(cs.url(), "wss://"))
	pool := x509.NewCertPool()
	pool.AddCert(cs.srv.Certificate())
	r := newRigWith(t, cs, func(c *SimConfig) { c.RootCAs = pool }).start()
	assert.Equal(t, "BootNotification", r.csms.all()[0].action)
}

func TestSim_DoesNotTrustAnUnknownCertificate(t *testing.T) {
	cs := newCSMSWith(t, true) // self-signed, and the simulator is not told to trust it
	r := newRigWith(t, cs)
	r.run()
	require.Eventually(t, func() bool { return strings.Contains(r.logs.String(), "could not connect to the gateway") },
		5*time.Second, 5*time.Millisecond)
	select {
	case <-r.sim.Booted():
		t.Fatal("it booted over an untrusted certificate")
	default:
	}
	assert.Zero(t, cs.upgradeCount(), "the handshake failed before any HTTP request, so no credentials were sent")
	assert.NotContains(t, r.logs.String(), testPassword)
}

// simGoroutines lists the goroutines that belong to a simulator (its own code
// and the ocpp-go client's), not the test's fake central system.
func simGoroutines() []string {
	buf := make([]byte, 4<<20)
	buf = buf[:runtime.Stack(buf, true)]
	var out []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "ocpp-go/") || strings.Contains(g, "ocpp-sim/sim.(*Sim)") || strings.Contains(g, "ocpp-sim/sim.(*engine)") ||
			strings.Contains(g, "ocpp-sim/sim.(*conn)") || strings.Contains(g, "ocpp-sim/sim.(*outbox)") {
			out = append(out, g)
		}
	}
	return out
}

func TestSim_StopLeavesNoGoroutinesBehind(t *testing.T) {
	r := newRig(t).start()
	r.startSession(1)
	r.tick()
	r.csms.drop() // a lost connection and a reconnection, then the stop
	r.advanceTo(r.clk.Now().Add(time.Second))
	r.csms.waitN("BootNotification", 2)
	r.waitStatus("1:Charging", 2)
	require.NotEmpty(t, simGoroutines(), "the detector sees a running simulator")
	require.NoError(t, r.stop())
	require.Eventually(t, func() bool { return len(simGoroutines()) == 0 }, 5*time.Second, 10*time.Millisecond,
		"goroutines left running:\n%s", strings.Join(simGoroutines(), "\n\n"))
}
