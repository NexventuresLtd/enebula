package ocpp

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lorenzodonini/ocpp-go/ocpp"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/firmware"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/types"
	"github.com/lorenzodonini/ocpp-go/ocppj"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	tagA = "0123456789abcdef"
	tagB = "fedcba9876543210"
)

func ocppCode(t *testing.T, err error) ocpp.ErrorCode {
	t.Helper()
	var oe *ocpp.Error
	require.True(t, errors.As(err, &oe), "%v", err)
	return oe.Code
}

func TestBoot_AcceptedInterval30(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	conf, err := c.cp.BootNotification("WG-7KW", "WeGood", func(r *core.BootNotificationRequest) {
		r.ChargePointSerialNumber = "SN-0042"
		r.FirmwareVersion = "1.2.3"
	})
	require.NoError(t, err)
	assert.Equal(t, core.RegistrationStatusAccepted, conf.Status)
	assert.Equal(t, 30, conf.Interval, "parity P10: Heartbeat interval 30 s")
	assert.True(t, conf.CurrentTime.Equal(t0), "currentTime is the CSMS (injected) clock, UTC")

	var vendor, model, serial, fw string
	var bootAt time.Time
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT vendor, model, serial_number, firmware_version, last_boot_at
		FROM chargers WHERE id = $1`, f.id).Scan(&vendor, &model, &serial, &fw, &bootAt))
	assert.Equal(t, []string{"WeGood", "WG-7KW", "SN-0042", "1.2.3"}, []string{vendor, model, serial, fw})
	assert.True(t, bootAt.Equal(t0))

	hb, err := c.cp.Heartbeat()
	require.NoError(t, err)
	assert.True(t, hb.CurrentTime.Equal(t0))

	h.flush()
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'BootNotification'
		AND direction = 'in' AND message_type = 2 AND simulated`, f.id))
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'BootNotification'
		AND direction = 'out' AND message_type = 3 AND payload->>'interval' = '30'`, f.id))
}

func TestBoot_IntervalFollowsConfig(t *testing.T) {
	h := newHarness(t)
	h.g.cfg.HeartbeatInterval = 45 * time.Second
	h.start()
	c := h.connect(h.charger(chargerOpt{simulated: true}))
	conf, err := c.cp.BootNotification("M", "V")
	require.NoError(t, err)
	assert.Equal(t, 45, conf.Interval)
}

func TestBoot_SimulatorVendorOnRealChargerRejected(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{}) // not simulated
	c := h.connect(f)
	conf, err := c.cp.BootNotification("Sim", simulatorVendor)
	require.NoError(t, err)
	assert.Equal(t, core.RegistrationStatusRejected, conf.Status)
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM notifications WHERE kind = 'alert' AND code = 'simulator_vendor_mismatch'
		AND data->>'subject_id' = $1`, "charger:"+f.id.String()))
	assert.Equal(t, 0, h.count(`SELECT count(*) FROM chargers WHERE id = $1 AND vendor IS NOT NULL`, f.id))

	_, err = c.cp.StatusNotification(1, core.NoError, core.ChargePointStatusAvailable)
	require.Error(t, err)
	assert.Equal(t, ocppj.SecurityError, ocppCode(t, err), "a rejected charger is not listened to")

	// A simulated charger may report any vendor.
	sim := h.connect(h.charger(chargerOpt{simulated: true}))
	conf, err = sim.cp.BootNotification("WG-7KW", "WeGood")
	require.NoError(t, err)
	assert.Equal(t, core.RegistrationStatusAccepted, conf.Status)
}

