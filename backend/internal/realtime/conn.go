package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/fasthttp/websocket"
	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
)

// Close reasons. They name the cause only: never a token, ticket or id.
const (
	reasonShutdown     = "server shutting down"
	reasonLifetime     = "reconnect"
	reasonTooSlow      = "too slow"
	reasonInactive     = "account inactive"
	reasonChanged      = "account changed"
	reasonInternal     = "internal error"
	reasonUnavailable  = "try again"
	reasonClientClosed = ""
)

// frame is one queued server message; seq is added by the writer.
type frame struct {
	Topic string          `json:"topic,omitempty"`
	Type  string          `json:"type"`
	Seq   int64           `json:"seq"`
	Data  json.RawMessage `json:"data"`
}

// client is one open connection. The reader goroutine owns subs; the writer
// goroutine owns seq and every write except close frames.
type client struct {
	h      *Hub
	conn   *websocket.Conn
	p      identity.Principal
	log    zerolog.Logger
	opened time.Time

	send chan frame

	dead      chan struct{}
	deadOnce  sync.Once
	closeCode int
	closeWhy  string

	subs    map[string]Grant
	seq     int64
	limiter bucket
}

// enqueue queues f without blocking; a full queue disconnects the client.
func (c *client) enqueue(f frame) {
	select {
	case <-c.dead:
		return
	default:
	}
	select {
	case c.send <- f:
	default:
		c.kill(websocket.ClosePolicyViolation, reasonTooSlow)
	}
}

// kill marks the connection for closing with code and reason (first call
// wins). The writer sends the close frame; it never blocks the caller.
func (c *client) kill(code int, why string) {
	c.deadOnce.Do(func() {
		c.closeCode, c.closeWhy = code, why
		close(c.dead)
	})
}

func (c *client) isDead() bool {
	select {
	case <-c.dead:
		return true
	default:
		return false
	}
}

// serve runs one upgraded connection until it ends. It runs on the
// connection's own (hijacked) goroutine and returns the slot when done.
func (h *Hub) serve(conn *websocket.Conn, p identity.Principal, s *slot) {
	if !s.claim() {
		// The slot was released while the upgrade was in flight.
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseTryAgainLater, reasonUnavailable), time.Now().Add(h.o.WriteWait))
		_ = conn.Close()
		return
	}
	if hook := h.afterServe.Load(); hook != nil {
		defer (*hook)(p.UserID) // runs after release
	}
	defer s.release()
	c := &client{
		h: h, conn: conn, p: p, opened: h.o.Clock.Now(),
		log:  h.log.With().Str("user_id", p.UserID.String()).Logger(),
		send: make(chan frame, h.o.QueueSize), dead: make(chan struct{}), subs: map[string]Grant{},
		limiter: bucket{rate: h.o.InboundRate, burst: float64(h.o.InboundBurst), tokens: float64(h.o.InboundBurst),
			last: h.o.Clock.Now()},
	}
	h.add(c)
	pingC, stopPing := h.newTicker(h.o.PingInterval)
	maintC, stopMaint := h.newTicker(h.o.RecheckEvery)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		c.writeLoop(pingC, maintC)
	}()
	c.readLoop()
	c.kill(websocket.CloseNormalClosure, reasonClientClosed)
	<-writerDone
	stopPing()
	stopMaint()
	h.remove(c)
	_ = conn.Close()
}

// writeLoop writes queued frames (allocating seq), pings, and runs the
// periodic checks, until the connection is killed; it then sends the close
// frame. A panic closes this connection only (1011).
func (c *client) writeLoop(pingC, maintC <-chan time.Time) {
	defer func() {
		if r := recover(); r != nil {
			c.log.Error().Str("panic", fmt.Sprintf("%T", r)).Msg("realtime: panic in a connection's writer; connection closed")
			c.kill(websocket.CloseInternalServerErr, reasonInternal)
			c.sendClose()
		}
	}()
	for {
		select {
		case <-c.dead:
			c.sendClose()
			return
		case f := <-c.send:
			if c.isDead() {
				continue // the close frame goes out next
			}
			if hook := c.h.beforeWrite.Load(); hook != nil {
				(*hook)(c.p.UserID)
			}
			c.seq++
			f.Seq = c.seq
			raw, err := json.Marshal(f)
			if err != nil {
				c.log.Error().Err(err).Msg("realtime: encoding a frame")
				c.kill(websocket.CloseInternalServerErr, reasonInternal)
				continue
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(c.h.o.WriteWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
				c.kill(websocket.CloseAbnormalClosure, reasonClientClosed)
			}
		case <-pingC:
			if err := c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(c.h.o.WriteWait)); err != nil {
				c.kill(websocket.CloseAbnormalClosure, reasonClientClosed)
			}
		case <-maintC:
			c.maintain()
		}
	}
}

// sendClose sends the close frame (unless the peer is gone) and gives the
// reader closeWait to see the peer's answer.
func (c *client) sendClose() {
	if c.closeCode != websocket.CloseAbnormalClosure {
		_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(c.closeCode, c.closeWhy),
			time.Now().Add(c.h.o.WriteWait))
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(closeWait))
}

