// Package sim is the Enebula OCPP 1.6J charge point simulator: a software
// charger that connects to the gateway (internal/ocpp) like a real one, so the
// whole platform can be developed and shown without hardware.
//
// EVERYTHING IT PRODUCES IS SIMULATED. It boots with vendor "EnebulaSim" and
// firmware "sim-<version>", the gateway only accepts it for chargers flagged
// is_simulated, and every record it creates carries simulated=true. It follows
// the OCPP 1.6 specification; how the real Dove chargers behave (WeGood, OCPP
// module, UNVERIFIED) is not modelled and must not be inferred from it.
//
// Structure:
//
//   - Sim.Run is the supervisor: dial (Basic auth, subprotocol ocpp1.6), boot,
//     heartbeat, serve, and on a lost connection wait (exponential backoff
//     1 s doubling to 30 s with jitter) and start over, with a fresh
//     BootNotification. Authentication refusals (401, 403, 404, 400) are fatal and
//     never retried.
//   - engine.go holds the charger's state (connectors, transactions, meter
//     registers) on one goroutine and turns CSMS commands and timers into
//     messages. outbox.go is their ordered queue: a message leaves it only
//     when the CSMS confirmed it, so after a reconnection the next connection
//     replays the unconfirmed ones in the original order with their original
//     timestamps (OCPP offline behaviour).
//   - It is built on the ocpp-go charge point client (framing, validation,
//     request correlation); ws.go adds only what that client lacks.
//
// Shutdown (context cancelled or SIGINT/SIGTERM): the WebSocket is closed
// cleanly and nothing else is sent. A running transaction is NOT stopped:
// unplugging a simulator is not a stop, so the gateway sees a plain disconnect
// and its interrupted-session handling applies, exactly as for a charger that
// lost power.
package sim

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lorenzodonini/ocpp-go/ocpp"
	ocpp16 "github.com/lorenzodonini/ocpp-go/ocpp1.6"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/certificates"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/extendedtriggermessage"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/firmware"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/localauth"
	ocpplogging "github.com/lorenzodonini/ocpp-go/ocpp1.6/logging"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/remotetrigger"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/reservation"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/securefirmware"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/security"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/smartcharging"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/types"
	"github.com/lorenzodonini/ocpp-go/ocppj"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"
	"github.com/rs/zerolog"
)

func init() {
	// The library writes OCPP timestamps with whole-second precision. The
	// gateway deduplicates meter samples by their timestamp, so a meter
	// interval below a second would collapse into one sample. Milliseconds are
	// valid OCPP-J (RFC 3339). Set once at start-up, before any goroutine runs.
	types.DateTimeFormat = "2006-01-02T15:04:05.000Z07:00"
}

// controlKind is a request from the engine to the supervisor.
type controlKind int

const (
	ctlDrop  controlKind = iota + 1 // close the socket abruptly (scenario drop)
	ctlReset                        // close and reopen the connection (Reset)
)

type ctlMsg struct {
	kind controlKind
	hard bool
}

// resetGrace is how long a charger that accepted a Reset waits before it
// closes the socket, so its answer leaves first.
const resetGrace = 250 * time.Millisecond

// maxAttempts is how often a transaction message the CSMS answers with an
// error is tried (OCPP 1.6 TransactionMessageAttempts).
const maxAttempts = 3

// Sim is one simulated charge point.
type Sim struct {
	cfg    SimConfig
	cfgErr error
	log    zerolog.Logger
	clk    Clock

	out *outbox
	eng *engine
	ctl chan ctlMsg

	booted     chan struct{}
	bootedOnce sync.Once
	started    atomic.Bool
}

// New builds a simulator. An invalid configuration is reported by Run.
func New(cfg SimConfig) *Sim {
	cfg = cfg.withDefaults()
	s := &Sim{cfg: cfg, cfgErr: cfg.Validate(), clk: cfg.Clock,
		log: cfg.Log.With().Str("component", "ocpp-sim").Str("charger", cfg.ID).Bool("simulated", true).Logger(),
		out: newOutbox(), ctl: make(chan ctlMsg, 4), booted: make(chan struct{})}
	if s.cfgErr == nil {
		s.eng = newEngine(s)
	}
	return s
}

// Booted is closed once the gateway accepted the first BootNotification.
func (s *Sim) Booted() <-chan struct{} { return s.booted }

// control asks the supervisor to act on the connection; it never blocks.
func (s *Sim) control(m ctlMsg) {
	select {
	case s.ctl <- m:
	default:
	}
}

