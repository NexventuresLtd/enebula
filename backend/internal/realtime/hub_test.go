package realtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/realtime"
)

func TestWS_TicketSingleUse(t *testing.T) {
	h := newHarness(t)
	p := h.user(identity.RoleCustomer)
	tk := h.ticket(p)

	c, res, err := h.dialRaw(tk, allowedOrigin)
	require.NoError(t, err)
	_ = res.Body.Close()
	defer func() { _ = c.Close() }()

	status, code := h.refused(tk, allowedOrigin)
	assert.Equal(t, http.StatusUnauthorized, status, "a ticket opens one socket only")
	assert.Equal(t, "invalid_ticket", code)
}

func TestWS_TicketExpired(t *testing.T) {
	h := newHarness(t)
	p := h.user(identity.RoleCustomer)
	tk := h.ticket(p)
	h.mr.FastForward(realtime.DefaultTicketTTL + time.Second)

	status, code := h.refused(tk, allowedOrigin)
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "invalid_ticket", code)
}

func TestWS_UnauthenticatedRejected(t *testing.T) {
	h := newHarness(t)
	for name, tk := range map[string]string{
		"no ticket":        "",
		"garbage":          "not-a-ticket",
		"right length":     strings.Repeat("A", 43),
		"access token try": "eyJhbGciOiJIUzI1NiJ9.e30.x",
	} {
		t.Run(name, func(t *testing.T) {
			status, code := h.refused(tk, allowedOrigin)
			assert.Equal(t, http.StatusUnauthorized, status)
			assert.Equal(t, "invalid_ticket", code)
		})
	}

	// A plain GET (no upgrade) is refused before any ticket is looked at.
	res, err := http.Get("http://" + h.addr + "/api/v1/ws?ticket=x")
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, http.StatusUpgradeRequired, res.StatusCode)
}

func TestWS_SuspendedOrChangedUserCannotConnect(t *testing.T) {
	h := newHarness(t)
	p := h.user(identity.RoleCustomer)
	tk := h.ticket(p)
	h.access.set(func(a *fakeAccess) { a.suspended[p.UserID] = true })
	status, code := h.refused(tk, allowedOrigin)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "account_suspended", code)

	// A ticket issued for another role than the user now has.
	q := h.user(identity.RoleCustomer)
	tk = h.ticket(q)
	h.access.set(func(a *fakeAccess) {
		a.users[q.UserID] = identity.Principal{UserID: q.UserID, Role: identity.RoleSupportAgent}
	})
	status, code = h.refused(tk, allowedOrigin)
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "invalid_ticket", code)
}

func TestWS_ForeignOriginRejected(t *testing.T) {
	h := newHarness(t)
	p := h.user(identity.RoleCustomer)
	tk := h.ticket(p)

	for _, origin := range []string{"https://evil.example", "http://localhost:5174", "null"} {
		status, code := h.refused(tk, origin)
		assert.Equal(t, http.StatusForbidden, status, origin)
		assert.Equal(t, "forbidden_origin", code, origin)
	}
	// The refusals did not use the ticket up; the allowed origin (any case)
	// and a non-browser client (no Origin) are accepted.
	c, res, err := h.dialRaw(tk, "HTTP://LOCALHOST:5173")
	require.NoError(t, err)
	_ = res.Body.Close()
	_ = c.Close()
	c, res, err = h.dialRaw(h.ticket(p), "")
	require.NoError(t, err)
	_ = res.Body.Close()
	_ = c.Close()
}