func TestStatusNotificationPersisted(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true, connectors: []int{1, 2}})
	c := h.connect(f)
	h.boot(c)
	h.clk.Advance(5 * time.Second)

	_, err := c.cp.StatusNotification(1, core.NoError, core.ChargePointStatusCharging)
	require.NoError(t, err)
	_, err = c.cp.StatusNotification(2, core.GroundFailure, core.ChargePointStatusFaulted)
	require.NoError(t, err)
	var status, code string
	var at time.Time
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT ocpp_status, ocpp_error, status_updated_at FROM connectors
		WHERE charger_id = $1 AND connector_no = 1`, f.id).Scan(&status, &code, &at))
	assert.Equal(t, []string{"Charging", "NoError"}, []string{status, code})
	assert.True(t, at.Equal(t0.Add(5*time.Second)))
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT ocpp_status, ocpp_error FROM connectors
		WHERE charger_id = $1 AND connector_no = 2`, f.id).Scan(&status, &code))
	assert.Equal(t, []string{"Faulted", "GroundFailure"}, []string{status, code})

	// connectorId 0: the charger as a whole. The sink hears it; no connector row changes.
	_, err = c.cp.StatusNotification(0, core.NoError, core.ChargePointStatusUnavailable)
	require.NoError(t, err)
	// An unknown connector: answered, recorded, nothing created.
	_, err = c.cp.StatusNotification(7, core.NoError, core.ChargePointStatusAvailable)
	require.NoError(t, err)
	assert.Equal(t, 2, h.count(`SELECT count(*) FROM connectors WHERE charger_id = $1`, f.id))
	assert.Equal(t, 0, h.count(`SELECT count(*) FROM connectors WHERE charger_id = $1 AND ocpp_status = 'Unavailable'`, f.id))

	got := h.sink.of("status")
	require.Len(t, got, 4)
	assert.Equal(t, []int{1, 2, 0, 7}, []int{got[0].connector, got[1].connector, got[2].connector, got[3].connector})
	assert.Equal(t, "Faulted", got[1].status)
	assert.Equal(t, "GroundFailure", got[1].errCode)
	h.flush()
	assert.Equal(t, 4, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'StatusNotification'
		AND direction = 'in'`, f.id))
}

func TestAuthorize_UnknownIdTagInvalid(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	other := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)

	check := func(tag string) types.AuthorizationStatus {
		conf, err := c.cp.Authorize(tag)
		require.NoError(t, err)
		return conf.IdTagInfo.Status
	}
	assert.Equal(t, types.AuthorizationStatusInvalid, check(tagA), "unknown tag: no free charging")
	assert.Equal(t, types.AuthorizationStatusInvalid, check("NOT-A-HEX-TAG"))

	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	h.authorize(other, 1, tagB, t0.Add(2*time.Minute))
	assert.Equal(t, types.AuthorizationStatusAccepted, check(tagA))
	assert.Equal(t, types.AuthorizationStatusInvalid, check(tagB), "another charger's tag")

	h.clk.Advance(2 * time.Minute) // expires_at is not after now
	assert.Equal(t, types.AuthorizationStatusInvalid, check(tagA), "expired (injected clock)")

	h.flush()
	assert.Zero(t, h.count(`SELECT count(*) FROM charger_events WHERE payload::text LIKE '%' || $1 || '%'`, tagA),
		"id tags are never stored in events as sent")
	assert.NotContains(t, h.logs.String(), tagA)
}

// startTx sends a StartTransaction from the client.
func startTx(t *testing.T, c *client, connector int, tag string, meterStart int, at time.Time) *core.StartTransactionConfirmation {
	t.Helper()
	conf, err := c.cp.StartTransaction(connector, tag, meterStart, dt(at))
	require.NoError(t, err)
	return conf
}

func TestStartTransaction_DuplicateReturnsSameTxID(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))

	first := startTx(t, c, 1, tagA, 1000, t0.Add(-10*time.Second))
	assert.Equal(t, types.AuthorizationStatusAccepted, first.IdTagInfo.Status)
	assert.Positive(t, first.TransactionId)

	// The charger replays the queued message after a reconnect (even after the tag expired).
	c.stop()
	h.clk.Advance(5 * time.Minute)
	c = h.connect(f)
	again := startTx(t, c, 1, tagA, 1000, t0.Add(-10*time.Second))
	assert.Equal(t, types.AuthorizationStatusAccepted, again.IdTagInfo.Status)
	assert.Equal(t, first.TransactionId, again.TransactionId)

	started := h.sink.of("started")
	require.Len(t, started, 1, "the sink hears a transaction once")
	assert.Equal(t, StartTx{ChargerID: f.id, ConnectorNo: 1, IDTag: tagA, MeterStartWh: 1000,
		At: t0.Add(-10 * time.Second), OCPPTxID: first.TransactionId}, started[0].start)
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM ocpp_transactions WHERE charger_id = $1`, f.id))
}