func (s *Sim) drainControl() {
	for {
		select {
		case <-s.ctl:
		default:
			return
		}
	}
}

// Run connects and serves until ctx ends (it then returns nil) or a failure
// that retrying cannot fix (it returns a *FatalError). A lost connection is
// not a failure: Run reconnects with backoff.
func (s *Sim) Run(ctx context.Context) error {
	if s.cfgErr != nil {
		return s.cfgErr
	}
	if !s.started.CompareAndSwap(false, true) {
		return errors.New("sim: Run was already called")
	}
	if s.cfg.StateFile != "" {
		regs, err := loadState(s.cfg.StateFile)
		if err != nil {
			return err
		}
		s.eng.restore(regs)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() { s.eng.run(ctx) })

	s.log.Info().Str("scenario", string(s.cfg.Scenario)).Int("connectors", s.cfg.Connectors).Int64("power_w", s.cfg.PowerW).
		Msg("simulated charger starting (nothing here is real hardware)")
	err := s.supervise(ctx)
	cancel()
	wg.Wait()
	s.eng.persist()
	s.log.Info().Msg("simulated charger stopped")
	return err
}

// endKind says why a connection ended.
type endKind int

const (
	endShutdown endKind = iota // the context ended
	endLost                    // the socket died (or was dropped on purpose)
	endReset                   // the CSMS asked for a Reset
)

type endResult struct {
	kind   endKind
	pause  time.Duration // endReset: wait this long before reconnecting
	stable bool          // endLost: the connection had been up long enough to reset the backoff
}

func (s *Sim) supervise(ctx context.Context) error {
	bo := newBackoff(s.cfg.BackoffBase, s.cfg.BackoffMax, s.cfg.Rand)
	for ctx.Err() == nil {
		s.drainControl()
		c, err := s.dial(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if fe := classifyDial(err, s.cfg.ID); fe != nil {
				s.log.Error().Int("http_status", fe.HTTPStatus).Msg(fe.Error())
				return fe
			}
			d := bo.next()
			s.log.Warn().Str("error", safeError(err)).Dur("retry_in", d).Msg("could not connect to the gateway")
			if !s.sleep(ctx, d) {
				return nil
			}
			continue
		}
		s.log.Info().Msg("connected to the gateway")
		res := s.serve(ctx, c)
		s.eng.post(func() { s.eng.setConnected(false) })
		switch res.kind {
		case endShutdown:
			return nil
		case endReset:
			bo.reset()
			s.log.Info().Dur("pause", res.pause).Msg("reset: reconnecting after a pause")
			if !s.sleep(ctx, res.pause) {
				return nil
			}
		case endLost:
			if res.stable {
				bo.reset()
			}
			d := bo.next()
			s.log.Warn().Dur("retry_in", d).Msg("connection lost: reconnecting")
			if !s.sleep(ctx, d) {
				return nil
			}
		}
	}
	return nil
}

// sleep waits d on the injected clock; false means ctx ended first.
func (s *Sim) sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	ch, stop := s.clk.NewTimer(d)
	defer stop()
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	}
}

// ---- one connection --------------------------------------------------------

// conn is one connection attempt's charge point client. It is used once: after
// the socket dies a fresh one is made, because the library's own reconnection is
// disabled (see wsConn).
type conn struct {
	cp       ocpp16.ChargePoint
	ws       *wsConn
	lost     chan struct{}
	lostOnce sync.Once
	stopOnce sync.Once
	// owed counts the CSMS requests received and not yet answered; respSig is
	// signalled when one is. The sender waits for 0 before it sends anything, so
	// a charger always answers a request before it sends what the request caused
	// (RemoteStop: Accepted first, then StopTransaction).
	owed    atomic.Int32
	respSig chan struct{}
}

func (c *conn) owe() { c.owed.Add(1) }

func (c *conn) answered() {
	if c.owed.Add(-1) < 0 {
		c.owed.Store(0)
	}
	signal(c.respSig)
}

// awaitAnswers blocks until every received request was answered, but never
// longer than a couple of seconds (a guard, not a normal path).
func (c *conn) awaitAnswers(ctx context.Context) {
	if c.owed.Load() == 0 {
		return
	}
	t := time.NewTimer(2 * time.Second)
	defer t.Stop()
	for c.owed.Load() > 0 {
		select {
		case <-c.respSig:
		case <-c.lost:
			return
		case <-ctx.Done():
			return
		case <-t.C:
			return
		}
	}
}

func (c *conn) markLost() { c.lostOnce.Do(func() { close(c.lost) }) }

