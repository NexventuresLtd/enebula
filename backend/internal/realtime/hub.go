// Package realtime pushes live changes to signed-in clients over a WebSocket
// (R85): charging sessions (session.updated), the user's payments
// (payment.updated) and stations' public connector statuses
// (connector.status). The REST resources stay the authority: an event is a
// hint the client may apply, and every (re)connect refetches.
//
// A client gets a single-use ticket (POST /ws/ticket, 30 s, Redis) and opens
// GET /ws?ticket=…; the access token is never put in a URL. It then sends
// {"op":"subscribe","topic":"session:<id>"} (or unsubscribe); each topic is
// authorised when it is subscribed. The server sends
// {"topic","type","seq","data"}; seq grows by one on every frame of a
// connection and is allocated by the connection's own writer.
//
// Publishing never blocks: each connection has a bounded queue, and a
// connection whose queue is full is disconnected (it reconnects and
// refetches) rather than slowing the publisher or the other subscribers.
//
// The hub is in-process: the system runs one API process per database
// (docs/safety-policy.md). Fan-out across processes (Redis pub/sub) can be
// added behind Publisher without changing the producers.
package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fasthttp/websocket"
	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/identity"
)

// Publisher is what producers call. Publish must not block on I/O.
type Publisher interface {
	Publish(ctx context.Context, topic, typ string, data any) error
}

// NopPublisher drops every event (the default when no hub is wired).
type NopPublisher struct{}

// Publish does nothing.
func (NopPublisher) Publish(context.Context, string, string, any) error { return nil }

// Access answers the hub's questions about users and topics. user:<id> is
// decided by the hub itself (only that user).
type Access interface {
	// Principal reads the user's current principal; an error (unknown,
	// suspended) refuses the socket or closes an open one.
	Principal(ctx context.Context, userID uuid.UUID) (identity.Principal, error)
	// Session decides p's grant on session:<id> (GrantNone for an unknown id).
	Session(ctx context.Context, p identity.Principal, id uuid.UUID) (Grant, error)
	// Station reports whether station:<id> names a public station.
	Station(ctx context.Context, id uuid.UUID) (bool, error)
}

// Defaults of the protocol limits (Options' zero values).
const (
	DefaultMaxConnsPerUser  = 5
	DefaultMaxConns         = 10000
	DefaultMaxLifetime      = time.Hour
	DefaultPingInterval     = 30 * time.Second
	DefaultPongWait         = 60 * time.Second
	DefaultWriteWait        = 10 * time.Second
	DefaultRecheckEvery     = time.Minute
	DefaultQueueSize        = 64
	DefaultMaxMessageBytes  = 4 << 10
	DefaultMaxSubscriptions = 50
	DefaultInboundRate      = 5 // messages per second, sustained
	DefaultInboundBurst     = 20
)

// closeWait bounds how long a closing connection waits for the client's
// close frame before the socket is dropped.
const closeWait = 2 * time.Second

// claimWait: a reserved slot whose upgrade never reached the hub (the 101
// could not be written) is released after this long.
const claimWait = 30 * time.Second

// accessTimeout bounds one Access call.
const accessTimeout = 5 * time.Second

// Options configure a Hub. Zero values take the defaults above.
type Options struct {
	Access Access // required
	Clock  clock.Clock
	Log    zerolog.Logger

	MaxConnsPerUser int
	MaxConns        int
	// MaxLifetime: a connection is closed (1000, "reconnect") once it is this
	// old, checked every RecheckEvery; the client reconnects with a fresh
	// ticket and refetches.
	MaxLifetime time.Duration
	// PingInterval and PongWait: the server pings every PingInterval; a
	// connection that sends nothing (no pong, no message) for PongWait is dead.
	PingInterval, PongWait time.Duration
	WriteWait              time.Duration // one frame's write deadline
	// RecheckEvery: how often an open connection re-reads its user (a
	// suspended user, or one whose role or organization changed, is closed).
	RecheckEvery     time.Duration
	QueueSize        int   // frames queued per connection before it is dropped as too slow
	MaxMessageBytes  int64 // largest inbound message (1009 above it)
	MaxSubscriptions int   // topics per connection
	InboundRate      float64
	InboundBurst     int
}