// TestWS_SeqStrictlyIncreasingPerConnection: every frame of a connection
// carries the next seq (acks and errors included), and each connection
// counts on its own.
func TestWS_SeqStrictlyIncreasingPerConnection(t *testing.T) {
	h := newHarness(t)
	p := h.user(identity.RoleCustomer)
	station := uuid.New()
	h.access.set(func(a *fakeAccess) { a.stations[station] = true })
	a, b := h.dial(p), h.dial(p)

	seqA := []int64{a.subscribe(realtime.UserTopic(p.UserID)).Seq, a.subscribe(realtime.StationTopic(station)).Seq}
	seqB := []int64{b.subscribe(realtime.UserTopic(p.UserID)).Seq}
	assert.Equal(t, int64(1), seqA[0])
	assert.Equal(t, int64(1), seqB[0], "a second connection starts its own sequence")

	for i := range 20 {
		h.publish(realtime.UserTopic(p.UserID), realtime.TypePaymentUpdated, map[string]int{"n": i})
		if i%2 == 0 {
			h.publish(realtime.StationTopic(station), realtime.TypeConnectorStatus, map[string]int{"n": i})
		}
	}
	for range 30 {
		f := a.next()
		seqA = append(seqA, f.Seq)
	}
	for range 20 {
		f := b.next()
		assert.Equal(t, realtime.UserTopic(p.UserID), f.Topic)
		seqB = append(seqB, f.Seq)
	}
	strictlyIncreasing(t, seqA)
	strictlyIncreasing(t, seqB)
	assert.Equal(t, int64(32), seqA[len(seqA)-1])
	assert.Equal(t, int64(21), seqB[len(seqB)-1])
}

func TestWS_CannotSubscribeToOthersTopics(t *testing.T) {
	h := newHarness(t)
	alice, bob := h.user(identity.RoleCustomer), h.user(identity.RoleCustomer)
	bobsSession := uuid.New()
	h.access.set(func(a *fakeAccess) {
		a.sessions[bobsSession] = map[uuid.UUID]realtime.Grant{bob.UserID: realtime.GrantFull}
	})
	c := h.dial(alice)

	for _, topic := range []string{realtime.UserTopic(bob.UserID), realtime.SessionTopic(bobsSession),
		realtime.SessionTopic(uuid.New()), realtime.StationTopic(uuid.New())} {
		c.send("subscribe", topic)
		f := c.next()
		require.Equal(t, "error", f.Type, topic)
		assert.Equal(t, "forbidden_topic", f.data()["code"], topic)
		assert.Equal(t, topic, f.data()["topic"])
		assert.Empty(t, f.Topic, "an error frame carries no top-level topic")
	}
	for _, bad := range []string{"", "user:", "user:not-a-uuid", "admin:alerts",
		"session:{" + bobsSession.String() + "}", strings.Repeat("x", 5000)[:200]} {
		c.send("subscribe", bad)
		f := c.next()
		require.Equal(t, "error", f.Type, bad)
		assert.Equal(t, "forbidden_topic", f.data()["code"])
		assert.Nil(t, f.data()["topic"], "an invalid topic is not echoed")
	}

	// Still connected: its own topic works, and Bob's events never arrive.
	c.subscribe(realtime.UserTopic(alice.UserID))
	h.publish(realtime.UserTopic(bob.UserID), realtime.TypePaymentUpdated, map[string]string{"who": "bob"})
	h.publish(realtime.SessionTopic(bobsSession), realtime.TypeSessionUpdated, map[string]string{"who": "bob"})
	h.publish(realtime.UserTopic(alice.UserID), realtime.TypePaymentUpdated, map[string]string{"who": "alice"})
	f := c.next()
	assert.Equal(t, realtime.UserTopic(alice.UserID), f.Topic)
	assert.Equal(t, "alice", f.data()["who"])
}

