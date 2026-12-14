package ocpp

import (
	"crypto/tls"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// Per-connection limits.
const (
	outQueueLen    = 64             // frames waiting to be written; a full queue closes the connection
	maxPendingIDs  = 128            // message ids remembered to label responses in charger_events
	floodRate      = 50             // inbound frames per second, sustained
	floodBurst     = 50             // and in a burst
	floodTolerance = 2 * floodBurst // frames refused within floodWindow before the connection is closed
	floodWindow    = 10 * time.Second
	turnWait       = handlerTimeout + 2*sinkTimeout // longest a handler can hold its connection's turn
)

// floodLimits are the inbound limits new connections get. A variable only so
// a test that drives commands faster than 50 answers a second can raise it
// (before the gateway starts); production never changes it.
var floodLimits = struct{ rate, burst float64 }{floodRate, floodBurst}

// conn is one live WebSocket from a charger. key is unique per connection
// (never reused), so the library's per-client state (request queue, pending
// calls, callbacks) of a replaced connection can never mix with its
// successor's.
type conn struct {
	key       string
	chargerID uuid.UUID
	identity  string
	simulated bool
	remoteIP  string
	userAgent string
	ws        *websocket.Conn

	rowID uuid.UUID // its charger_connections row

	out      chan []byte
	closing  chan struct{} // closed by close(): the write pump sends the close frame
	done     chan struct{} // closed when the read side has ended (teardown started)
	finished chan struct{} // closed when teardown (state, DB, sink) is complete
	opened   chan struct{} // closed when connectionOpened has recorded it

	closeOnce    sync.Once
	teardownOnce sync.Once
	closeCode    int
	closeReason  string // ours (replaced, heartbeat_timeout, ...); "" means the peer or the network ended it

	lastSeen  atomic.Int64 // clock.Now().UnixNano() of the last inbound frame or ping
	lastTouch atomic.Int64 // when last_seen_at was last written

	bootRejected atomic.Bool // a BootNotification was answered Rejected

	// turn is held from the moment the read loop hands a call to the
	// library until its handler ends: one handler at a time per connection,
	// in arrival order.
	// respMu is held while the read loop hands an answer (CALLRESULT or
	// CALLERROR) to the library, and by the dispatcher's timeout: a timeout
	// never interleaves with an answer (see dispatcher.go).
	respMu sync.Mutex

	turn  chan struct{}
	gated string // id of the call holding the turn (guarded by pendingMu)

	pendingMu sync.Mutex
	inCalls   map[string]string // charger CALL id -> action (labels our CALLRESULT)
	outCalls  map[string]string // our CALL id -> action (labels the charger's answer)

	bucket tokenBucket
}

func newConn(key string, chargerID uuid.UUID, identity string, simulated bool, ws *websocket.Conn) *conn {
	return &conn{
		key: key, chargerID: chargerID, identity: identity, simulated: simulated, ws: ws,
		out: make(chan []byte, outQueueLen), closing: make(chan struct{}), done: make(chan struct{}),
		finished: make(chan struct{}), opened: make(chan struct{}), turn: make(chan struct{}, 1),
		inCalls: map[string]string{}, outCalls: map[string]string{},
		bucket: tokenBucket{rate: floodLimits.rate, burst: floodLimits.burst, tokens: floodLimits.burst, last: time.Now()},
	}
}

// ws.Channel.
func (c *conn) ID() string                               { return c.key }
func (c *conn) RemoteAddr() net.Addr                     { return c.ws.RemoteAddr() }
func (c *conn) TLSConnectionState() *tls.ConnectionState { return nil } // TLS ends at the proxy

// takeTurn waits until the previous gated call of this connection has been
// answered (its answer written), then marks id as the call holding the turn.
// It gives up when the connection is closing (false), and after turnWait
// proceeds anyway (an answer that was never written must not stall the
// charger for good).
func (c *conn) takeTurn(id string) bool {
	t := time.NewTimer(turnWait)
	defer t.Stop()
	select {
	case c.turn <- struct{}{}:
	case <-c.closing:
		return false
	case <-t.C:
		c.releaseTurn()
		select {
		case c.turn <- struct{}{}:
		case <-c.closing:
			return false
		}
	}
	c.pendingMu.Lock()
	c.gated = id
	c.pendingMu.Unlock()
	return true
}

// answered hands the turn back if id is the call holding it.
func (c *conn) answered(id string) {
	c.pendingMu.Lock()
	holds := c.gated == id && id != ""
	if holds {
		c.gated = ""
	}
	c.pendingMu.Unlock()
	if holds {
		c.releaseTurn()
	}
}

// releaseTurn frees the turn (nil-safe).
func (c *conn) releaseTurn() {
	if c == nil {
		return
	}
	select {
	case <-c.turn:
	default:
	}
}

// close asks the write pump to send a close frame and end the connection.
// The first reason wins.
func (c *conn) close(code int, reason string) {
	c.closeOnce.Do(func() {
		c.closeCode, c.closeReason = code, reason
		close(c.closing)
	})
}

// reason is why the connection ended, for charger_connections.close_reason.
func (c *conn) reason() string {
	select {
	case <-c.closing:
		return c.closeReason
	default:
		return "closed_by_charger"
	}
}

// remember records a CALL id with its action, bounded.
func remember(m map[string]string, id, action string) {
	if len(m) >= maxPendingIDs {
		clear(m)
	}
	m[id] = action
}

func (c *conn) rememberCall(inbound bool, id, action string) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	if inbound {
		remember(c.inCalls, id, action)
	} else {
		remember(c.outCalls, id, action)
	}
}