func (o *Options) defaults() {
	set := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	setD := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	set(&o.MaxConnsPerUser, DefaultMaxConnsPerUser)
	set(&o.MaxConns, DefaultMaxConns)
	set(&o.QueueSize, DefaultQueueSize)
	set(&o.MaxSubscriptions, DefaultMaxSubscriptions)
	set(&o.InboundBurst, DefaultInboundBurst)
	setD(&o.MaxLifetime, DefaultMaxLifetime)
	setD(&o.PingInterval, DefaultPingInterval)
	setD(&o.PongWait, DefaultPongWait)
	setD(&o.WriteWait, DefaultWriteWait)
	setD(&o.RecheckEvery, DefaultRecheckEvery)
	if o.MaxMessageBytes <= 0 {
		o.MaxMessageBytes = DefaultMaxMessageBytes
	}
	if o.InboundRate <= 0 {
		o.InboundRate = DefaultInboundRate
	}
	if o.Clock == nil {
		o.Clock = clock.Real
	}
}

// Hub holds the open connections and their subscriptions.
type Hub struct {
	o   Options
	log zerolog.Logger

	mu      sync.RWMutex
	closed  bool
	total   int // slots: reserved upgrades and open connections
	perUser map[uuid.UUID]int
	clients map[*client]struct{}
	topics  map[string]map[*client]Grant
	wg      sync.WaitGroup // one per slot

	// Test hooks (export_test.go).
	newTicker   func(d time.Duration) (<-chan time.Time, func())
	beforeWrite atomic.Pointer[func(userID uuid.UUID)]
	afterServe  atomic.Pointer[func(userID uuid.UUID)]
}

// Errors of reserve, answered by the upgrade handler.
var (
	errHubClosed      = errors.New("realtime: shutting down")
	errTooManyForUser = errors.New("realtime: too many connections for this user")
	errTooMany        = errors.New("realtime: too many connections")
)

// NewHub builds a hub.
func NewHub(o Options) (*Hub, error) {
	if o.Access == nil {
		return nil, errors.New("realtime: Access is required")
	}
	o.defaults()
	return &Hub{
		o: o, log: o.Log.With().Str("component", "realtime").Logger(),
		perUser: map[uuid.UUID]int{}, clients: map[*client]struct{}{}, topics: map[string]map[*client]Grant{},
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
	}, nil
}

// slot is one reserved connection: counted against the caps and the
// shutdown wait from the upgrade until the connection ends.
type slot struct {
	h       *Hub
	user    uuid.UUID
	claimed atomic.Bool
	once    sync.Once
	timer   *time.Timer
}

// reserve takes a slot for user, or refuses (closed, per-user cap, global cap).
func (h *Hub) reserve(user uuid.UUID) (*slot, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.closed:
		return nil, errHubClosed
	case h.perUser[user] >= h.o.MaxConnsPerUser:
		return nil, errTooManyForUser
	case h.total >= h.o.MaxConns:
		return nil, errTooMany
	}
	h.total++
	h.perUser[user]++
	h.wg.Add(1)
	s := &slot{h: h, user: user}
	s.timer = time.AfterFunc(claimWait, func() {
		if s.claimed.CompareAndSwap(false, true) {
			s.release()
		}
	})
	return s, nil
}

// claim hands the slot to a connection; false when it was already released.
func (s *slot) claim() bool {
	if !s.claimed.CompareAndSwap(false, true) {
		return false
	}
	s.timer.Stop()
	return true
}

// release returns the slot (once).
func (s *slot) release() {
	s.once.Do(func() {
		s.timer.Stop()
		h := s.h
		h.mu.Lock()
		h.total--
		if h.perUser[s.user]--; h.perUser[s.user] <= 0 {
			delete(h.perUser, s.user)
		}
		h.mu.Unlock()
		h.wg.Done()
	})
}