func TestWS_SessionGrants(t *testing.T) {
	h := newHarness(t)
	owner, staff := h.user(identity.RoleCustomer), h.user(identity.RoleOperationsManager)
	id := uuid.New()
	h.access.set(func(a *fakeAccess) {
		a.sessions[id] = map[uuid.UUID]realtime.Grant{owner.UserID: realtime.GrantFull, staff.UserID: realtime.GrantLimited}
	})
	co, cs := h.dial(owner), h.dial(staff)
	co.subscribe(realtime.SessionTopic(id))
	cs.subscribe(realtime.SessionTopic(id))

	full := map[string]any{"id": id.String(), "wallet": map[string]int{"available_rwf": 900}}
	limited := map[string]any{"id": id.String()}
	require.NoError(t, h.hub.PublishScoped(context.Background(), realtime.SessionTopic(id), realtime.TypeSessionUpdated, full, limited))
	assert.Contains(t, co.next().data(), "wallet", "the owner gets the full resource")
	assert.NotContains(t, cs.next().data(), "wallet", "staff never see the owner's wallet")

	// No limited form: staff get nothing (the next frame is the marker).
	require.NoError(t, h.hub.PublishScoped(context.Background(), realtime.SessionTopic(id), realtime.TypeSessionUpdated, full, nil))
	cs.subscribe(realtime.UserTopic(staff.UserID))
	h.publish(realtime.UserTopic(staff.UserID), realtime.TypePaymentUpdated, map[string]string{"marker": "1"})
	assert.Equal(t, "1", cs.next().data()["marker"])
}

func TestWS_UnsubscribeStopsDelivery(t *testing.T) {
	h := newHarness(t)
	p := h.user(identity.RoleCustomer)
	station := uuid.New()
	h.access.set(func(a *fakeAccess) { a.stations[station] = true })
	c := h.dial(p)
	c.subscribe(realtime.StationTopic(station))
	c.subscribe(realtime.UserTopic(p.UserID))

	h.publish(realtime.StationTopic(station), realtime.TypeConnectorStatus, map[string]string{"status": "charging"})
	assert.Equal(t, realtime.StationTopic(station), c.next().Topic)

	c.send("unsubscribe", realtime.StationTopic(station))
	ack := c.next()
	require.Equal(t, "unsubscribed", ack.Type)
	h.publish(realtime.StationTopic(station), realtime.TypeConnectorStatus, map[string]string{"status": "available"})
	h.publish(realtime.UserTopic(p.UserID), realtime.TypePaymentUpdated, map[string]string{"marker": "1"})
	f := c.next()
	assert.Equal(t, realtime.UserTopic(p.UserID), f.Topic, "nothing arrives on an unsubscribed topic")
	assert.Equal(t, 1, h.hub.Stats().Topics, "the station topic has no subscriber left")
}

// TestWS_SlowSubscriberDropped: a subscriber that cannot keep up is
// disconnected when its queue fills; the publisher never waits for it and
// a fast subscriber receives everything.
func TestWS_SlowSubscriberDropped(t *testing.T) {
	const queue = 4
	h := newHarness(t, func(o *realtime.Options) { o.QueueSize = queue })
	slowUser, fastUser := h.user(identity.RoleCustomer), h.user(identity.RoleCustomer)
	station := uuid.New()
	h.access.set(func(a *fakeAccess) { a.stations[station] = true })
	slow, fast := h.dial(slowUser), h.dial(fastUser)
	slow.subscribe(realtime.StationTopic(station))
	fast.subscribe(realtime.StationTopic(station))

	// From now on the slow connection's writer is stuck until released.
	release := make(chan struct{})
	var blocked atomic.Bool
	realtime.SetBeforeWrite(h.hub, func(id uuid.UUID) {
		if id == slowUser.UserID && blocked.CompareAndSwap(false, true) {
			<-release
		}
	})
	// One event at a time, each read by the fast subscriber before the
	// next: the slow one's queue (stuck writer) overflows; every Publish
	// returns at once (were one to wait, this loop would never end).
	const n = queue + 3
	for i := range n {
		h.publish(realtime.StationTopic(station), realtime.TypeConnectorStatus, map[string]int{"n": i})
		f := fast.next()
		require.Equal(t, float64(i), f.data()["n"], "the fast subscriber gets every event, in order")
	}
	close(release)
	code, reason := slow.closed()
	assert.Equal(t, websocket.ClosePolicyViolation, code)
	assert.Equal(t, "too slow", reason)
	h.waitServed(slowUser.UserID)
	assert.Equal(t, 1, h.hub.Stats().Connections)
}