func TestStartTransaction_InvalidTagNoSinkNoTransaction(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true, connectors: []int{1, 2}})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))

	for _, tc := range []struct {
		name      string
		connector int
		tag       string
	}{{"unknown tag", 1, tagB}, {"authorized for another connector", 2, tagA}, {"not a tag", 1, "x"}} {
		conf := startTx(t, c, tc.connector, tc.tag, 0, t0)
		assert.Equal(t, types.AuthorizationStatusInvalid, conf.IdTagInfo.Status, tc.name)
		assert.Positive(t, conf.TransactionId, "%s: a fresh id is always given", tc.name)
	}
	h.clk.Advance(3 * time.Minute)
	conf := startTx(t, c, 1, tagA, 0, t0)
	assert.Equal(t, types.AuthorizationStatusInvalid, conf.IdTagInfo.Status, "expired")

	assert.Empty(t, h.sink.of("started"))
	assert.Zero(t, h.count(`SELECT count(*) FROM ocpp_transactions`))

	// The charger then stops the refused transaction: answered normally, nothing else happens.
	_, err := c.cp.StopTransaction(0, dt(t0), conf.TransactionId)
	require.NoError(t, err)
	assert.Empty(t, h.sink.of("stopped"))
}

func TestStartTransaction_ValidCallsSinkOnceAndConcurrentTx(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	conf := startTx(t, c, 1, tagA, 500, t0)
	require.Equal(t, types.AuthorizationStatusAccepted, conf.IdTagInfo.Status)
	require.Len(t, h.sink.of("started"), 1)
	assert.Equal(t, conf.TransactionId, h.sink.of("started")[0].start.OCPPTxID)

	// A different start with the same tag while the first is open.
	other := startTx(t, c, 1, tagA, 600, t0.Add(time.Second))
	assert.Equal(t, types.AuthorizationStatusConcurrentTx, other.IdTagInfo.Status)
	assert.NotEqual(t, conf.TransactionId, other.TransactionId)
	assert.Len(t, h.sink.of("started"), 1)
}

func TestStartTransaction_ConcurrentDuplicatesOneRow(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	key := h.g.reg.current(f.id).key
	v := h.g.v.(*v16)

	const n = 8
	ids := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			conf, err := v.OnStartTransaction(key, core.NewStartTransactionRequest(1, tagA, 100, dt(t0)))
			if assert.NoError(t, err) {
				assert.Equal(t, types.AuthorizationStatusAccepted, conf.IdTagInfo.Status)
				ids[i] = conf.TransactionId
			}
		})
	}
	wg.Wait()
	for _, id := range ids {
		assert.Equal(t, ids[0], id)
	}
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM ocpp_transactions`))
	assert.Len(t, h.sink.of("started"), 1)
	_ = c
}

// meterValue builds one meterValue entry.
func meterValue(at time.Time, svs ...types.SampledValue) types.MeterValue {
	return types.MeterValue{Timestamp: dt(at), SampledValue: svs}
}

func TestMeterValues_PersistedAndDeduplicated(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	tx := startTx(t, c, 1, tagA, 12000, t0).TransactionId

	values := []types.MeterValue{
		meterValue(t0.Add(time.Minute),
			types.SampledValue{Value: "12.345", Unit: types.UnitOfMeasureKWh, Measurand: types.MeasurandEnergyActiveImportRegister},
			types.SampledValue{Value: "7.2", Unit: types.UnitOfMeasureKW, Measurand: types.MeasurandPowerActiveImport},
			types.SampledValue{Value: "231", Unit: types.UnitOfMeasureV, Measurand: types.MeasurandVoltage}),
		meterValue(t0.Add(2*time.Minute),
			types.SampledValue{Value: "12500"}), // default measurand (energy) and unit (Wh)
	}
	send := func() {
		_, err := c.cp.MeterValues(1, values, func(r *core.MeterValuesRequest) { r.TransactionId = &tx })
		require.NoError(t, err)
	}
	send()
	send() // a replay

	type row struct {
		measurand, unit string
		value           int64
	}
	rows, err := h.pool.Query(h.ctx, `SELECT measurand, unit, value FROM charger_meter_values
		WHERE charger_id = $1 AND ocpp_tx_id = $2 AND connector_no = 1 AND simulated ORDER BY sampled_at, measurand`, f.id, tx)
	require.NoError(t, err)
	var got []row
	for rows.Next() {
		var r row
		require.NoError(t, rows.Scan(&r.measurand, &r.unit, &r.value))
		got = append(got, r)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []row{
		{measurandEnergy, "Wh", 12345}, {measurandPower, "W", 7200}, {measurandEnergy, "Wh", 12500},
	}, got, "kWh exactly to Wh, kW to W, voltage not a reading, replay deduplicated")

	meters := h.sink.of("meter")
	require.Len(t, meters, 2, "one sink call per new energy reading; none for the replay")
	assert.Equal(t, MeterSample{ChargerID: f.id, ConnectorNo: 1, OCPPTxID: tx, EnergyWh: 12345, PowerW: 7200,
		At: t0.Add(time.Minute)}, meters[0].meter)
	assert.Equal(t, int64(12500), meters[1].meter.EnergyWh)

	h.flush()
	assert.Equal(t, 2, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'MeterValues'
		AND direction = 'in' AND payload::text LIKE '%Voltage%'`, f.id), "the raw sample set, unknown measurands included, is kept")
}