// answeredCall returns (and forgets) the action of the CALL a response answers.
func (c *conn) answeredCall(inbound bool, id string) string {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	m := c.inCalls
	if inbound { // an inbound response answers one of our outbound calls
		m = c.outCalls
	}
	a, ok := m[id]
	if !ok {
		return "unknown"
	}
	delete(m, id)
	return a
}

// tokenBucket is a per-connection inbound flood limiter (wall-clock time: it
// protects the process, not business logic). Only the read pump uses it. A
// charger following OCPP (one call at a time, waiting for each answer) never
// comes near it.
type tokenBucket struct {
	rate, burst float64
	tokens      float64
	last        time.Time
	windowStart time.Time
	refused     int // frames refused since windowStart
}

// allow takes one token; it reports whether the frame may be handled and
// whether the sender was refused so often within floodWindow that it must go.
func (b *tokenBucket) allow(now time.Time) (ok, abusive bool) {
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, false
	}
	if now.Sub(b.windowStart) > floodWindow {
		b.windowStart, b.refused = now, 0
	}
	b.refused++
	return false, b.refused > floodTolerance
}

// registry holds the live connections: by key (every open socket) and by
// charger (the current one; a newer connection replaces an older one).
type registry struct {
	mu        sync.Mutex
	byKey     map[string]*conn
	byCharger map[uuid.UUID]*conn
	closed    bool

	// locks serialise connect and disconnect bookkeeping (and the ordered
	// connection sink calls) per charger: one lock object per charger, kept
	// only while someone holds or waits for it, so a slow sink never delays
	// another charger and memory stays bounded.
	lmu   sync.Mutex
	locks map[uuid.UUID]*chargerLock
}

type chargerLock struct {
	mu   sync.Mutex
	refs int // holders and waiters
}

func newRegistry() *registry {
	return &registry{byKey: map[string]*conn{}, byCharger: map[uuid.UUID]*conn{}, locks: map[uuid.UUID]*chargerLock{}}
}

// lockCharger takes the charger's own lock and returns its release.
func (r *registry) lockCharger(id uuid.UUID) (unlock func()) {
	r.lmu.Lock()
	l := r.locks[id]
	if l == nil {
		l = &chargerLock{}
		r.locks[id] = l
	}
	l.refs++
	r.lmu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		r.lmu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(r.locks, id)
		}
		r.lmu.Unlock()
	}
}

func (r *registry) locksLen() int {
	r.lmu.Lock()
	defer r.lmu.Unlock()
	return len(r.locks)
}

// add registers c as the current connection of its charger and returns the
// connection it replaces (nil if none). It refuses after shutdown.
func (r *registry) add(c *conn) (old *conn, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, false
	}
	r.byKey[c.key] = c
	old = r.byCharger[c.chargerID]
	r.byCharger[c.chargerID] = c
	return old, true
}

// remove forgets c and reports whether it was its charger's current
// connection (only then is the charger offline).
func (r *registry) remove(c *conn) (wasCurrent bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byKey, c.key)
	if r.byCharger[c.chargerID] == c {
		delete(r.byCharger, c.chargerID)
		return true
	}
	return false
}

func (r *registry) byKeyGet(key string) *conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byKey[key]
}

func (r *registry) current(chargerID uuid.UUID) *conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byCharger[chargerID]
}

func (r *registry) currentAll() []*conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*conn, 0, len(r.byCharger))
	for _, c := range r.byCharger {
		out = append(out, c)
	}
	return out
}

// shut refuses new registrations and returns every open connection.
func (r *registry) shut() []*conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	out := make([]*conn, 0, len(r.byKey))
	for _, c := range r.byKey {
		out = append(out, c)
	}
	return out
}