func TestWS_ConnectionCaps(t *testing.T) {
	h := newHarness(t, func(o *realtime.Options) { o.MaxConnsPerUser = 2; o.MaxConns = 3 })
	p, q := h.user(identity.RoleCustomer), h.user(identity.RoleCustomer)
	h.dial(p)
	h.dial(p)
	status, code := h.refused(h.ticket(p), allowedOrigin)
	assert.Equal(t, http.StatusTooManyRequests, status)
	assert.Equal(t, "too_many_connections", code)

	h.dial(q)
	status, code = h.refused(h.ticket(q), allowedOrigin)
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, "realtime_busy", code)
}

func TestWS_ConnectionCapFreedOnClose(t *testing.T) {
	h := newHarness(t, func(o *realtime.Options) { o.MaxConnsPerUser = 1 })
	p := h.user(identity.RoleCustomer)
	c := h.dial(p)
	require.NoError(t, c.c.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(waitFor)))
	h.waitServed(p.UserID)
	h.dial(p) // the slot came back
}

func TestWS_MessageTooBigClosed(t *testing.T) {
	h := newHarness(t)
	p := h.user(identity.RoleCustomer)
	c := h.dial(p)
	big := `{"op":"subscribe","topic":"` + strings.Repeat("x", realtime.DefaultMaxMessageBytes) + `"}`
	require.NoError(t, c.c.WriteMessage(websocket.TextMessage, []byte(big)))
	code, _ := c.closed()
	assert.Equal(t, websocket.CloseMessageTooBig, code)
}

func TestWS_InboundRateLimited(t *testing.T) {
	h := newHarness(t, func(o *realtime.Options) { o.InboundBurst = 3; o.InboundRate = 1 })
	p := h.user(identity.RoleCustomer)
	c := h.dial(p)
	topic := realtime.UserTopic(p.UserID)
	for range 3 {
		c.subscribe(topic)
	}
	c.send("subscribe", topic)
	f := c.next()
	require.Equal(t, "error", f.Type)
	assert.Equal(t, "rate_limited", f.data()["code"])

	h.clk.Advance(time.Second) // one token back
	c.subscribe(topic)
}

func TestWS_SubscriptionCap(t *testing.T) {
	h := newHarness(t, func(o *realtime.Options) { o.MaxSubscriptions = 2; o.InboundBurst = 100 })
	p := h.user(identity.RoleCustomer)
	s1, s2, s3 := uuid.New(), uuid.New(), uuid.New()
	h.access.set(func(a *fakeAccess) { a.stations[s1], a.stations[s2], a.stations[s3] = true, true, true })
	c := h.dial(p)
	c.subscribe(realtime.StationTopic(s1))
	c.subscribe(realtime.StationTopic(s2))
	c.subscribe(realtime.StationTopic(s2)) // again: no new subscription
	c.send("subscribe", realtime.StationTopic(s3))
	f := c.next()
	require.Equal(t, "error", f.Type)
	assert.Equal(t, "too_many_subscriptions", f.data()["code"])
	c.send("unsubscribe", realtime.StationTopic(s1))
	require.Equal(t, "unsubscribed", c.next().Type)
	c.subscribe(realtime.StationTopic(s3))
}

func TestWS_BadMessagesGetErrorFrames(t *testing.T) {
	h := newHarness(t)
	p := h.user(identity.RoleCustomer)
	c := h.dial(p)
	for _, msg := range []string{"not json", `{"op":"publish","topic":"user:x"}`, `[]`} {
		require.NoError(t, c.c.WriteMessage(websocket.TextMessage, []byte(msg)))
		f := c.next()
		require.Equal(t, "error", f.Type)
		assert.Equal(t, "bad_request", f.data()["code"])
	}
	require.NoError(t, c.c.WriteMessage(websocket.BinaryMessage, []byte(`{"op":"subscribe"}`)))
	assert.Equal(t, "bad_request", c.next().data()["code"])
	c.subscribe(realtime.UserTopic(p.UserID)) // still open
}