// Publish sends an event to every subscriber of topic. It never blocks: a
// subscriber whose queue is full is disconnected. data is marshalled once;
// a value that cannot be marshalled (or panics doing so) is an error and
// reaches nobody.
func (h *Hub) Publish(_ context.Context, topic, typ string, data any) error {
	return h.publish(topic, typ, data, data, true)
}

// PublishScoped is Publish with two forms of the event: full for
// subscribers granted GrantFull, limited for GrantLimited ones (nil: they
// get nothing).
func (h *Hub) PublishScoped(_ context.Context, topic, typ string, full, limited any) error {
	return h.publish(topic, typ, full, limited, false)
}

func (h *Hub) publish(topic, typ string, full, limited any, same bool) (err error) {
	defer func() {
		if r := recover(); r != nil {
			h.log.Error().Str("topic", topic).Str("type", typ).Str("panic", fmt.Sprintf("%T", r)).
				Msg("realtime: panic while publishing; event dropped")
			err = fmt.Errorf("realtime: panic while publishing %s", typ)
		}
	}()
	fullRaw, err := json.Marshal(full)
	if err != nil {
		return fmt.Errorf("realtime: encoding %s: %w", typ, err)
	}
	limitedRaw := fullRaw
	if !same {
		limitedRaw = nil
		if limited != nil {
			if limitedRaw, err = json.Marshal(limited); err != nil {
				return fmt.Errorf("realtime: encoding %s: %w", typ, err)
			}
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c, g := range h.topics[topic] {
		raw := fullRaw
		if g != GrantFull {
			raw = limitedRaw
		}
		if raw != nil {
			c.enqueue(frame{Topic: topic, Type: typ, Data: raw})
		}
	}
	return nil
}

// Close closes every connection with 1001 and waits for them (and for
// reserved upgrades) to end, or for ctx. No new connection is accepted.
func (h *Hub) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closed = true
	for c := range h.clients {
		c.kill(websocket.CloseGoingAway, reasonShutdown)
	}
	h.mu.Unlock()
	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		h.mu.Lock()
		for c := range h.clients {
			_ = c.conn.Close()
		}
		h.mu.Unlock()
		return ctx.Err()
	}
}

// Stats is a snapshot for tests and diagnostics.
type Stats struct {
	Slots, Connections, Topics int
}

// Stats counts slots, open connections and topics with a subscriber.
func (h *Hub) Stats() Stats {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return Stats{Slots: h.total, Connections: len(h.clients), Topics: len(h.topics)}
}

func (h *Hub) add(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[c] = struct{}{}
	if h.closed {
		c.kill(websocket.CloseGoingAway, reasonShutdown)
	}
}

// remove forgets c and its subscriptions.
func (h *Hub) remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
	for t := range c.subs {
		h.unsubLocked(c, t)
	}
}

func (h *Hub) sub(c *client, topic string, g Grant) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.topics[topic]
	if m == nil {
		m = map[*client]Grant{}
		h.topics[topic] = m
	}
	m[c] = g
}

func (h *Hub) unsub(c *client, topic string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.unsubLocked(c, topic)
}

func (h *Hub) unsubLocked(c *client, topic string) {
	if m := h.topics[topic]; m != nil {
		delete(m, c)
		if len(m) == 0 {
			delete(h.topics, topic)
		}
	}
}

// authorize decides p's grant on t.
func (h *Hub) authorize(ctx context.Context, p identity.Principal, t Topic) (Grant, error) {
	switch t.Kind {
	case KindUser:
		if t.ID == p.UserID {
			return GrantFull, nil
		}
		return GrantNone, nil
	case KindSession:
		return h.o.Access.Session(ctx, p, t.ID)
	case KindStation:
		ok, err := h.o.Access.Station(ctx, t.ID)
		if err != nil || !ok {
			return GrantNone, err
		}
		return GrantFull, nil
	}
	return GrantNone, nil
}
