package sim

import (
	"context"
	"strconv"
	"time"

	"github.com/lorenzodonini/ocpp-go/ocpp"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/types"
	"github.com/rs/zerolog"
)

// connector is the state of one simulated connector.
type connector struct {
	no      int
	status  core.ChargePointStatus
	errCode core.ChargePointErrorCode
	// inoperative: ChangeAvailability(Inoperative) was applied. pendingInop: it
	// was accepted as Scheduled and applies when the connector is idle again.
	inoperative bool
	pendingInop bool
	// startToken is non-zero between an accepted RemoteStart and the car being
	// plugged in (the plug-in delay).
	startToken uint64
	pendingTag string
	tx         *transaction
	meter      meter
}

// transaction is the transaction running on a connector.
type transaction struct {
	local      int // simulator-local number; the CSMS id is known after StartTransaction was confirmed
	connector  int
	idTag      string
	meterStart int64
	startedAt  time.Time
	txID       int
	confirmed  bool
	stopped    bool
	metered    int // MeterValues produced so far
	tick, drop *event
}

// event is a piece of work scheduled for a point in time.
type event struct {
	at   time.Time
	seq  uint64
	fn   func(at time.Time)
	dead bool
}

// cancel voids a scheduled event (nil is fine).
func (ev *event) cancel() {
	if ev != nil {
		ev.dead = true
	}
}

// engine is the charge point's brain. One goroutine owns all of its state: the
// OCPP handlers (the library's read goroutine) and the connection supervisor
// talk to it through its inbox, and it talks back only by queueing messages in
// the outbox and by asking the supervisor to drop or reset the connection. It
// never blocks on the network.
//
// Time is virtual-friendly: everything it does later is an event with a point
// in time, run in order, and what an event produces carries that point in time
// (a MeterValues is stamped with the tick's nominal time, not the moment the
// goroutine got to it). A clock that jumps forward therefore still yields
// evenly spaced samples.
type engine struct {
	s   *Sim
	cfg SimConfig
	clk Clock
	log zerolog.Logger
	out *outbox

	inbox chan func()
	done  chan struct{}

	// Owned by the engine goroutine from here on.
	conns     []*connector
	zeroInop  bool // connector 0 (the whole charger) is Inoperative
	sched     []*event
	evSeq     uint64
	gen       uint64 // bumped by Reset: events of an older generation are dropped
	token     uint64
	localSeq  int
	connected bool
	saveErr   bool // a state file write failed (logged once until it works again)
}

func newEngine(s *Sim) *engine {
	e := &engine{s: s, cfg: s.cfg, clk: s.clk, log: s.log, out: s.out,
		inbox: make(chan func(), 64), done: make(chan struct{})}
	for i := 1; i <= s.cfg.Connectors; i++ {
		e.conns = append(e.conns, &connector{no: i, status: core.ChargePointStatusAvailable, errCode: core.NoError,
			meter: meter{powerW: s.cfg.PowerW, wh: s.cfg.MeterStartWh, high: s.cfg.MeterStartWh}})
	}
	return e
}

// restore continues the registers saved by an earlier run.
func (e *engine) restore(registers []int64) {
	for i, v := range registers {
		if i < len(e.conns) {
			e.conns[i].meter.wh, e.conns[i].meter.high = v, v
		}
	}
}

func (e *engine) run(ctx context.Context) {
	defer close(e.done)
	for {
		e.runDue()
		var tc <-chan time.Time
		stop := func() {}
		if at, ok := e.nextDue(); ok {
			tc, stop = e.clk.NewTimerAt(at)
		}
		select {
		case <-ctx.Done():
			stop()
			return
		case f := <-e.inbox:
			stop()
			e.runDue() // whatever came due first happened first
			f()
		case <-tc:
			stop()
		}
	}
}

// post runs f on the engine goroutine (fire and forget).
func (e *engine) post(f func()) {
	select {
	case e.inbox <- f:
	case <-e.done:
	}
}

// callEngine runs fn on the engine goroutine and returns its result; false
// means the engine has stopped.
func callEngine[T any](e *engine, fn func() T) (T, bool) {
	res := make(chan T, 1)
	select {
	case e.inbox <- func() { res <- fn() }:
	case <-e.done:
		var zero T
		return zero, false
	}
	select {
	case v := <-res:
		return v, true
	case <-e.done:
		select {
		case v := <-res:
			return v, true
		default:
		}
		var zero T
		return zero, false
	}
}

