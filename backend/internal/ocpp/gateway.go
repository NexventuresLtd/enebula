// Package ocpp is the CSMS side of OCPP 1.6J: the WebSocket gateway that
// chargers (and the Task 13 simulator) connect to at /ocpp/{chargerIdentity}.
//
// It authenticates chargers (HTTP Basic, the stations package's password
// check), keeps one live connection per charger (a newer one replaces an
// older one), stores every inbound and outbound frame in charger_events,
// mirrors liveness to chargers/charger_connections (and Redis), handles the
// Core profile messages, allocates and deduplicates transaction ids
// (ocpp_transactions), and sends commands (RemoteStart, RemoteStop,
// ChangeAvailability, Reset) with a timeout. The rest of the system hears
// about chargers only through SessionSink.
//
// OCPP framing, validation and the per-charger command queue come from
// github.com/lorenzodonini/ocpp-go (ocppj + ocpp1.6); the socket layer is the
// gateway's own ws.WsServer implementation (server.go explains why).
//
// HARDWARE NOT VERIFIED: this follows the OCPP 1.6 specification. How the
// pilot chargers (WeGood + WiFi OCPP module, docs/02) actually behave
// (Basic auth over TLS, measurands, units, offline queueing, clock) is unknown
// until commissioning.
package ocpp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/stations"
)

// subprotocolOCPP16 is the only WebSocket subprotocol accepted.
const subprotocolOCPP16 = "ocpp1.6"

// Bookkeeping limits.
const (
	touchEvery     = time.Second      // last_seen_at is written at most this often per connection
	handlerTimeout = 15 * time.Second // database work for one inbound message
	sinkTimeout    = 10 * time.Second
	drainWait      = 10 * time.Second // in-flight handlers at shutdown
)

// PasswordVerifier checks a charger's OCPP password. *stations.Service
// implements it (timing-safe for unknown identities).
type PasswordVerifier interface {
	VerifyChargerPassword(ctx context.Context, identity, password string) (bool, error)
}

// Deps are the gateway's collaborators.
type Deps struct {
	Pool  *pgxpool.Pool
	Cfg   config.Config
	Clock clock.Clock // nil means clock.Real
	Sink  SessionSink // nil means NoopSink
	// Redis is optional: nil means no live-state mirror (ebc:charger:<id>:online)
	// and no auth-failure limiter.
	Redis *redis.Client
	Log   zerolog.Logger
	// Verifier is optional: nil builds a stations.Service on Pool (bcrypt
	// cost 12). Tests pass one with the cost their chargers were made with.
	Verifier PasswordVerifier
}

// versionHandler is the OCPP-version seam: everything specific to one
// protocol version (message types, the library's CSMS object, command
// encoding). Only OCPP 1.6 exists; a 2.0.1 handler would sit beside it and be
// chosen by the negotiated subprotocol.
type versionHandler interface {
	// run serves until stop is called.
	run()
	stop()
	// send queues a command for the connection key; done is called once
	// with the charger's status string or an error, unless send fails.
	send(key string, cmd command, done func(status string, err error)) error
}

// Gateway is the OCPP CSMS endpoint.
type Gateway struct {
	pool       *pgxpool.Pool
	cfg        config.Config
	clock      clock.Clock
	sink       SessionSink
	rdb        *redis.Client
	log        zerolog.Logger
	verifier   PasswordVerifier
	cmdTimeout time.Duration

	reg    *registry
	events *eventWriter
	ws     *wsServer
	v      versionHandler

	ready   chan struct{}
	addr    atomic.Pointer[string]
	started atomic.Bool

	// newTicker drives the heartbeat monitor (tests substitute a channel).
	newTicker func(time.Duration) (<-chan time.Time, func())

	inflightMu sync.Mutex
	inflight   sync.WaitGroup
	draining   bool

	unknownAuthFailures atomic.Int64

	// sinkOnline: chargers the sink was last told are online (OnConnected
	// without a later OnDisconnected). Entries are removed when offline.
	sinkMu     sync.Mutex
	sinkOnline map[uuid.UUID]bool

	// active counts connections, upgrades in progress included (the cap).
	active atomic.Int64

	// Test hooks: at the start of every inbound handler; in teardown between
	// marking a connection done and the library forgetting it; in the write
	// pump before each frame.
	testHookHandler     atomic.Pointer[func(action string)]
	testHookTeardown    atomic.Pointer[func(c *conn)]
	testHookBeforeWrite atomic.Pointer[func(c *conn)]
	testHookGuardWait   atomic.Pointer[func()]
}