func TestMeterValues_TransactionResolution(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true, connectors: []int{1, 2}})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	tx := startTx(t, c, 1, tagA, 0, t0).TransactionId

	// No transactionId: the open transaction of the connector.
	_, err := c.cp.MeterValues(1, []types.MeterValue{meterValue(t0.Add(time.Minute), types.SampledValue{Value: "1500", Unit: "Wh"})})
	require.NoError(t, err)
	// Old timestamps are fine.
	_, err = c.cp.MeterValues(1, []types.MeterValue{meterValue(t0.Add(-time.Hour), types.SampledValue{Value: "10"})})
	require.NoError(t, err)
	// Another connector with no transaction: stored, no sink call.
	_, err = c.cp.MeterValues(2, []types.MeterValue{meterValue(t0.Add(time.Minute), types.SampledValue{Value: "99"})})
	require.NoError(t, err)
	// A transactionId that is not this charger's: stored without it, no sink call.
	bogus := tx + 1000
	_, err = c.cp.MeterValues(1, []types.MeterValue{meterValue(t0.Add(3*time.Minute), types.SampledValue{Value: "2000"})},
		func(r *core.MeterValuesRequest) { r.TransactionId = &bogus })
	require.NoError(t, err)

	meters := h.sink.of("meter")
	require.Len(t, meters, 2)
	assert.Equal(t, tx, meters[0].meter.OCPPTxID)
	assert.Equal(t, int64(1500), meters[0].meter.EnergyWh)
	assert.Equal(t, int64(10), meters[1].meter.EnergyWh)
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_meter_values WHERE connector_no = 2 AND ocpp_tx_id IS NULL AND value = 99`))
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_meter_values WHERE value = 2000 AND ocpp_tx_id IS NULL`))
}