// after schedules fn for at. Events of an older generation (before a Reset) are
// dropped when they come due.
func (e *engine) after(at time.Time, fn func(at time.Time)) *event {
	g := e.gen
	e.evSeq++
	ev := &event{at: at, seq: e.evSeq, fn: func(at time.Time) {
		if g == e.gen {
			fn(at)
		}
	}}
	i := len(e.sched)
	for i > 0 && e.sched[i-1].at.After(at) {
		i--
	}
	e.sched = append(e.sched, nil)
	copy(e.sched[i+1:], e.sched[i:])
	e.sched[i] = ev
	return ev
}

func (e *engine) nextDue() (time.Time, bool) {
	for len(e.sched) > 0 && e.sched[0].dead {
		e.sched = e.sched[1:]
	}
	if len(e.sched) == 0 {
		return time.Time{}, false
	}
	return e.sched[0].at, true
}

func (e *engine) runDue() {
	for {
		at, ok := e.nextDue()
		if !ok || at.After(e.clk.Now()) {
			return
		}
		ev := e.sched[0]
		e.sched = e.sched[1:]
		ev.fn(ev.at)
	}
}

func (e *engine) connector(no int) *connector {
	if no < 1 || no > len(e.conns) {
		return nil
	}
	return e.conns[no-1]
}

// idle: the connector can take a new charging session.
func (c *connector) idle() bool {
	return c.status == core.ChargePointStatusAvailable && !c.inoperative && c.startToken == 0 && c.tx == nil
}

// busy: a session is under way (or just ended and not yet unplugged).
func (c *connector) busy() bool {
	return c.tx != nil || c.startToken != 0 ||
		c.status == core.ChargePointStatusPreparing || c.status == core.ChargePointStatusCharging ||
		c.status == core.ChargePointStatusFinishing
}

// ---- queueing --------------------------------------------------------------

func (e *engine) enqueue(m *message) {
	m.queued = !e.connected
	if shed := e.out.push(m); shed > 0 {
		e.log.Warn().Int("discarded", shed).Msg("outbox is full: the oldest MeterValues were discarded")
	}
	if m.queued {
		e.log.Debug().Str("dir", "out").Str("action", m.action).Int("connector", m.connector).
			Msg("offline: message queued for replay")
	}
}

// setStatus changes a connector's status and queues the StatusNotification.
func (e *engine) setStatus(c *connector, st core.ChargePointStatus, code core.ChargePointErrorCode, at time.Time) {
	c.status, c.errCode = st, code
	e.pushStatus(c.no, st, code, at)
}

func (e *engine) pushStatus(no int, st core.ChargePointStatus, code core.ChargePointErrorCode, at time.Time) {
	e.enqueue(&message{kind: kindStatus, action: core.StatusNotificationFeatureName, connector: no,
		build: func(int, bool) ocpp.Request {
			r := core.NewStatusNotificationRequest(no, code, st)
			r.Timestamp = types.NewDateTime(at)
			return r
		}})
}

func (e *engine) pushStart(tx *transaction) {
	no, tag, meterStart, at := tx.connector, tx.idTag, tx.meterStart, tx.startedAt
	e.enqueue(&message{kind: kindStart, action: core.StartTransactionFeatureName, connector: no, local: tx.local,
		build: func(int, bool) ocpp.Request {
			return core.NewStartTransactionRequest(no, tag, int(meterStart), types.NewDateTime(at))
		}})
}

func (e *engine) pushMeter(tx *transaction, energyWh, powerW int64, at time.Time) {
	no := tx.connector
	e.enqueue(&message{kind: kindMeter, action: core.MeterValuesFeatureName, connector: no, local: tx.local,
		build: func(txID int, known bool) ocpp.Request {
			r := core.NewMeterValuesRequest(no, []types.MeterValue{{
				Timestamp: types.NewDateTime(at),
				SampledValue: []types.SampledValue{
					{Value: strconv.FormatInt(energyWh, 10), Context: types.ReadingContextSamplePeriodic, Format: types.ValueFormatRaw,
						Measurand: types.MeasurandEnergyActiveImportRegister, Location: types.LocationOutlet, Unit: types.UnitOfMeasureWh},
					{Value: strconv.FormatInt(powerW, 10), Context: types.ReadingContextSamplePeriodic, Format: types.ValueFormatRaw,
						Measurand: types.MeasurandPowerActiveImport, Location: types.LocationOutlet, Unit: types.UnitOfMeasureW},
				}}})
			if known {
				r.TransactionId = &txID
			}
			return r
		}})
}