// maintain closes a connection past its lifetime, and one whose user is
// gone, suspended, signed out everywhere (token version, R116), or changed
// role or organization since it connected.
func (c *client) maintain() {
	if c.h.o.Clock.Now().Sub(c.opened) >= c.h.o.MaxLifetime {
		c.kill(websocket.CloseNormalClosure, reasonLifetime)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), accessTimeout)
	defer cancel()
	p, err := c.h.o.Access.Principal(ctx, c.p.UserID)
	switch {
	case err != nil:
		var api *httpx.APIError
		if errors.As(err, &api) {
			c.kill(websocket.ClosePolicyViolation, reasonInactive)
			return
		}
		// A database hiccup: keep the connection, try again next time.
		c.log.Warn().Err(err).Msg("realtime: could not re-check a connection's user")
	case p.Role != c.p.Role || p.TokenVersion != c.p.TokenVersion || !sameOrg(p.OrgID, c.p.OrgID):
		c.kill(websocket.ClosePolicyViolation, reasonChanged)
	}
}

func sameOrg(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// extendRead moves the read deadline pongWait ahead, unless the connection
// is closing (then the shorter closeWait stays).
func (c *client) extendRead(pongWait time.Duration) {
	if c.isDead() {
		return
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	if c.isDead() {
		_ = c.conn.SetReadDeadline(time.Now().Add(closeWait))
	}
}

// inbound is a client message.
type inbound struct {
	Op    string `json:"op"`
	Topic string `json:"topic"`
}

// readLoop reads client messages until the connection fails or closes.
func (c *client) readLoop() {
	defer func() {
		if r := recover(); r != nil {
			c.log.Error().Str("panic", fmt.Sprintf("%T", r)).Msg("realtime: panic in a connection's reader; connection closed")
			c.kill(websocket.CloseInternalServerErr, reasonInternal)
		}
	}()
	pongWait := c.h.o.PongWait
	c.conn.SetReadLimit(c.h.o.MaxMessageBytes)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		c.extendRead(pongWait)
		return nil
	})
	for {
		kind, data, err := c.conn.ReadMessage()
		if err != nil {
			if errors.Is(err, websocket.ErrReadLimit) {
				// The library already sent 1009 (message too big).
				c.kill(websocket.CloseAbnormalClosure, reasonClientClosed)
			}
			return
		}
		if c.isDead() {
			continue // closing: wait for the peer's close frame
		}
		c.extendRead(pongWait)
		if !c.limiter.allow(c.h.o.Clock.Now()) {
			c.errorFrame(codeRateLimited, "")
			continue
		}
		var m inbound
		if kind != websocket.TextMessage || json.Unmarshal(data, &m) != nil {
			c.errorFrame(codeBadRequest, "")
			continue
		}
		switch m.Op {
		case "subscribe":
			c.subscribe(m.Topic)
		case "unsubscribe":
			c.unsubscribe(m.Topic)
		default:
			c.errorFrame(codeBadRequest, "")
		}
	}
}

func (c *client) subscribe(name string) {
	t, ok := ParseTopic(name)
	if !ok {
		c.errorFrame(codeForbiddenTopic, "")
		return
	}
	topic := t.String()
	if _, ok := c.subs[topic]; ok {
		c.control(typeSubscribed, topic)
		return
	}
	if len(c.subs) >= c.h.o.MaxSubscriptions {
		c.errorFrame(codeTooManySubs, topic)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), accessTimeout)
	g, err := c.h.authorize(ctx, c.p, t)
	cancel()
	if err != nil {
		c.log.Error().Err(err).Str("kind", t.Kind).Msg("realtime: authorising a subscription")
		c.errorFrame(codeInternal, topic)
		return
	}
	if g == GrantNone {
		c.errorFrame(codeForbiddenTopic, topic)
		return
	}
	c.subs[topic] = g
	c.h.sub(c, topic, g)
	c.control(typeSubscribed, topic)
}

func (c *client) unsubscribe(name string) {
	t, ok := ParseTopic(name)
	if !ok {
		c.errorFrame(codeForbiddenTopic, "")
		return
	}
	topic := t.String()
	if _, ok := c.subs[topic]; ok {
		delete(c.subs, topic)
		c.h.unsub(c, topic)
	}
	c.control(typeUnsubscribed, topic)
}

// errorFrame queues {"type":"error","data":{"code"[,"topic"]}}. topic is
// only ever a canonical topic the client named.
func (c *client) errorFrame(code, topic string) {
	d := map[string]string{"code": code}
	if topic != "" {
		d["topic"] = topic
	}
	raw, _ := json.Marshal(d)
	c.enqueue(frame{Type: typeError, Data: raw})
}

// control queues an acknowledgement ({"type":"subscribed","data":{"topic"}}).
// It carries no top-level topic, so a client filtering events by topic
// ignores it.
func (c *client) control(typ, topic string) {
	raw, _ := json.Marshal(map[string]string{"topic": topic})
	c.enqueue(frame{Type: typ, Data: raw})
}

// bucket is a token bucket on the injected clock (reader goroutine only).
type bucket struct {
	rate, burst, tokens float64
	last                time.Time
}

func (b *bucket) allow(now time.Time) bool {
	if el := now.Sub(b.last).Seconds(); el > 0 {
		b.tokens = min(b.burst, b.tokens+el*b.rate)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