func TestStopTransaction_NormalReplayUnknown(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	tx := startTx(t, c, 1, tagA, 1000, t0).TransactionId

	data := []types.MeterValue{meterValue(t0.Add(30*time.Minute), types.SampledValue{Value: "3.5", Unit: "kWh"})}
	stop := func(at time.Time) {
		_, err := c.cp.StopTransaction(4500, dt(at), tx, func(r *core.StopTransactionRequest) {
			r.Reason = core.ReasonEVDisconnected
			r.TransactionData = data
		})
		require.NoError(t, err)
	}
	stop(t0.Add(31 * time.Minute))
	stop(t0.Add(31 * time.Minute)) // replay
	stopped := h.sink.of("stopped")
	require.Len(t, stopped, 1)
	assert.Equal(t, StopTx{ChargerID: f.id, OCPPTxID: tx, MeterStopWh: 4500, Reason: "EVDisconnected",
		At: t0.Add(31 * time.Minute)}, stopped[0].stop)

	var stopWh int64
	var reason string
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT meter_stop_wh, stop_reason FROM ocpp_transactions WHERE ocpp_tx_id = $1`, tx).
		Scan(&stopWh, &reason))
	assert.Equal(t, int64(4500), stopWh)
	assert.Equal(t, "EVDisconnected", reason)
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_meter_values WHERE ocpp_tx_id = $1 AND value = 3500`, tx),
		"transactionData stored once")
	assert.Empty(t, h.sink.of("meter"), "transactionData does not go to the sink")

	// Unknown transaction: answered normally, recorded, no sink call.
	_, err := c.cp.StopTransaction(1, dt(t0), tx+999)
	require.NoError(t, err)
	assert.Len(t, h.sink.of("stopped"), 1)
	h.flush()
	assert.Equal(t, 3, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'StopTransaction'
		AND direction = 'in'`, f.id))
}

func TestStopTransaction_ClockBeforeStartAndMeterReset(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	tx := startTx(t, c, 1, tagA, 5000, t0).TransactionId

	_, err := c.cp.StopTransaction(10, dt(time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)), tx) // reset clock and meter
	require.NoError(t, err, "never a CALLERROR the charger would retry forever")
	var stoppedAt time.Time
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT stopped_at FROM ocpp_transactions WHERE ocpp_tx_id = $1`, tx).Scan(&stoppedAt))
	assert.True(t, stoppedAt.Equal(t0), "clamped to the start")
	stopped := h.sink.of("stopped")
	require.Len(t, stopped, 1)
	assert.Equal(t, "Local", stopped[0].stop.Reason, "omitted reason means Local")
	assert.Equal(t, int64(10), stopped[0].stop.MeterStopWh, "reported as is; the sessions layer guards energy")
	h.flush()
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'meter_anomaly'`, f.id))
}

func TestSinkErrorPolicy(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))

	// The sink fails: the data is stored, so the charger is still confirmed.
	h.sink.failOn("started")
	h.sink.failOn("meter")
	h.sink.failOn("status")
	conf := startTx(t, c, 1, tagA, 0, t0)
	assert.Equal(t, types.AuthorizationStatusAccepted, conf.IdTagInfo.Status)
	_, err := c.cp.MeterValues(1, []types.MeterValue{meterValue(t0.Add(time.Minute), types.SampledValue{Value: "100"})})
	require.NoError(t, err)
	_, err = c.cp.StatusNotification(1, core.NoError, core.ChargePointStatusCharging)
	require.NoError(t, err)
	assert.Contains(t, h.logs.String(), "session sink failed")
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM ocpp_transactions`))

	// Our own storage fails: a CALLERROR (InternalError) so the charger retries.
	_, err = h.pool.Exec(h.ctx, `ALTER TABLE charger_meter_values RENAME TO charger_meter_values_away`)
	require.NoError(t, err)
	mv := []types.MeterValue{meterValue(t0.Add(2*time.Minute), types.SampledValue{Value: "200"})}
	_, err = c.cp.MeterValues(1, mv)
	require.Error(t, err)
	assert.Equal(t, ocppj.InternalError, ocppCode(t, err))
	_, err = h.pool.Exec(h.ctx, `ALTER TABLE charger_meter_values_away RENAME TO charger_meter_values`)
	require.NoError(t, err)
	_, err = c.cp.MeterValues(1, mv) // the retry succeeds
	require.NoError(t, err)
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_meter_values WHERE value = 200`))

	_, err = h.pool.Exec(h.ctx, `ALTER TABLE ocpp_transactions RENAME TO ocpp_transactions_away`)
	require.NoError(t, err)
	_, err = c.cp.StartTransaction(1, tagA, 0, dt(t0.Add(time.Hour)))
	require.Error(t, err)
	assert.Equal(t, ocppj.InternalError, ocppCode(t, err))
	_, err = h.pool.Exec(h.ctx, `ALTER TABLE ocpp_transactions_away RENAME TO ocpp_transactions`)
	require.NoError(t, err)
}

func TestOtherMessagesAnswered(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	dtc, err := c.cp.DataTransfer("com.example.vendor")
	require.NoError(t, err)
	assert.Equal(t, core.DataTransferStatusUnknownVendorId, dtc.Status)
	_, err = c.cp.FirmwareStatusNotification(firmware.FirmwareStatusInstalled)
	require.NoError(t, err)
	_, err = c.cp.DiagnosticsStatusNotification(firmware.DiagnosticsStatusIdle)
	require.NoError(t, err)
	// Security extension messages are known OCPP 1.6 but not supported here.
	ws := h.rawConnect(h.charger(chargerOpt{simulated: true}))
	ans := call(t, ws, "s1", "SecurityEventNotification", map[string]any{"type": "x", "timestamp": t0.Format(time.RFC3339)})
	assert.Equal(t, "NotSupported", str(t, ans[2]))
}