func (e *engine) pushStop(tx *transaction, meterStop int64, reason core.Reason, at time.Time) {
	e.enqueue(&message{kind: kindStop, action: core.StopTransactionFeatureName, connector: tx.connector, local: tx.local,
		build: func(txID int, _ bool) ocpp.Request {
			r := core.NewStopTransactionRequest(int(meterStop), types.NewDateTime(at), txID)
			r.Reason = reason
			return r
		}})
}

// ---- logging ---------------------------------------------------------------

// logIn records a request received from the CSMS and how it was answered. Never
// the idTag.
func (e *engine) logIn(action string, connector int, status, why string) {
	e.logInTx(action, connector, 0, status, why)
}

// logInTx is logIn for a request that names a transaction.
func (e *engine) logInTx(action string, connector, txID int, status, why string) {
	ev := e.log.Info().Str("dir", "in").Str("action", action).Int("connector", connector).Str("status", status)
	if txID > 0 {
		ev = ev.Int("transaction_id", txID)
	}
	if why != "" {
		ev = ev.Str("reason", why)
	}
	ev.Msg("ocpp message")
}

// ---- CSMS commands ---------------------------------------------------------

// remoteStart answers RemoteStartTransaction: Accepted when a connector can
// take a session, which is then plugged in after the plug-in delay.
func (e *engine) remoteStart(connectorID *int, idTag string) types.RemoteStartStopStatus {
	now := e.clk.Now()
	var c *connector
	no := 0
	if connectorID != nil {
		no = *connectorID
		c = e.connector(no)
	} else {
		for _, k := range e.conns {
			if k.idle() {
				c = k
				break
			}
		}
	}
	const action = core.RemoteStartTransactionFeatureName
	switch {
	case c == nil && connectorID != nil:
		e.logIn(action, no, string(types.RemoteStartStopStatusRejected), "no such connector")
		return types.RemoteStartStopStatusRejected
	case c == nil:
		e.logIn(action, 0, string(types.RemoteStartStopStatusRejected), "no connector is available")
		return types.RemoteStartStopStatusRejected
	case !c.idle():
		e.logIn(action, c.no, string(types.RemoteStartStopStatusRejected), "connector is "+string(c.status))
		return types.RemoteStartStopStatusRejected
	}
	e.token++
	token := e.token
	c.startToken, c.pendingTag = token, idTag
	e.after(now.Add(e.cfg.PlugInDelay), func(at time.Time) { e.plugIn(c, token, at) })
	e.logIn(action, c.no, string(types.RemoteStartStopStatusAccepted), "")
	return types.RemoteStartStopStatusAccepted
}

// plugIn is the car being plugged in: Preparing, then StartTransaction.
func (e *engine) plugIn(c *connector, token uint64, at time.Time) {
	if c.startToken != token {
		return
	}
	tag := c.pendingTag
	c.startToken, c.pendingTag = 0, ""
	e.setStatus(c, core.ChargePointStatusPreparing, core.NoError, at)
	e.localSeq++
	tx := &transaction{local: e.localSeq, connector: c.no, idTag: tag, meterStart: c.meter.read(at), startedAt: at}
	c.tx = tx
	e.pushStart(tx)
}

// onStartResult is the CSMS's answer to StartTransaction (posted by the
// sender).
func (e *engine) onStartResult(local, txID int, status types.AuthorizationStatus) {
	c, tx := e.findTx(local)
	if tx == nil {
		return // a Reset ended it meanwhile; its StopTransaction is queued behind the start
	}
	tx.txID, tx.confirmed = txID, true
	now := e.clk.Now()
	if status != types.AuthorizationStatusAccepted {
		e.log.Warn().Str("dir", "in").Str("action", core.StartTransactionFeatureName).Int("connector", c.no).
			Int("transaction_id", txID).Str("status", string(status)).Msg("the CSMS did not accept the tag: stopping the transaction")
		e.stopTx(c, tx, core.ReasonDeAuthorized, now, true)
		return
	}
	e.setStatus(c, core.ChargePointStatusCharging, core.NoError, now)
	c.meter.start(now)
	tx.tick = e.after(now.Add(e.cfg.MeterInterval), func(at time.Time) { e.meterTick(c, tx, at) })
	if e.cfg.Scenario == ScenarioDrop {
		tx.drop = e.after(now.Add(e.cfg.DropAfter), func(time.Time) { e.dropNow(c, tx) })
	}
}