// New builds a gateway; Start runs it.
func New(d Deps) *Gateway {
	g := &Gateway{
		pool: d.Pool, cfg: d.Cfg, clock: d.Clock, sink: d.Sink, rdb: d.Redis, log: d.Log,
		verifier: d.Verifier, cmdTimeout: d.Cfg.OCPPCommandTimeout,
		reg: newRegistry(), ready: make(chan struct{}), sinkOnline: map[uuid.UUID]bool{},
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
	}
	if g.clock == nil {
		g.clock = clock.Real
	}
	if g.sink == nil {
		g.sink = NoopSink{}
	}
	if g.cmdTimeout <= 0 {
		g.cmdTimeout = 30 * time.Second
	}
	if g.cfg.HeartbeatInterval <= 0 {
		g.cfg.HeartbeatInterval = 30 * time.Second
	}
	if g.cfg.OfflineAfter <= 0 {
		g.cfg.OfflineAfter = 90 * time.Second
	}
	if g.cfg.OCPPMaxConnections <= 0 {
		g.cfg.OCPPMaxConnections = 1000
	}
	return g
}

// Ready is closed once Start is accepting connections.
func (g *Gateway) Ready() <-chan struct{} { return g.ready }

// Addr is the address Start listens on ("" before it does).
func (g *Gateway) Addr() string {
	if a := g.addr.Load(); a != nil {
		return *a
	}
	return ""
}

// Start listens on Cfg.OCPPAddr and serves chargers until ctx ends, then
// closes every connection (each recorded as disconnected), waits for
// in-flight messages and returns nil. A listen or serve failure is returned.
// It may be called once.
func (g *Gateway) Start(ctx context.Context) error {
	if !g.started.CompareAndSwap(false, true) {
		return errors.New("ocpp: gateway already started")
	}
	if g.pool == nil {
		return errors.New("ocpp: a database pool is required")
	}
	if g.verifier == nil {
		svc, err := stations.NewService(stations.Options{Pool: g.pool, Clock: g.clock})
		if err != nil {
			return err
		}
		g.verifier = svc
	}
	if err := g.resetStale(ctx); err != nil {
		return fmt.Errorf("ocpp: resetting connection state: %w", err)
	}
	ln, err := net.Listen("tcp", g.cfg.OCPPAddr)
	if err != nil {
		return fmt.Errorf("ocpp: listen: %w", err)
	}
	addr := ln.Addr().String()
	g.addr.Store(&addr)

	g.events = newEventWriter(g.pool, g.log, g.touchDB)
	g.ws = newWSServer(g, ln)
	g.v = newV16(g, g.ws)

	served := make(chan struct{})
	go func() {
		defer close(served)
		g.v.run()
	}()
	select {
	case <-g.ws.ready:
	case <-served:
	}
	close(g.ready)

	monitorCtx, stopMonitor := context.WithCancel(context.Background())
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		g.monitor(monitorCtx)
	}()

	select {
	case <-ctx.Done():
	case <-served: // Serve failed
	}
	var serveErr error
	select {
	case serveErr = <-g.ws.errC:
	default:
	}

	stopMonitor()
	<-monitorDone
	g.v.stop()
	<-served
	g.drain()
	g.events.close()
	return serveErr
}

// enter registers an in-flight inbound handler; false during shutdown.
func (g *Gateway) enter() bool {
	g.inflightMu.Lock()
	defer g.inflightMu.Unlock()
	if g.draining {
		return false
	}
	g.inflight.Add(1)
	return true
}

func (g *Gateway) leave() { g.inflight.Done() }

func (g *Gateway) drain() {
	g.inflightMu.Lock()
	g.draining = true
	g.inflightMu.Unlock()
	done := make(chan struct{})
	go func() { g.inflight.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(drainWait):
		g.log.Error().Msg("ocpp: in-flight messages did not finish before shutdown")
	}
}

// resetStale clears what a crashed process left: no socket is open yet, so
// no charger is connected and no connection row is open.
func (g *Gateway) resetStale(ctx context.Context) error {
	now := g.clock.Now()
	return db.WithTx(ctx, g.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE chargers SET connected = false WHERE connected`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE charger_connections
			SET disconnected_at = GREATEST($1::timestamptz, connected_at), close_reason = 'server_restart'
			WHERE disconnected_at IS NULL`, now)
		return err
	})
}

func onlineKey(id uuid.UUID) string { return "ebc:charger:" + id.String() + ":online" }