func TestWS_LifetimeCapClosesCleanly(t *testing.T) {
	h := newHarness(t)
	p := h.user(identity.RoleCustomer)
	c := h.dial(p)
	c.subscribe(realtime.UserTopic(p.UserID))

	h.clk.Advance(realtime.DefaultMaxLifetime - time.Second)
	h.tk.tickDone(t, recheckEvery)
	c.subscribe(realtime.UserTopic(p.UserID)) // not yet

	h.clk.Advance(time.Second)
	h.tk.tick(t, recheckEvery)
	code, reason := c.closed()
	assert.Equal(t, websocket.CloseNormalClosure, code)
	assert.Equal(t, "reconnect", reason)
}

func TestWS_SuspendedUserSocketClosed(t *testing.T) {
	h := newHarness(t)
	p, q, r := h.user(identity.RoleCustomer), h.user(identity.RoleStationManager), h.user(identity.RoleCustomer)
	cp, cq, cr := h.dial(p), h.dial(q), h.dial(r)
	for _, x := range []struct {
		c *wsClient
		p identity.Principal
	}{{cp, p}, {cq, q}, {cr, r}} {
		x.c.subscribe(realtime.UserTopic(x.p.UserID)) // served: its tickers run
	}

	// A database hiccup keeps everyone connected.
	h.access.set(func(a *fakeAccess) { a.failing = true })
	h.tk.tickDone(t, recheckEvery)
	h.access.set(func(a *fakeAccess) { a.failing = false })
	cp.subscribe(realtime.UserTopic(p.UserID))

	h.access.set(func(a *fakeAccess) {
		a.suspended[p.UserID] = true
		org := uuid.New()
		a.users[q.UserID] = identity.Principal{UserID: q.UserID, Role: q.Role, OrgID: &org}
	})
	h.tk.tick(t, recheckEvery)
	code, reason := cp.closed()
	assert.Equal(t, websocket.ClosePolicyViolation, code)
	assert.Equal(t, "account inactive", reason)
	code, reason = cq.closed()
	assert.Equal(t, websocket.ClosePolicyViolation, code)
	assert.Equal(t, "account changed", reason, "a changed organization reconnects and is authorised afresh")
	cr.subscribe(realtime.UserTopic(r.UserID))

	// A revoked sign-in (password change, staff reset) bumps the token
	// version: its open sockets close too.
	h.access.set(func(a *fakeAccess) {
		a.users[r.UserID] = identity.Principal{UserID: r.UserID, Role: r.Role, TokenVersion: r.TokenVersion + 1}
	})
	h.tk.tick(t, recheckEvery)
	code, reason = cr.closed()
	assert.Equal(t, websocket.ClosePolicyViolation, code)
	assert.Equal(t, "account changed", reason)
}

func TestWS_PingsAndDropsADeadPeer(t *testing.T) {
	h := newHarness(t, func(o *realtime.Options) { o.PongWait = 2 * time.Second })
	p := h.user(identity.RoleCustomer)
	c := h.dial(p)
	c.subscribe(realtime.UserTopic(p.UserID)) // served: its tickers run
	pinged := make(chan struct{}, 1)
	c.c.SetPingHandler(func(string) error {
		pinged <- struct{}{}
		return nil // and no pong: a dead peer
	})
	go func() {
		for {
			if _, _, err := c.c.ReadMessage(); err != nil {
				return
			}
		}
	}()
	h.tk.tick(t, pingEvery)
	select {
	case <-pinged:
	case <-time.After(waitFor):
		t.Fatal("no ping")
	}
	h.waitServed(p.UserID) // no pong within PongWait: dropped
	assert.Equal(t, 0, h.hub.Stats().Slots)
}