// onStartFailed: the CSMS never accepted the StartTransaction message at all
// (after retries), so it knows nothing of the transaction.
func (e *engine) onStartFailed(local int) {
	c, tx := e.findTx(local)
	if tx == nil {
		return
	}
	now := e.clk.Now()
	tx.stopped = true
	c.tx = nil
	c.meter.stop(now)
	e.setStatus(c, e.idleStatus(c), core.NoError, now)
}

func (e *engine) findTx(local int) (*connector, *transaction) {
	for _, c := range e.conns {
		if c.tx != nil && c.tx.local == local {
			return c, c.tx
		}
	}
	return nil, nil
}

// idleStatus is the status of a connector with nothing going on.
func (e *engine) idleStatus(c *connector) core.ChargePointStatus {
	if c.inoperative || c.pendingInop {
		c.inoperative, c.pendingInop = true, false
		return core.ChargePointStatusUnavailable
	}
	return core.ChargePointStatusAvailable
}

// meterTick is one periodic MeterValues of a running transaction.
func (e *engine) meterTick(c *connector, tx *transaction, at time.Time) {
	if tx.stopped || c.tx != tx {
		return
	}
	e.pushMeter(tx, c.meter.read(at), c.meter.powerW, at)
	tx.metered++
	e.persist()
	tx.tick = e.after(at.Add(e.cfg.MeterInterval), func(at time.Time) { e.meterTick(c, tx, at) })
	if e.cfg.Scenario == ScenarioFault && tx.metered == 1 {
		e.fault(c, tx, at)
	}
}

// fault is the fault scenario: Faulted (GroundFailure), no more energy,
// StopTransaction with EmergencyStop, and the connector stays Faulted until a
// Reset.
func (e *engine) fault(c *connector, tx *transaction, at time.Time) {
	e.log.Warn().Int("connector", c.no).Int("transaction_id", tx.txID).Msg("scenario fault: ground failure")
	e.setStatus(c, core.ChargePointStatusFaulted, core.GroundFailure, at)
	e.stopTx(c, tx, core.ReasonEmergencyStop, at, false)
}

// stopTx ends a transaction: the energy register stops, StopTransaction is
// queued and (when the connector is not faulted) it goes Finishing, then
// Available after the unplug delay. A simulated stop is a normal stop with a
// reason; closing the process is not (see the package comment).
func (e *engine) stopTx(c *connector, tx *transaction, reason core.Reason, at time.Time, finishing bool) {
	meterStop := c.meter.read(at)
	c.meter.stop(at)
	tx.stopped = true
	tx.tick.cancel()
	tx.drop.cancel()
	c.tx = nil
	e.pushStop(tx, meterStop, reason, at)
	e.persist()
	if !finishing {
		return
	}
	e.setStatus(c, core.ChargePointStatusFinishing, core.NoError, at)
	e.after(at.Add(e.cfg.UnplugDelay), func(at time.Time) { e.unplug(c, at) })
}

// unplug is the car leaving: Finishing becomes Available (or Unavailable when an
// Inoperative change was waiting for the session to end).
func (e *engine) unplug(c *connector, at time.Time) {
	if c.status != core.ChargePointStatusFinishing {
		return
	}
	e.setStatus(c, e.idleStatus(c), core.NoError, at)
}

// dropNow asks the supervisor to cut the socket (scenario drop).
func (e *engine) dropNow(c *connector, tx *transaction) {
	if tx.stopped || c.tx != tx || !e.connected {
		return
	}
	e.log.Warn().Int("connector", c.no).Int("transaction_id", tx.txID).Msg("scenario drop: closing the socket abruptly")
	e.s.control(ctlMsg{kind: ctlDrop})
}

// remoteStop answers RemoteStopTransaction.
func (e *engine) remoteStop(txID int) types.RemoteStartStopStatus {
	const action = core.RemoteStopTransactionFeatureName
	for _, c := range e.conns {
		if tx := c.tx; tx != nil && tx.confirmed && tx.txID == txID {
			e.logInTx(action, c.no, txID, string(types.RemoteStartStopStatusAccepted), "")
			e.stopTx(c, tx, core.ReasonRemote, e.clk.Now(), true)
			return types.RemoteStartStopStatusAccepted
		}
	}
	e.logInTx(action, 0, txID, string(types.RemoteStartStopStatusRejected), "no such running transaction")
	return types.RemoteStartStopStatusRejected
}