// connectionOpened records a new, authenticated connection as its charger's
// current one, replacing (and closing) an older one. newClient is the
// library's hook (it creates the per-client request queue).
func (g *Gateway) connectionOpened(c *conn, newClient func(ocppws.Channel)) bool {
	old, err, ok := g.recordOpened(c, newClient)
	if !ok {
		return false
	}
	if old != nil {
		old.close(websocket.ClosePolicyViolation, "replaced")
	}
	g.events.add(eventRow{chargerID: &c.chargerID, identity: c.identity, direction: "in", action: "connected",
		payload:   mustJSON(map[string]any{"remote_ip": c.remoteIP, "user_agent": c.userAgent, "replaced": old != nil}),
		simulated: c.simulated})
	g.log.Info().Str("charger_id", c.chargerID.String()).Str("identity", c.identity).Bool("replaced", old != nil).
		Msg("ocpp: charger connected")
	if err != nil {
		// Without its connection row the charger would look offline: drop it
		// and let it reconnect. The sink was not told about it.
		c.close(websocket.CloseTryAgainLater, "store_failed")
	}
	return true
}

// recordOpened is connectionOpened's part under the charger's lock: the
// registry, the database, Redis and the ordered OnConnected.
func (g *Gateway) recordOpened(c *conn, newClient func(ocppws.Channel)) (old *conn, err error, ok bool) {
	unlock := g.reg.lockCharger(c.chargerID)
	defer unlock()
	old, ok = g.reg.add(c)
	if !ok {
		return nil, nil, false
	}
	if newClient != nil {
		newClient(c)
	}
	now := g.clock.Now()
	ctx, cancel := context.WithTimeout(context.Background(), handlerTimeout)
	defer cancel()
	err = db.WithTx(ctx, g.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO charger_connections (charger_id, connected_at, remote_addr, protocol)
			VALUES ($1, $2, $3, $4) RETURNING id`, c.chargerID, now, c.remoteIP, subprotocolOCPP16).Scan(&c.rowID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE chargers SET connected = true, last_seen_at = $2 WHERE id = $1`, c.chargerID, now)
		return err
	})
	if err != nil {
		g.log.Error().Err(err).Str("charger_id", c.chargerID.String()).Msg("ocpp: could not record a connection")
	} else {
		g.setOnline(ctx, c.chargerID)
		// Under this charger's own lock, so the sink hears connects and
		// disconnects of one charger in the order they happened, without
		// holding up any other charger.
		g.setSinkOnline(c.chargerID, true)
		g.callSink("OnConnected", c.chargerID, func(ctx context.Context) error { return g.sink.OnConnected(ctx, c.chargerID) })
	}
	c.lastTouch.Store(now.UnixNano())
	close(c.opened)
	return old, err, true
}

// setSinkOnline records what the sink was last told about a charger and
// reports what it was before. The caller holds the charger's lock.
func (g *Gateway) setSinkOnline(id uuid.UUID, online bool) (was bool) {
	g.sinkMu.Lock()
	defer g.sinkMu.Unlock()
	was = g.sinkOnline[id]
	if online {
		g.sinkOnline[id] = true
	} else {
		delete(g.sinkOnline, id)
	}
	return was
}

// callSink runs one sink call with a timeout. A sink error or panic is
// logged (without arguments: no id tags) and never reaches the charger: the
// gateway's own data is already stored.
func (g *Gateway) callSink(what string, chargerID uuid.UUID, fn func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), sinkTimeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			g.log.Error().Str("call", what).Str("charger_id", chargerID.String()).Str("panic", fmt.Sprintf("%T", r)).
				Msg("ocpp: panic in the session sink; recovered (the data is stored)")
		}
	}()
	if err := fn(ctx); err != nil {
		g.log.Error().Err(err).Str("call", what).Str("charger_id", chargerID.String()).
			Msg("ocpp: session sink failed; the charger was still answered (the data is stored)")
	}
}

// connectionClosed records the end of a connection. Only the charger's
// current connection makes it offline and reaches the sink; a replaced one
// just closes its own charger_connections row.
func (g *Gateway) connectionClosed(c *conn) {
	current, reason := g.recordClosed(c)
	g.events.add(eventRow{chargerID: &c.chargerID, identity: c.identity, direction: "in", action: "disconnected",
		payload: mustJSON(map[string]any{"reason": reason, "current": current}), simulated: c.simulated})
	g.log.Info().Str("charger_id", c.chargerID.String()).Str("reason", reason).Bool("current", current).
		Msg("ocpp: charger disconnected")
}