// panicky panics when marshalled.
type panicky struct{}

func (panicky) MarshalJSON() ([]byte, error) { panic("boom") }

func TestWS_PanicInSendPathDoesNotCrash(t *testing.T) {
	h := newHarness(t)
	p, q := h.user(identity.RoleCustomer), h.user(identity.RoleCustomer)
	cp, cq := h.dial(p), h.dial(q)
	cp.subscribe(realtime.UserTopic(p.UserID))
	cq.subscribe(realtime.UserTopic(q.UserID))

	// A value that panics while being encoded reaches nobody and is an error.
	err := h.hub.Publish(context.Background(), realtime.UserTopic(p.UserID), realtime.TypePaymentUpdated, panicky{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "boom")
	h.publish(realtime.UserTopic(p.UserID), realtime.TypePaymentUpdated, map[string]string{"ok": "1"})
	assert.Equal(t, "1", cp.next().data()["ok"])

	// A panic in one connection's writer closes that connection (1011) only.
	realtime.SetBeforeWrite(h.hub, func(id uuid.UUID) {
		if id == p.UserID {
			panic("writer boom")
		}
	})
	h.publish(realtime.UserTopic(p.UserID), realtime.TypePaymentUpdated, map[string]string{"ok": "2"})
	code, reason := cp.closed()
	assert.Equal(t, websocket.CloseInternalServerErr, code)
	assert.Equal(t, "internal error", reason)
	h.publish(realtime.UserTopic(q.UserID), realtime.TypePaymentUpdated, map[string]string{"ok": "3"})
	assert.Equal(t, "3", cq.next().data()["ok"])
	u := h.user(identity.RoleCustomer)
	h.dial(u).subscribe(realtime.UserTopic(u.UserID)) // a new connection is still served
}

// TestWS_ConcurrentPublishSubscribe exercises the hub under -race: many
// publishers, subscribers coming and going, every frame in seq order.
func TestWS_ConcurrentPublishSubscribe(t *testing.T) {
	h := newHarness(t, func(o *realtime.Options) { o.QueueSize = 1024; o.InboundBurst = 1000 })
	station := uuid.New()
	h.access.set(func(a *fakeAccess) { a.stations[station] = true })
	const clients, publishers, each = 4, 4, 50
	conns := make([]*wsClient, clients)
	for i := range conns {
		conns[i] = h.dial(h.user(identity.RoleCustomer))
		conns[i].subscribe(realtime.StationTopic(station))
	}
	var wg sync.WaitGroup
	for range publishers {
		wg.Go(func() {
			for i := range each {
				_ = h.hub.Publish(context.Background(), realtime.StationTopic(station), realtime.TypeConnectorStatus, map[string]int{"n": i})
			}
		})
	}
	// Churn: other connections subscribe and leave meanwhile.
	for range 3 {
		wg.Go(func() {
			u := h.user(identity.RoleCustomer)
			c, res, err := h.dialRaw(h.ticket(u), allowedOrigin)
			if err != nil {
				return
			}
			_ = res.Body.Close()
			_ = c.WriteJSON(map[string]string{"op": "subscribe", "topic": realtime.StationTopic(station)})
			_ = c.Close()
		})
	}
	wg.Wait()
	for _, c := range conns {
		seqs := []int64{1}
		for range publishers * each {
			seqs = append(seqs, c.next().Seq)
		}
		strictlyIncreasing(t, seqs)
	}
}

func TestPublish_NoSubscribersAndBadData(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, h.hub.Publish(context.Background(), "user:"+uuid.NewString(), realtime.TypePaymentUpdated, map[string]int{}))
	err := h.hub.Publish(context.Background(), "user:x", "t", make(chan int))
	var je *json.UnsupportedTypeError
	assert.True(t, errors.As(err, &je))
	var nop realtime.Publisher = realtime.NopPublisher{}
	assert.NoError(t, nop.Publish(context.Background(), "", "", nil))
}