// changeAvailability answers ChangeAvailability. Operative frees a connector;
// Inoperative makes an idle one Unavailable at once and a busy one when its
// session ends (Scheduled). Connector 0 is the whole charger.
func (e *engine) changeAvailability(no int, typ core.AvailabilityType) core.AvailabilityStatus {
	const action = core.ChangeAvailabilityFeatureName
	now := e.clk.Now()
	var targets []*connector
	switch {
	case no == 0:
		targets = e.conns
	case e.connector(no) != nil:
		targets = []*connector{e.connector(no)}
	default:
		e.logIn(action, no, string(core.AvailabilityStatusRejected), "no such connector")
		return core.AvailabilityStatusRejected
	}
	inop := typ == core.AvailabilityTypeInoperative
	if no == 0 && e.zeroInop != inop {
		e.zeroInop = inop
		st := core.ChargePointStatusAvailable
		if inop {
			st = core.ChargePointStatusUnavailable
		}
		e.pushStatus(0, st, core.NoError, now)
	}
	scheduled := false
	for _, c := range targets {
		if inop {
			if c.busy() {
				c.pendingInop = true
				scheduled = true
				continue
			}
			c.inoperative = true
			if c.status == core.ChargePointStatusAvailable {
				e.setStatus(c, core.ChargePointStatusUnavailable, core.NoError, now)
			}
			continue
		}
		c.inoperative, c.pendingInop = false, false
		if c.status == core.ChargePointStatusUnavailable {
			e.setStatus(c, core.ChargePointStatusAvailable, core.NoError, now)
		}
	}
	if scheduled {
		e.logIn(action, no, string(core.AvailabilityStatusScheduled), "")
		return core.AvailabilityStatusScheduled
	}
	e.logIn(action, no, string(core.AvailabilityStatusAccepted), "")
	return core.AvailabilityStatusAccepted
}

// reset answers Reset: running transactions are stopped (SoftReset or
// HardReset), pending starts are forgotten, faults are cleared, and the
// supervisor reopens the connection after a short pause. Meter registers and
// availability survive, as on a real charger.
func (e *engine) reset(hard bool) core.ResetStatus {
	now := e.clk.Now()
	reason := core.ReasonSoftReset
	if hard {
		reason = core.ReasonHardReset
	}
	e.logIn(core.ResetFeatureName, 0, string(core.ResetStatusAccepted), "")
	e.gen++ // events scheduled before the reset are void
	for _, c := range e.conns {
		if c.tx != nil {
			e.stopTx(c, c.tx, reason, now, false)
		}
		c.startToken, c.pendingTag = 0, ""
		c.errCode = core.NoError
		c.status = e.idleStatus(c)
	}
	e.s.control(ctlMsg{kind: ctlReset, hard: hard})
	return core.ResetStatusAccepted
}

// setConnected tells the engine whether a booted connection exists. On a new
// one it announces the current state of every connector (OCPP 1.6 4.9), behind
// whatever is still queued from before.
func (e *engine) setConnected(up bool) {
	e.connected = up
	if !up {
		return
	}
	now := e.clk.Now()
	zero := core.ChargePointStatusAvailable
	if e.zeroInop {
		zero = core.ChargePointStatusUnavailable
	}
	e.pushStatus(0, zero, core.NoError, now)
	for _, c := range e.conns {
		e.pushStatus(c.no, c.status, c.errCode, now)
	}
}

// ---- persistence -----------------------------------------------------------

// registers reads every connector's register as of now.
func (e *engine) registers() []int64 {
	now := e.clk.Now()
	out := make([]int64, len(e.conns))
	for i, c := range e.conns {
		out[i] = c.meter.peek(now)
	}
	return out
}

// persist saves the registers when a state file is configured. It runs on the
// engine goroutine, and once more after it ended.
func (e *engine) persist() {
	if e.cfg.StateFile == "" {
		return
	}
	if err := saveState(e.cfg.StateFile, e.registers()); err != nil {
		if !e.saveErr {
			e.log.Warn().Err(err).Msg("could not save the state file")
		}
		e.saveErr = true
		return
	}
	e.saveErr = false
}