func (c *conn) isLost() bool {
	select {
	case <-c.lost:
		return true
	default:
		return !c.cp.IsConnected()
	}
}

// teardown closes the connection cleanly (a close frame). The wall-clock bound
// is only a guard against a peer that stopped answering.
func (c *conn) teardown() {
	c.stopOnce.Do(func() {
		done := make(chan struct{})
		go func() { c.cp.Stop(); close(done) }()
		t := time.NewTimer(5 * time.Second)
		defer t.Stop()
		select {
		case <-done:
		case <-t.C:
			c.ws.abort()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}
	})
}

var errLost = errors.New("connection lost")

type reply struct {
	resp ocpp.Response
	err  error
}

// request sends one message and waits for its answer: (answer, nil); an
// *ocpp.Error when the CSMS refused it; errLost when the connection went away;
// or ctx's error.
func (c *conn) request(ctx context.Context, req ocpp.Request) (ocpp.Response, error) {
	done := make(chan reply, 1)
	if err := c.cp.SendRequestAsync(req, func(r ocpp.Response, err error) { done <- reply{r, err} }); err != nil {
		if c.isLost() {
			return nil, errLost
		}
		return nil, err
	}
	select {
	case r := <-done:
		if r.err != nil && c.isLost() {
			return nil, errLost
		}
		return r.resp, r.err
	case <-c.lost:
		return nil, errLost
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var allProfiles = []*ocpp.Profile{core.Profile, localauth.Profile, firmware.Profile, reservation.Profile,
	remotetrigger.Profile, smartcharging.Profile, ocpplogging.Profile, security.Profile,
	extendedtriggermessage.Profile, certificates.Profile, securefirmware.Profile}

// dial opens a connection: Basic auth (the identity and the password), the
// ocpp1.6 subprotocol, then the library's charge point on top.
func (s *Sim) dial(ctx context.Context) (*conn, error) {
	w := newWSConn(ctx, s.cfg.ID, s.cfg.Password, s.cfg.RootCAs)
	disp := ocppj.NewDefaultClientDispatcher(ocppj.NewFIFOClientQueue(0))
	disp.SetTimeout(s.cfg.RequestTimeout)
	ep := ocppj.NewClient(s.cfg.ID, w, disp, nil, allProfiles...)
	c := &conn{ws: w, lost: make(chan struct{}), respSig: make(chan struct{}, 1)}
	w.onResponse = c.answered
	ep.SetOnDisconnectedHandler(func(error) { c.markLost() })
	cp := ocpp16.NewChargePoint(s.cfg.ID, ep, w)
	cp.SetCoreHandler(&cpHandler{s: s, c: c})
	c.cp = cp

	res := make(chan error, 1)
	go func() { res <- cp.Start(s.cfg.baseURL()) }()
	select {
	case err := <-res:
		if err != nil {
			return nil, err
		}
		return c, nil
	case <-ctx.Done():
		w.abort()
		if err := <-res; err == nil {
			c.teardown()
		}
		return nil, ctx.Err()
	}
}

// serve runs one connection: BootNotification, heartbeats, delivery of the
// outbox, control requests. It returns why the connection ended, with every
// goroutine of the connection stopped and the socket closed.
func (s *Sim) serve(ctx context.Context, c *conn) endResult {
	cctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
		c.teardown()
	}()

	interval, ok := s.bootLoop(cctx, c)
	if !ok {
		if ctx.Err() != nil {
			return endResult{kind: endShutdown}
		}
		return endResult{kind: endLost}
	}
	connectedAt := s.clk.Now()
	s.bootedOnce.Do(func() { close(s.booted) })
	s.eng.post(func() { s.eng.setConnected(true) })

	senderDone := make(chan struct{})
	wg.Go(func() {
		defer close(senderDone)
		s.runSender(cctx, c)
	})
	wg.Go(func() { s.runHeartbeat(cctx, c, interval) })

	lost := func() endResult {
		return endResult{kind: endLost, stable: s.clk.Now().Sub(connectedAt) >= s.cfg.StableAfter}
	}
	for {
		select {
		case <-ctx.Done():
			return endResult{kind: endShutdown}
		case <-c.lost:
			return lost()
		case <-senderDone:
			if ctx.Err() != nil {
				return endResult{kind: endShutdown}
			}
			return lost()
		case m := <-s.ctl:
			switch m.kind {
			case ctlDrop:
				s.log.Warn().Msg("closing the socket abruptly (no close frame)")
				c.ws.abort()
			case ctlReset:
				// The charger answers the Reset first and reboots a moment later.
				if !s.sleepOrLost(cctx, c, resetGrace) {
					if ctx.Err() != nil {
						return endResult{kind: endShutdown}
					}
					return lost()
				}
				if m.hard {
					c.ws.abort() // a hard reset does not say goodbye; queued messages follow after the reboot
				} else {
					s.flush(cctx, c)
				}
				return endResult{kind: endReset, pause: s.cfg.ResetPause}
			}
		}
	}
}

// flush waits (bounded) until the queued messages were delivered, so a soft
// reset's StopTransaction leaves before the socket closes.
func (s *Sim) flush(ctx context.Context, c *conn) {
	deadline, stop := s.clk.NewTimer(s.cfg.FlushWait)
	defer stop()
	for s.out.len() > 0 {
		select {
		case <-s.out.empty:
		case <-deadline:
			return
		case <-c.lost:
			return
		case <-ctx.Done():
			return
		}
	}
}

// ---- boot, heartbeat, sending ------------------------------------------------

func (s *Sim) bootRequest() *core.BootNotificationRequest {
	r := core.NewBootNotificationRequest(modelFor(s.cfg.PowerW), Vendor)
	r.ChargePointSerialNumber = serialFor(s.cfg.ID)
	r.FirmwareVersion = "sim-" + s.cfg.Version
	return r
}

// bootLoop sends BootNotification until the CSMS accepts it and returns the
// heartbeat interval. A Rejected or Pending answer is retried after the interval
// the CSMS gave (OCPP 1.6 4.2); nothing else is sent meanwhile.
func (s *Sim) bootLoop(ctx context.Context, c *conn) (time.Duration, bool) {
	for {
		s.log.Info().Str("dir", "out").Str("action", core.BootNotificationFeatureName).Msg("ocpp message")
		resp, err := c.request(ctx, s.bootRequest())
		var wait time.Duration
		switch {
		case err == nil:
			conf, _ := resp.(*core.BootNotificationConfirmation)
			if conf == nil {
				return 0, false
			}
			s.log.Info().Str("dir", "in").Str("action", core.BootNotificationFeatureName).Str("status", string(conf.Status)).
				Int("interval_s", conf.Interval).Msg("ocpp message")
			if conf.Status == core.RegistrationStatusAccepted {
				switch {
				case s.cfg.HeartbeatOverride > 0:
					return s.cfg.HeartbeatOverride, true
				case conf.Interval > 0:
					return time.Duration(conf.Interval) * time.Second, true
				default:
					return defaultHeartbeat, true
				}
			}
			wait = time.Duration(conf.Interval) * time.Second
			if wait <= 0 {
				wait = defaultHeartbeat
			}
			s.log.Warn().Str("status", string(conf.Status)).Dur("retry_in", wait).
				Msg("the gateway did not accept the BootNotification (is the charger flagged is_simulated?)")
		case ctx.Err() != nil || errors.Is(err, errLost):
			return 0, false
		default:
			wait = s.cfg.RetryInterval
			s.log.Warn().Str("error", safeError(err)).Dur("retry_in", wait).Msg("BootNotification failed")
		}
		if !s.sleepOrLost(ctx, c, wait) {
			return 0, false
		}
	}
}

func (s *Sim) sleepOrLost(ctx context.Context, c *conn, d time.Duration) bool {
	ch, stop := s.clk.NewTimer(d)
	defer stop()
	select {
	case <-ch:
		return true
	case <-c.lost:
		return false
	case <-ctx.Done():
		return false
	}
}

// runHeartbeat sends a Heartbeat every interval while the connection lives.
func (s *Sim) runHeartbeat(ctx context.Context, c *conn, interval time.Duration) {
	tick, stop := s.clk.NewTicker(interval)
	defer stop()
	for {
		select {
		case <-tick:
		case <-c.lost:
			return
		case <-ctx.Done():
			return
		}
		s.log.Debug().Str("dir", "out").Str("action", core.HeartbeatFeatureName).Msg("ocpp message")
		if _, err := c.request(ctx, core.NewHeartbeatRequest()); err != nil && ctx.Err() == nil && !errors.Is(err, errLost) {
			s.log.Warn().Str("error", safeError(err)).Msg("Heartbeat failed")
		}
	}
}

// runSender delivers the outbox in order, one message at a time, removing a
// message only after its confirmation. It returns when the connection is lost
// or ctx ends, leaving the unconfirmed message at the head for the next
// connection.
func (s *Sim) runSender(ctx context.Context, c *conn) {
	for {
		m, ok := s.out.next(ctx, c.lost)
		if !ok {
			return
		}
		c.awaitAnswers(ctx)
		txID, known := s.out.tx(m.local)
		s.logSend(m, txID)
		resp, err := c.request(ctx, m.build(txID, known))
		switch {
		case err == nil:
			s.out.pop(m.seq)
			s.afterSend(m, resp)
		case ctx.Err() != nil || errors.Is(err, errLost):
			return
		default:
			if !s.handleRefusal(ctx, m, err) {
				return
			}
		}
	}
}

func (s *Sim) logSend(m *message, txID int) {
	ev := s.log.Info().Str("dir", "out").Str("action", m.action).Int("connector", m.connector)
	if txID > 0 {
		ev = ev.Int("transaction_id", txID)
	}
	if m.queued || m.attempts > 0 {
		ev = ev.Bool("replayed", true)
	}
	ev.Msg("ocpp message")
}

// afterSend handles the CSMS's confirmation of a message.
func (s *Sim) afterSend(m *message, resp ocpp.Response) {
	if m.kind != kindStart {
		return
	}
	conf, ok := resp.(*core.StartTransactionConfirmation)
	if !ok || conf.IdTagInfo == nil {
		return
	}
	s.out.setTx(m.local, conf.TransactionId)
	local, id, status := m.local, conf.TransactionId, conf.IdTagInfo.Status
	s.log.Info().Str("dir", "in").Str("action", core.StartTransactionFeatureName).Int("connector", m.connector).
		Int("transaction_id", id).Str("status", string(status)).Msg("ocpp message")
	s.eng.post(func() { s.eng.onStartResult(local, id, status) })
}

// handleRefusal deals with a message the CSMS answered with an error: a
// transaction message is tried again after the retry interval (up to
// maxAttempts), anything else is dropped. false means ctx ended.
func (s *Sim) handleRefusal(ctx context.Context, m *message, err error) bool {
	m.attempts++
	code := "error"
	var oe *ocpp.Error
	if errors.As(err, &oe) {
		code = string(oe.Code)
	}
	if m.kind.transactional() && m.attempts < maxAttempts {
		s.log.Warn().Str("action", m.action).Str("error_code", code).Int("attempt", m.attempts).
			Dur("retry_in", s.cfg.RetryInterval).Msg("the CSMS refused a transaction message: trying again")
		return s.sleep(ctx, s.cfg.RetryInterval)
	}
	s.log.Error().Str("action", m.action).Str("error_code", code).Int("attempts", m.attempts).
		Msg("the CSMS refused a message: giving up on it")
	s.out.pop(m.seq)
	if m.kind == kindStart {
		s.out.dropTx(m.local)
		local := m.local
		s.eng.post(func() { s.eng.onStartFailed(local) })
	}
	return true
}

// ---- errors ----------------------------------------------------------------

// FatalError is a failure retrying cannot fix: the gateway refused this
// charger. Run returns it instead of reconnecting.
type FatalError struct {
	HTTPStatus int
	Reason     string
}

func (e *FatalError) Error() string { return e.Reason }

// ErrAuthRefused matches (errors.Is) a FatalError caused by HTTP 401.
var ErrAuthRefused = errors.New("authentication refused")

// Is lets errors.Is(err, ErrAuthRefused) recognise the 401 case.
func (e *FatalError) Is(target error) bool { return target == ErrAuthRefused && e.HTTPStatus == 401 }

// classifyDial turns a refused upgrade into a FatalError (nil: transient, retry).
func classifyDial(err error, id string) *FatalError {
	var he ocppws.HttpConnectionError
	if !errors.As(err, &he) {
		return nil
	}
	switch he.HttpCode {
	case 401:
		return &FatalError{401, "the gateway refused the credentials (HTTP 401): check the charger id and the OCPP password; not retrying"}
	case 403:
		return &FatalError{403, "the gateway refused this charger (HTTP 403): it may be disabled, not flagged is_simulated, or reachable only over TLS; not retrying"}
	case 404:
		return &FatalError{404, fmt.Sprintf("the gateway does not serve this path (HTTP 404): check --url (it ends in /ocpp) and the charger id %q; not retrying", id)}
	case 400:
		return &FatalError{400, "the gateway refused the connection request (HTTP 400): not retrying"}
	}
	return nil
}

// safeError renders a connection error for the log: the status for an HTTP
// refusal (never the response body), the error text otherwise.
func safeError(err error) string {
	var he ocppws.HttpConnectionError
	if errors.As(err, &he) {
		return fmt.Sprintf("HTTP %d", he.HttpCode)
	}
	return strings.TrimSpace(err.Error())
}