// recordClosed is connectionClosed's part under the charger's lock.
func (g *Gateway) recordClosed(c *conn) (current bool, reason string) {
	unlock := g.reg.lockCharger(c.chargerID)
	defer unlock()
	current = g.reg.remove(c)
	now := g.clock.Now()
	reason = c.reason()
	ctx, cancel := context.WithTimeout(context.Background(), handlerTimeout)
	defer cancel()
	err := db.WithTx(ctx, g.pool, func(tx pgx.Tx) error {
		if c.rowID != uuid.Nil {
			if _, err := tx.Exec(ctx, `UPDATE charger_connections
				SET disconnected_at = GREATEST($2::timestamptz, connected_at), close_reason = $3
				WHERE id = $1 AND disconnected_at IS NULL`, c.rowID, now, reason); err != nil {
				return err
			}
		}
		if current {
			_, err := tx.Exec(ctx, `UPDATE chargers SET connected = false WHERE id = $1`, c.chargerID)
			return err
		}
		return nil
	})
	if err != nil {
		g.log.Error().Err(err).Str("charger_id", c.chargerID.String()).Msg("ocpp: could not record a disconnection")
	}
	if current {
		g.clearOnline(ctx, c.chargerID)
		// Only if the sink was told the charger is online (a connection whose
		// row could not be stored was never announced).
		if g.setSinkOnline(c.chargerID, false) {
			g.callSink("OnDisconnected", c.chargerID, func(ctx context.Context) error { return g.sink.OnDisconnected(ctx, c.chargerID) })
		}
	}
	return current, reason
}

// seen marks c alive now; last_seen_at (and the Redis TTL) follow, written at
// most once per touchEvery.
func (g *Gateway) seen(c *conn) {
	now := g.clock.Now()
	c.lastSeen.Store(now.UnixNano())
	last := c.lastTouch.Load()
	if now.UnixNano()-last < int64(touchEvery) && now.UnixNano() >= last {
		return
	}
	if c.lastTouch.CompareAndSwap(last, now.UnixNano()) {
		g.events.addTouch(c.chargerID, now)
	}
}

// touchDB writes last_seen_at (never backwards) and refreshes the Redis
// online key only if it still exists (a late touch never revives an offline
// charger).
func (g *Gateway) touchDB(ctx context.Context, chargerID uuid.UUID, at time.Time) {
	if _, err := g.pool.Exec(ctx, `UPDATE chargers SET last_seen_at = GREATEST(COALESCE(last_seen_at, $2), $2)
		WHERE id = $1`, chargerID, at); err != nil {
		g.log.Error().Err(err).Msg("ocpp: could not update last_seen_at")
	}
	if g.rdb != nil {
		rctx, cancel := context.WithTimeout(ctx, redisTimeout)
		defer cancel()
		if err := g.rdb.SetArgs(rctx, onlineKey(chargerID), "1",
			redis.SetArgs{Mode: "XX", TTL: g.cfg.OfflineAfter}).Err(); err != nil && !errors.Is(err, redis.Nil) {
			g.log.Warn().Err(err).Msg("ocpp: could not refresh the online key")
		}
	}
}

func (g *Gateway) setOnline(ctx context.Context, id uuid.UUID) {
	if g.rdb == nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	if err := g.rdb.Set(rctx, onlineKey(id), "1", g.cfg.OfflineAfter).Err(); err != nil {
		g.log.Warn().Err(err).Msg("ocpp: could not set the online key")
	}
}

func (g *Gateway) clearOnline(ctx context.Context, id uuid.UUID) {
	if g.rdb == nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	if err := g.rdb.Del(rctx, onlineKey(id)).Err(); err != nil {
		g.log.Warn().Err(err).Msg("ocpp: could not clear the online key")
	}
}

// Disconnect closes the charger's live connection (R81: after its
// credentials were rotated) and waits until it is recorded as offline. It is
// a no-op for a charger that is not connected.
func (g *Gateway) Disconnect(ctx context.Context, chargerID uuid.UUID) error {
	c := g.reg.current(chargerID)
	if c == nil {
		return nil
	}
	c.close(websocket.ClosePolicyViolation, "disconnected_by_server")
	select {
	case <-c.finished:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// chargerLocksLen is how many per-charger lock objects exist (tests).
func (g *Gateway) chargerLocksLen() int { return g.reg.locksLen() }
